import { useCallback, useEffect, useState } from "react";
import { useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Report } from "../api/types";
import { QrCode } from "../report/QrCode";
import { PRIORITY, STATUS } from "../report/copy";
import "../report/report.css";

/**
 * Step 6: freeze the customer report and hand it over.
 * QR (customer scans with their own phone) · WhatsApp · copy link · print.
 * /i/demo-<name>/entregar works without a DB when the API runs with RODI_DEMO_DIR.
 * TODO(L5): intake sheet PDF link next to the customer report.
 */
export function Deliver() {
  const { id = "" } = useParams();
  const [report, setReport] = useState<Report | null>(null);
  const [url, setUrl] = useState<string | null>(null);
  const [token, setToken] = useState<string>("");
  const [version, setVersion] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const run = useCallback(() => {
    setError(null);
    if (id.startsWith("demo-")) {
      api
        .getPublicReport(id)
        .then((p) => {
          setReport(p.report);
          setUrl(`${window.location.origin}/r/${id}`);
          setToken(id);
        })
        .catch((e: Error) => setError(e.message));
      return;
    }
    api
      .finalize(id)
      .then((f) => {
        setReport(f.report);
        setUrl(f.public_url);
        setToken(f.public_token);
        setVersion(f.version);
      })
      .catch((e: Error) => setError(e.message));
  }, [id]);

  useEffect(run, [run]);

  if (error)
    return (
      <section className="deliver">
        <h2>Entregar</h2>
        <p className="error">No se pudo generar el informe: {error}</p>
        <button className="primary" onClick={run}>
          Reintentar
        </button>
      </section>
    );
  if (!report || !url) return <section className="deliver">Generando informe…</section>;

  const st = STATUS[report.overall_status];
  const top = report.recommendations.filter((r) => r.priority !== "INFO").slice(0, 3);
  const wa = `https://wa.me/?text=${encodeURIComponent(`Informe de sus neumáticos (${report.vehicle.plate ?? ""}): ${url}`)}`;

  return (
    <section className="deliver">
      <h2>Entregar al cliente</h2>
      <div className={`headline tone-${st.tone}`}>
        <div className="headline-status">{st.label}</div>
        <div className="headline-text">{report.summary_es}</div>
      </div>
      {top.length > 0 && (
        <ul className="deliver-recs">
          {top.map((r) => (
            <li key={r.code + r.scope}>
              <strong>{PRIORITY[r.priority]}:</strong> {r.text_es}
            </li>
          ))}
        </ul>
      )}

      <div className="qr-box">
        <QrCode text={url} size={232} />
        <p className="small">El cliente escanea con la cámara de su móvil</p>
      </div>

      <div className="deliver-actions">
        <a className="btn primary" href={wa} target="_blank" rel="noreferrer noopener">
          Enviar por WhatsApp
        </a>
        <button
          className="btn-secondary"
          onClick={() => navigator.clipboard?.writeText(url).then(() => setCopied(true))}
        >
          {copied ? "Enlace copiado" : "Copiar enlace"}
        </button>
        {/* RODI-style A4 document with signature page (its print button gives the same A4 layout as the PDF). */}
        <a className="btn-secondary" href={`/api/v1/public/${token}/report.html`} target="_blank" rel="noreferrer noopener">
          Imprimir para firmar
        </a>
        <a className="btn-secondary" href={url} target="_blank" rel="noreferrer noopener">
          Ver como el cliente
        </a>
      </div>
      <p className="muted small link-text">{url}</p>
      {version != null && <p className="muted small">Informe v{version} guardado.</p>}
    </section>
  );
}
