import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ApiError, api, subscribe } from "../api/client";
import { rememberKind } from "../flow";
import { walkaroundFailed, walkaroundIds } from "../checkout";
import { l5api, draft } from "../l5/api";
import type { Compare as CompareT, CompareItem, Intake, VideoEntry, View } from "../l5/types";
import { VIEW_ES } from "../l5/types";
import { zoneLabel } from "../l5/zonemap";
import { Alert, GlassSelect, Icon } from "../ui/glass";
import "../l5/l5.css";
import { useServerWait } from "../waits";

/** L5 extra: check-in vs check-out. Red = possible new damage (PENDING, a human decides),
 *  grey = already at check-in, dashed = in check-in but not seen at check-out (occlusion, not a repair).
 *  Below: the same sector side by side from both videos for the human decision.
 *  /i/:id/comparar: check-out {id} against its check-in, computed and stored by the server.
 *  /l5/comparar: demo, pick two processed videos (no DB). */
export function Compare() {
  const { id } = useParams();
  return id ? <StoredCompare id={id} /> : <FileCompare />;
}

const NO_COMPARE_ES: Record<string, string> = {
  NO_WALKAROUND: "La vuelta de salida todavía no está analizada.",
  NO_CHECKIN_WALKAROUND: "La entrada de este coche no tiene vuelta 360° ni daños registrados: no hay con qué comparar.",
  NO_CHECKIN: "Esta salida no está enlazada a ninguna entrada.",
  NOT_CHECKOUT: "Esta inspección es una entrada, no una salida.",
  NOT_FOUND: "No existe esta inspección.",
};

/** The reviewed record of an inspection (frozen sheet, else the walk-around analysis) for the side-by-side. */
const recordOf = (agg: { reports?: Record<string, unknown> }) =>
  (agg.reports?.INTAKE ?? agg.reports?.ANALYSIS) as Intake | undefined;

function StoredCompare({ id }: { id: string }) {
  const [res, setRes] = useState<CompareT | null>(null);
  const [pair, setPair] = useState<{ ci: Intake; co: Intake } | null>(null);
  const [err, setErr] = useState<{ code?: string; message: string } | null>(null);
  const [busy, setBusy] = useState(true);
  const [walking, setWalking] = useState(false); // a check-out video exists but is not analysed yet
  const [failed, setFailed] = useState(false); // ...and its analysis failed: record it again
  const walks = useRef<string[]>([]);

  const load = useCallback(async () => {
    setBusy(true);
    setErr(null);
    try {
      const co = await api.getInspection(id);
      rememberKind(id, co.kind);
      walks.current = walkaroundIds(co);
      setWalking(walks.current.length > 0);
      setFailed(walkaroundFailed(co));
      setRes(await api.compareInspection(id));
      const ci = co.checkin_id ? await api.getInspection(co.checkin_id) : null;
      const a = ci && recordOf(ci), b = recordOf(co);
      setPair(a && b ? { ci: a, co: b } : null);
    } catch (e) {
      const ae = e instanceof ApiError ? e : null;
      setErr({ code: ae?.code, message: (ae?.code && NO_COMPARE_ES[ae.code]) || (e as Error).message });
    } finally {
      setBusy(false);
    }
  }, [id]);

  useEffect(() => {
    void load();
  }, [load]);
  // The analysis finishing (or a review edit) makes a new comparison; its failure ends the wait.
  useEffect(() => {
    if (err?.code !== "NO_WALKAROUND") return;
    return subscribe(id, {
      "intake.ready": () => void load(),
      "job.failed": (d) => {
        const mid = (d as { media_id?: string }).media_id;
        if (mid && mid === walks.current[walks.current.length - 1]) setFailed(true);
      },
    });
  }, [err?.code, id, load]);
  const waiting = err?.code === "NO_WALKAROUND" && walking && !failed;
  useServerWait(id, busy || waiting);

  return (
    <section className="l5">
      <div className="page-head">
        <span className="eyebrow">Salida</span>
        <h2>Entrada vs salida</h2>
      </div>
      {busy && !res && !err && <div className="glass card card--sm row"><span className="spinner" /> Comparando con la entrada…</div>}
      {err && err.code === "NO_WALKAROUND" && walking && failed ? (
        <Alert type="danger" title="No se pudo analizar el vídeo de salida">
          Vuelve a grabar la vuelta del coche.
        </Alert>
      ) : err && (
        <Alert type={err.code === "NO_WALKAROUND" ? "info" : "warning"} title={waiting ? "Buscando daños en el vídeo…" : undefined}>
          {err.message}
          {waiting && " La comparación aparece aquí en cuanto termine."}
        </Alert>
      )}
      {err?.code === "NO_WALKAROUND" && !waiting && (
        <Link className="btn btn--filled btn--lg btn--block" to={`/i/${id}/vuelta`}>
          <Icon name="video" /> {failed ? "Grabar otra vez la vuelta de salida" : "Grabar la vuelta de salida"}
        </Link>
      )}
      {res && <CompareView res={res} pair={pair} />}
      <div className="footer-acts glass">
        {res && <Link className="btn btn--lg" to={`/i/${id}/revision`}>Revisar daños de salida</Link>}
        <button className={`btn btn--lg btn--plain ${busy ? "is-loading" : ""}`} disabled={busy} onClick={() => void load()}>Actualizar</button>
      </div>
    </section>
  );
}

