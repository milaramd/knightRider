import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { UnfinishedInspection } from "../api/types";
import { getDraft, removeDraft } from "../drafts";
import { isCheckoutPath, rememberKind, stagePath } from "../flow";
import { getReceptionist, samePerson } from "../receptionist";
import { Icon, toast } from "../ui/glass";
import { checkoutPath } from "../checkout";

const STATUS_ES: Record<UnfinishedInspection["status"], string> = {
  CAPTURING: "En captura",
  PROCESSING: "Procesando",
  REVIEW: "En revisión",
};

/** Where tapping an unfinished inspection takes the receptionist. Kept in one place so it can
 *  later prefer a client-side draft's last path (feat/draft-cache) when one exists. */
export function resumePath(x: UnfinishedInspection): string {
  // Same device: go back to the exact page the receptionist left (drafts cache). A check-out
  // only resumes inside its own flow (walk-around, review, comparison), never at a check-in page.
  const last = getDraft(x.id)?.path;
  const checkout = x.kind === "CHECKOUT";
  if (last && last.includes(x.id) && (!checkout || isCheckoutPath(last, x.id))) return last;
  if (checkout) return checkoutPath(x);
  if (x.status === "REVIEW" || x.status === "PROCESSING" || x.has_walkaround) return stagePath(3, x.id);
  return stagePath(1, x.id); // plate is set at creation, so capture resumes at the wheel map
}

const REL = new Intl.RelativeTimeFormat("es", { numeric: "auto" });
const DAY = new Intl.DateTimeFormat("es-ES", { dateStyle: "medium", timeStyle: "short" });

function ago(iso: string): string {
  const s = (Date.parse(iso) - Date.now()) / 1000;
  if (s > -60) return "ahora mismo";
  if (s > -3600) return REL.format(Math.round(s / 60), "minute");
  if (s > -86400) return REL.format(Math.round(s / 3600), "hour");
  return DAY.format(new Date(iso));
}

interface Group { name: string | null; rows: UnfinishedInspection[] }

/** Groups by receptionist: the current device's person first, then by most recent start,
 *  "Sin nombre" last. Rows arrive newest first and keep that order inside each group. */
function groupByUser(rows: UnfinishedInspection[], me: string): Group[] {
  const map = new Map<string, Group>();
  for (const r of rows) {
    const name = r.created_by?.trim() || null;
    const key = name ? name.toLocaleLowerCase("es") : "";
    let g = map.get(key);
    if (!g) map.set(key, (g = { name, rows: [] }));
    g.rows.push(r);
  }
  const rank = (g: Group) => (samePerson(g.name, me) ? 0 : g.name ? 1 : 2);
  return [...map.values()].sort(
    (a, b) => rank(a) - rank(b) || Date.parse(b.rows[0].started_at) - Date.parse(a.rows[0].started_at),
  );
}

/** Home: "Recepciones sin terminar", grouped by receptionist. Hidden while loading, on error
 *  and when there are none, so Home stays clean. */
export function UnfinishedInspections() {
  const [rows, setRows] = useState<UnfinishedInspection[]>([]);
  const [asking, setAsking] = useState<UnfinishedInspection | null>(null);
  const me = getReceptionist();

  useEffect(() => {
    let live = true;
    api.listUnfinished().then(
      (r) => live && setRows(r),
      () => { /* Home must not break if the DB is down: keep the section hidden */ },
    );
    return () => { live = false; };
  }, []);

  async function dismiss(x: UnfinishedInspection) {
    setRows((rs) => rs.filter((r) => r.id !== x.id)); // optimistic
    try {
      await api.dismissInspection(x.id);
      removeDraft(x.id);
    } catch (e) {
      setRows((rs) => (rs.some((r) => r.id === x.id) ? rs : [...rs, x].sort(
        (a, b) => Date.parse(b.started_at) - Date.parse(a.started_at))));
      toast(`No se pudo descartar ${x.plate}: ${(e as Error).message}`, { type: "danger" });
    }
  }

  if (!rows.length) return null;
  return (
    <section className="glass card unfinished" aria-labelledby="unfinished-h">
      <div className="card-head">
        <h3 id="unfinished-h">Recepciones sin terminar</h3>
        <span className="badge">{rows.length}</span>
      </div>
      {groupByUser(rows, me).map((g) => (
        <div key={g.name ?? ""} className="unfinished-group">
          <h4 className="unfinished-user">
            {g.name ?? "Sin nombre"}
            {samePerson(g.name, me) && <span className="meta"> (tú)</span>}
          </h4>
          <ul className="list">
            {g.rows.map((x) => (
              <li key={x.id} className="unfinished-row glass-inset">
                <Link className="list-item" to={resumePath(x)} onClick={() => rememberKind(x.id, x.kind)}>
                  <span className="grow">
                    <b>{x.plate}</b>
                    <span className="meta">
                      {x.kind === "CHECKOUT" && "Salida · "}
                      <time dateTime={x.started_at}>{ago(x.started_at)}</time>
                      {" · "}{STATUS_ES[x.status] ?? x.status}
                      {x.media_count > 0 && ` · ${x.media_count} ${x.media_count === 1 ? "archivo" : "archivos"}`}
                    </span>
                  </span>
                  <Icon name="chevron" />
                </Link>
                <button
                  type="button"
                  className="btn btn--icon btn--plain unfinished-x"
                  aria-label="Descartar"
                  title="Descartar"
                  onClick={() => setAsking(x)}
                >
                  <Icon name="close" />
                </button>
              </li>
            ))}
          </ul>
        </div>
      ))}
      <ConfirmDismiss
        target={asking}
        onAnswer={(yes) => {
          const x = asking;
          setAsking(null);
          if (yes && x) void dismiss(x);
        }}
      />
    </section>
  );
}

/** Yes/no glass sheet (library `dialog.sheet`). Falls back to window.confirm where
 *  <dialog>.showModal is missing. */
function ConfirmDismiss({ target, onAnswer }: { target: UnfinishedInspection | null; onAnswer: (yes: boolean) => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const answer = useRef(onAnswer);
  answer.current = onAnswer;

  useEffect(() => {
    const d = ref.current;
    if (!target || !d) return;
    if (typeof d.showModal !== "function") {
      answer.current(window.confirm("¿Seguro que quieres descartar esta recepción? (s/n)"));
      return;
    }
    d.returnValue = "";
    d.showModal();
  }, [target]);

  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby="dismiss-h"
      onClose={(e) => answer.current(e.currentTarget.returnValue === "yes")}
    >
      <form method="dialog" className="stack">
        <h3 id="dismiss-h" className="mb-0">¿Seguro que quieres descartar esta recepción?</h3>
        {target && (
          <p className="muted mb-0">
            {target.plate}: deja de aparecer en la lista. Las fotos y datos se conservan.
          </p>
        )}
        <div className="row dialog-actions">
          <button className="btn btn--lg" value="no" autoFocus>No</button>
          <button className="btn btn--lg btn--destructive" value="yes">Sí, descartar</button>
        </div>
      </form>
    </dialog>
  );
}
