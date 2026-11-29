import { useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { ApiError, api } from "../api/client";
import { rememberKind } from "../flow";
import type { InspectionAggregate, Report } from "../api/types";
import { QrCode } from "../report/QrCode";
import { PRIORITY, STATUS } from "../report/copy";
import { Alert, Icon, toast, useLens } from "../ui/glass";
import "../report/report.css";
import { finishDraft, getDraft, patchDraft, type FrozenReport } from "../drafts";
import { draft as reviewDraft } from "../l5/api";
import { draftToSend } from "../l5/sync";
import { deliverFingerprint } from "../fingerprint";
import { useServerWait } from "../waits";

/**
 * Step 6: freeze the customer report and hand it over.
 * QR (customer scans with their own phone) · WhatsApp · copy link · print.
 * /i/demo-<name>/entregar works without a DB when the API runs with RODI_DEMO_DIR.
 * Finalize runs once per inspection on this device (each call creates a new report version);
 * reloads re-read the frozen report by its public token. "Regenerar" forces a new version.
 * The damage review is stored on the server as it is edited, so finalize builds the intake sheet from
 * the DB. Only when this device holds review changes the server lacks (a call failed) is its draft
 * sent along, so the frozen sheet is still the reviewed one.
 * TODO(L5): intake sheet PDF link next to the customer report.
 */
type Frozen = FrozenReport;
/** POST finalize answered 422: the inspection is a check-out (no customer report). */
const CHECKOUT_NO_REPORT = "CHECKOUT_NO_REPORT";
const load = (id: string): Frozen | null => {
  const r = getDraft(id)?.report;
  return r && typeof r.token === "string" ? r : null;
};
/** What the customer report and the intake sheet are built from (plate, photos, manual values,
 *  the damage review). If the receptionist went back with the flow arrows and changed any of it,
 *  both are frozen again. */
const fingerprint = (id: string) => (a: InspectionAggregate) =>
  deliverFingerprint(a, draftToSend(id, reviewDraft.load(id)));
const save = (id: string, f: Frozen) => {
  patchDraft(id, { report: f });
};

export function Deliver() {
  const { id = "" } = useParams();
  const [report, setReport] = useState<Report | null>(null);
  const [url, setUrl] = useState<string | null>(null);
  const [token, setToken] = useState<string>("");
  const [version, setVersion] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // A check-out has no customer report (the server refuses it): it ends at the comparison.
  const [checkout, setCheckout] = useState(false);
  const hero = useLens<HTMLDivElement>();
  // Generating the report is server time (not the receptionist's < 3 min).
  useServerWait(id, !checkout && !error && (!report || !url || busy));

  const finalize = useCallback((fp?: string) => {
    setError(null);
    setBusy(true);
    const fpNow = fp !== undefined ? Promise.resolve(fp) : api.getInspection(id).then(fingerprint(id), () => undefined);
    Promise.all([api.finalize(id, draftToSend(id, reviewDraft.load(id)) ?? undefined), fpNow])
      .then(([f, fp]) => {
        setReport(f.report);
        setUrl(f.public_url);
        setToken(f.public_token);
        setVersion(f.version);
        // Finalized: the draft stops being "unfinished" but keeps the frozen report.
        finishDraft(id, { report: { token: f.public_token, url: f.public_url, version: f.version, fp } });
      })
      .catch((e: Error) => {
        if (e instanceof ApiError && e.code === CHECKOUT_NO_REPORT) {
          rememberKind(id, "CHECKOUT");
          setCheckout(true);
        } else setError(e.message);
      })
      .finally(() => setBusy(false));
  }, [id]);

  const run = useCallback(() => {
    setError(null);
    if (getDraft(id)?.kind === "CHECKOUT") return setCheckout(true);
    const demo = id.startsWith("demo-");
    const frozen = demo ? { token: id, url: `${window.location.origin}/r/${id}`, version: null } : load(id);
    if (!frozen) return finalize();
    const current: Promise<string | undefined> = demo ? Promise.resolve(undefined) : api.getInspection(id).then(fingerprint(id), () => undefined);
    current
      .then((fp) => {
        // Data changed since the report was frozen: new version. Old entries (no fp) are kept.
        const was = (frozen as Frozen).fp;
        if (fp && was && fp !== was) {
          finalize(fp);
          return null;
        }
        if (fp && !was && !demo) save(id, { ...(frozen as Frozen), fp });
        return api.getPublicReport(frozen.token);
      })
      .then((p) => {
        if (!p) return;
        setReport(p.report);
        setUrl(frozen.url);
        setToken(frozen.token);
        setVersion(frozen.version);
      })
      .catch((e: Error) => (demo ? setError(e.message) : finalize()));
  }, [id, finalize]);

  useEffect(run, [run]);

  if (checkout)
    return (
      <section className="glass card deliver">
        <h2>Salida</h2>
        <Alert type="info" title="Una salida no tiene informe para el cliente">
          Termina con la comparación con la entrada.
        </Alert>
        <div className="actions-stack">
          <Link className="btn btn--filled btn--lg btn--block" to={`/i/${id}/comparar`}>
            Ver comparación con la entrada <Icon name="chevron" />
          </Link>
        </div>
      </section>
    );
  if (error)
    return (
      <section className="glass card deliver">
        <h2>Entregar</h2>
        <Alert type="danger" title="No se pudo generar el informe">{error}</Alert>
        <div className="actions-stack">
          <button className="btn btn--filled btn--lg btn--block" onClick={run}>Reintentar</button>
        </div>
      </section>
    );
  if (!report || !url)
    return (
      <section className="glass card deliver deliver-loading center" role="status">
        <div className="spinner spinner--lg" />
        <p className="muted">Generando informe…</p>
      </section>
    );

  const st = STATUS[report.overall_status];
  const top = report.recommendations.filter((r) => r.priority !== "INFO").slice(0, 3);
  const wa = `https://wa.me/?text=${encodeURIComponent(`Informe de sus neumáticos (${report.vehicle.plate ?? ""}): ${url}`)}`;
  const copy = () => navigator.clipboard?.writeText(url).then(() => toast("Enlace copiado", { type: "success" }));

  return (
    <section className="deliver stack">
      <div className="page-head">
        <span className="eyebrow">Paso 5 · Entregar</span>
        <h2>Entregar al cliente</h2>
      </div>

      {/* The QR comes first: it is what the customer scans, and must be fully on screen at 390×844
          without scrolling and clear of the tab bar. The status summary follows it. */}
      <div ref={hero} className="glass glass--lens card qr-card">
        <div className="qr-box">
          <QrCode text={url} size={220} />
        </div>
        <p className="small muted center mb-0">El cliente escanea con la cámara de su móvil</p>
      </div>

      <div className={`headline glass card tone-${st.tone}`}>
        <span className={`tone-pill tone-pill--lg tone-${st.tone}`}>{st.label}</span>
        <div className="headline-text">{report.summary_es}</div>
        {top.length > 0 && (
          <ul className="deliver-recs">
            {top.map((r) => (
              <li key={r.code + r.scope}>
                <strong>{PRIORITY[r.priority]}:</strong> {r.text_es}
              </li>
            ))}
          </ul>
        )}
      </div>

      <div className="deliver-actions">
        <a className="btn btn--filled btn--xl btn--block" href={wa} target="_blank" rel="noreferrer noopener">
          <Icon name="share" /> Enviar por WhatsApp
        </a>
        <div className="grid grid-2">
          <button className="btn btn--lg" onClick={copy}>Copiar enlace</button>
          {/* RODI-style A4 document with signature page (its print button gives the same A4 layout as the PDF). */}
          <a className="btn btn--lg" href={`/api/v1/public/${token}/report.html`} target="_blank" rel="noreferrer noopener">
            Imprimir para firmar
          </a>
        </div>
        <a className="btn btn--plain btn--block" href={url} target="_blank" rel="noreferrer noopener">
          Ver como el cliente <Icon name="chevron" />
        </a>
      </div>

      <p className="xsmall subtle center link-text mb-0">
        {url}
        {version != null && <> · informe v{version}</>}
        {!id.startsWith("demo-") && (
          <>
            {" · "}
            <button className={`btn btn--plain btn--sm ${busy ? "is-loading" : ""}`} onClick={() => finalize()} disabled={busy}>Regenerar</button>
          </>
        )}
      </p>
    </section>
  );
}