function FileCompare() {
  const [videos, setVideos] = useState<VideoEntry[]>([]);
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const [pair, setPair] = useState<{ ci: Intake; co: Intake } | null>(null);
  const [res, setRes] = useState<CompareT | null>(null);
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    l5api.videos().then(setVideos, (e: Error) => setErr(e.message));
  }, []);

  const run = async () => {
    setErr(null);
    try {
      // the reviewed drafts (if any) are what the receptionist actually signed
      const ci = draft.load(a) ?? (await l5api.intake(a));
      const co = draft.load(b) ?? (await l5api.intake(b));
      setPair({ ci, co });
      setRes(await l5api.compare(ci, co));
    } catch (e) {
      setErr((e as Error).message);
    }
  };

  const opts = videos.map((v) => ({ value: v.element, label: v.element }));
  return (
    <section className="l5">
      <div className="page-head">
        <span className="eyebrow">L5 · extra</span>
        <h2>Entrada vs salida</h2>
      </div>
      <div className="glass card card--sm bar cmp-bar">
        <div className="field grow"><span className="label">Entrada</span><GlassSelect label="Vídeo de entrada" placeholder="Elige un vídeo" value={a} onChange={setA} options={opts} /></div>
        <div className="field grow"><span className="label">Salida</span><GlassSelect label="Vídeo de salida" placeholder="Elige un vídeo" value={b} onChange={setB} options={opts} /></div>
        <button className="btn btn--filled" disabled={!a || !b} onClick={run}>Comparar</button>
      </div>
      <p className="small muted mb-0">Empareja daños por pieza + lado (y cercanía en el diagrama). Sin registro de imagen todavía: lo nuevo queda «Pendiente» para decisión humana.</p>
      {err && <Alert type="danger">{err}</Alert>}
      {res && <CompareView res={res} pair={pair} />}
    </section>
  );
}

/** match_score is 0..1; shown as a whole percentage, never above 100. */
export const matchPct = (score: number) => Math.round(Math.min(1, Math.max(0, score)) * 100);

/** The three lists plus the same sector of both videos side by side. */
function CompareView({ res, pair }: { res: CompareT; pair: { ci: Intake; co: Intake } | null }) {
  const img = (p: string | null) => (p ? <img src={l5api.fileURL(p)} alt="" /> : <div className="muted">sin fotograma</div>);
  const list = (items: CompareItem[], cls: string, title: string) => (
    <div>
      <h3>{title} ({items.length})</h3>
      {items.map((it, i) => (
        <div key={i} className={`cmp-item ${cls}`}>
          {img(it.checkin_frame)}
          {img(it.checkout_frame)}
          <div className="cap">
            {cls === "new" && <span className="badge badge--danger">Nuevo</span>}
            {zoneLabel(it.part, it.side, "")} · entrada #{it.checkin_n ?? "—"} · salida #{it.checkout_n ?? "—"}
            {it.match_score != null && ` · coincidencia ${matchPct(it.match_score)} %`}
            {cls === "new" && it.similar_rejected && (
              <div className="small muted">Parecido a una propuesta descartada en la entrada</div>
            )}
          </div>
        </div>
      ))}
    </div>
  );
  const views: View[] = ["FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"];
  const best = (i: Intake, v: View) =>
    (i.walk.keyframes ?? []).filter((k) => k.view === v && k.path).sort((x, y) => (y.sharpness ?? 0) - (x.sharpness ?? 0))[0];

  return (
    <>
      <div className="cmp-cols glass card">
        {list(res.new, "new", "Posible daño nuevo")}
        {list(res.existing, "existing", "Ya estaba a la entrada")}
        {list(res.not_seen, "not_seen", "No visto a la salida")}
      </div>
      {pair && (
        <div className="glass card">
          <h3>Mismo sector, lado a lado</h3>
          {views.map((v) => {
            const x = best(pair.ci, v), y = best(pair.co, v);
            if (!x && !y) return null;
            return (
              <div key={v} className="cmp-item existing">
                {img(x?.path ?? null)}
                {img(y?.path ?? null)}
                <div className="cap">{VIEW_ES[v]}</div>
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
