import { useCallback, useEffect, useState } from "react";
import { useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Report } from "../api/types";
import { QrCode } from "../report/QrCode";
import { PRIORITY, STATUS } from "../report/copy";
import { Alert, Icon, toast, useLens } from "../ui/glass";
import "../report/report.css";

/**
 * Step 6: freeze the customer report and hand it over.
 * QR (customer scans with their own phone) · WhatsApp · copy link · print.
 * /i/demo-<name>/entregar works without a DB when the API runs with RODI_DEMO_DIR.
 * Finalize runs once per inspection on this device (each call creates a new report version);
 * reloads re-read the frozen report by its public token. "Regenerar" forces a new version.
 * TODO(L5): intake sheet PDF link next to the customer report.
 */
interface Frozen { token: string; url: string; version: number | null }
const KEY = (id: string) => `rodi:report:${id}`;
const load = (id: string): Frozen | null => {
  try { return JSON.parse(localStorage.getItem(KEY(id)) ?? "null") as Frozen | null; } catch { return null; }
};
const save = (id: string, f: Frozen) => {
  try { localStorage.setItem(KEY(id), JSON.stringify(f)); } catch { /* private mode */ }
};

export function Deliver() {
  const { id = "" } = useParams();
  const [report, setReport] = useState<Report | null>(null);
  const [url, setUrl] = useState<string | null>(null);
  const [token, setToken] = useState<string>("");
  const [version, setVersion] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const hero = useLens<HTMLDivElement>();

  const finalize = useCallback(() => {
    setError(null);
    setBusy(true);
    api
      .finalize(id)
      .then((f) => {
        setReport(f.report);
        setUrl(f.public_url);
        setToken(f.public_token);
        setVersion(f.version);
        save(id, { token: f.public_token, url: f.public_url, version: f.version });
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setBusy(false));
  }, [id]);

  const run = useCallback(() => {
    setError(null);
    const demo = id.startsWith("demo-");
    const frozen = demo ? { token: id, url: `${window.location.origin}/r/${id}`, version: null } : load(id);
    if (!frozen) return finalize();
    api
      .getPublicReport(frozen.token)
      .then((p) => {
        setReport(p.report);
        setUrl(frozen.url);
        setToken(frozen.token);
        setVersion(frozen.version);
      })
      .catch((e: Error) => (demo ? setError(e.message) : finalize()));
  }, [id, finalize]);

  useEffect(run, [run]);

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
      <section className="glass card deliver center">
        <div className="spinner spinner--lg" style={{ margin: "var(--sp-6) auto var(--sp-3)" }} />
        <p className="muted">Generando informe…</p>
      </section>
    );

  const st = STATUS[report.overall_status];
  const top = report.recommendations.filter((r) => r.priority !== "INFO").slice(0, 3);
  const wa = `https://wa.me/?text=${encodeURIComponent(`Informe de sus neumáticos (${report.vehicle.plate ?? ""}): ${url}`)}`;
  const copy = () => navigator.clipboard?.writeText(url).then(() => toast("Enlace copiado", { type: "success" }));

  return (
    <section className="deliver stack" style={{ ["--gap" as string]: "var(--sp-4)" }}>
      <div className="page-head">
        <span className="eyebrow">Paso 5 · Entregar</span>
        <h2>Entregar al cliente</h2>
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

      <div ref={hero} className="glass glass--lens card qr-card">
        <div className="qr-box">
          <QrCode text={url} size={220} />
        </div>
        <p className="small muted center mb-0">El cliente escanea con la cámara de su móvil</p>
      </div>

      <div className="deliver-actions">
        <a className="btn btn--filled btn--xl btn--block" href={wa} target="_blank" rel="noreferrer noopener">
          <Icon name="share" /> Enviar por WhatsApp
        </a>
        <div className="grid grid-2" style={{ gap: "var(--sp-3)" }}>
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
            <button className={`btn btn--plain btn--sm ${busy ? "is-loading" : ""}`} onClick={finalize} disabled={busy}>Regenerar</button>
          </>
        )}
      </p>
    </section>
  );
}
