import { useEffect, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import type { PublicReport, Recommendation, Report, TreadStatus, WheelPos } from "../api/types";
import { CarDiagram } from "../report/CarDiagram";
import { ZoneBars } from "../report/ZoneBars";
import { ACTION, deltaMM, historyRows, MEANING, mm, PRIORITY, sourceLabel, STATUS, WEAR, WHEEL_NAME } from "../report/copy";
import { Alert, Icon, useLens } from "../ui/glass";
import "../report/report.css";

const POS: WheelPos[] = ["FL", "FR", "RL", "RR"];
const SEV: Record<TreadStatus, number> = { OK: 0, UNKNOWN: 1, PLAN: 2, CHANGE: 3, ILLEGAL: 4 };

/** Wheel shown first: the worst one, so the customer sees the problem without tapping. */
function worstWheel(r: Report): WheelPos {
  return POS.reduce((a, b) => (SEV[r.wheels[b].status] > SEV[r.wheels[a].status] ? b : a), "FL" as WheelPos);
}

/** Headline tone: the tread status, raised to amber when non-tread actions exist (age, mismatch). */
function headlineTone(r: Report): string {
  const tone = STATUS[r.overall_status].tone;
  if (tone === "ok" && r.recommendations.some((x) => x.priority === "ACTION" || x.priority === "URGENT")) return "plan";
  return tone;
}

function scopeWheel(rec: Recommendation): WheelPos | null {
  if (rec.scope === "AXLE_FRONT") return "FL";
  if (rec.scope === "AXLE_REAR") return "RL";
  return rec.scope === "VEHICLE" ? null : rec.scope;
}

/** Public customer page /r/:token (no login, unguessable token). */
export function CustomerReport() {
  const { token = "" } = useParams();
  const [params] = useSearchParams();
  const [data, setData] = useState<PublicReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [sel, setSel] = useState<WheelPos | null>(null);
  const head = useLens<HTMLElement>();

  useEffect(() => {
    let live = true;
    api
      .getPublicReport(token)
      .then((d) => {
        if (!live) return;
        setData(d);
        setSel(worstWheel(d.report));
        document.title = `Informe de neumáticos · ${d.report.vehicle.plate ?? ""}`;
      })
      .catch((e: Error) => live && setError(e.message));
    return () => {
      live = false;
    };
  }, [token]);

  // ?print=1 (old Deliver link): hand over to the RODI-style printable document.
  useEffect(() => {
    if (data && params.get("print") === "1") window.location.replace(data.pdf_url ?? data.html_url);
  }, [data, params]);

  if (error)
    return (
      <section className="cr cr-error glass glass--thick card">
        <h1>Informe no disponible</h1>
        <Alert type="warning">El enlace no es válido o ha caducado. Pida uno nuevo en el taller.</Alert>
      </section>
    );
  if (!data) return <section className="cr cr-loading glass card" role="status"><div className="spinner spinner--lg" /> Cargando informe…</section>;

  const r = data.report;
  const tone = headlineTone(r);
  const w = sel ? r.wheels[sel] : null;
  const hist = historyRows(r.history);
  const date = new Date(data.inspected_at ?? r.ref_date).toLocaleDateString("es-ES", {
    day: "numeric",
    month: "long",
    year: "numeric",
  });

  const share = async () => {
    const url = window.location.href.split("?")[0];
    if (navigator.share) await navigator.share({ title: "Informe de neumáticos", url }).catch(() => {});
    else await navigator.clipboard?.writeText(url);
  };

  return (
    <article className="cr">
      <header ref={head} className="cr-head glass glass--lens card">
        <div className="cr-brand"><span className="brand-mark rodi-mark" aria-hidden="true" />Rodi Vision · informe de neumáticos</div>
        <h1>{r.vehicle.plate ?? "Su vehículo"}</h1>
        <div className="cr-sub">
          {r.vehicle.make_model && <span>{r.vehicle.make_model} · </span>}
          revisado el {date}
        </div>
      </header>

      {data.demo && <Alert type="info">Ejemplo con datos inventados (modo demostración).</Alert>}
      {data.draft && <Alert type="warning">Borrador: el técnico todavía no ha cerrado la revisión.</Alert>}

      <section className={`headline glass glass--thick card tone-${tone}`} aria-live="polite">
        <span className={`tone-pill tone-pill--lg tone-${tone}`}>{STATUS[r.overall_status].label}</span>
        <div className="headline-text">{r.summary_es}</div>
      </section>

      <section className="glass card" aria-labelledby="cr-recs">
        <h2 id="cr-recs">Qué recomendamos</h2>
        <ol className="recs">
          {r.recommendations.map((rec) => (
            <li
              key={rec.code + rec.scope}
              className={`rec glass-inset prio-${rec.priority.toLowerCase()}${scopeWheel(rec) ? " is-link" : ""}`}
              onClick={() => {
                const p = scopeWheel(rec);
                if (p) setSel(p);
              }}
            >
              <span className="rec-prio">{PRIORITY[rec.priority]}</span>
              <span>
                {rec.text_es}
                {rec.estimate && <span className="badge est-badge">Estimación</span>}
              </span>
            </li>
          ))}
        </ol>
      </section>

      <section className="glass card">
        <h2>Sus ruedas</h2>
        <p className="hint no-print">Toque una rueda para ver el detalle.</p>
        <CarDiagram report={r} selected={sel} onSelect={setSel} />
        {w && (
          <div className={`wheel glass-inset tone-${STATUS[w.status].tone}`}>
            <div className="wheel-head">
              <strong>{WHEEL_NAME[w.wheel_pos]}</strong>
              <span className={`tone-pill tone-${STATUS[w.status].tone}`}>{STATUS[w.status].label}</span>
            </div>
            <ZoneBars wheel={w} />
            <p className="wheel-min">
              Punto más gastado: <strong>{mm(w.min_mm)}</strong> <span className="muted">(nuevo ≈ 8 mm)</span>
            </p>
            <p className="wheel-wear">{WEAR[w.wear_pattern]}</p>
            <p className="wheel-source"><span className="badge">{sourceLabel(w.tread_source, w.tread_confidence)}</span></p>
            {w.tyre && (
              <p className="muted small">
                {w.tyre.size ?? "Medida no leída"}
                {w.tyre.load_index != null && ` · ${w.tyre.load_index}${w.tyre.speed_symbol ?? ""}`}
                {w.tyre.age_years != null && ` · fabricado hace ${w.tyre.age_years} año${w.tyre.age_years === 1 ? "" : "s"}`}
              </p>
            )}
          </div>
        )}
      </section>


      {hist.length > 0 && r.history && (
        <section className="glass card wear-history">
          <h2>Desde su última visita</h2>
          <p className="hint">{r.history.text_es}</p>
          <ul className="wear-list">
            {hist.map(({ pos, wear }) => (
              <li key={pos} className="wear-item glass-inset is-link" onClick={() => setSel(pos)}>
                <div className="wear-head">
                  <strong>{WHEEL_NAME[pos]}</strong>
                  <span className={`wear-delta${wear.tyre_changed ? " is-new" : ""}`}>
                    {wear.tyre_changed ? "Neumático distinto" : deltaMM(wear.delta_mm)}
                  </span>
                </div>
                <p>
                  {wear.text_es}
                  {wear.mm_per_month != null && <span className="badge est-badge">Estimación</span>}
                </p>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section className="glass card meaning">
        <h2>¿Qué significa para mí?</h2>
        <p>{MEANING[r.overall_status]}</p>
      </section>

      <section className="glass card">
        <h2>Cómo leer los colores</h2>
        <ul className="tone-legend">
          {(["OK", "PLAN", "CHANGE", "ILLEGAL"] as TreadStatus[]).map((s) => (
            <li key={s}>
              <span className={`tone-pill tone-${STATUS[s].tone}`}>{STATUS[s].label}</span>
              <span>
                <strong>{STATUS[s].range}</strong> · {ACTION[s]}
              </span>
            </li>
          ))}
        </ul>
        <p className="muted small">El mínimo legal en España es 1,6 mm. Un neumático nuevo tiene unos 8 mm de dibujo.</p>
      </section>

      {/* Print / PDF: every wheel, no interaction needed. */}
      <section className="glass card print-only">
        <h2>Detalle por rueda</h2>
        <table className="print-table">
          <thead>
            <tr>
              <th>Rueda</th>
              <th>Interior</th>
              <th>Centro</th>
              <th>Exterior</th>
              <th>Mínimo</th>
              {hist.length > 0 && <th>Cambio</th>}
              <th>Estado</th>
            </tr>
          </thead>
          <tbody>
            {POS.map((p) => {
              const x = r.wheels[p];
              return (
                <tr key={p}>
                  <td>
                    {WHEEL_NAME[p]}
                    <div className="small muted">{sourceLabel(x.tread_source, x.tread_confidence)}</div>
                  </td>
                  <td>{mm(x.inner_mm)}</td>
                  <td>{mm(x.center_mm)}</td>
                  <td>{mm(x.outer_mm)}</td>
                  <td>
                    <strong>{mm(x.min_mm)}</strong>
                  </td>
                  {hist.length > 0 && <td>{r.history?.wheels[p] ? deltaMM(r.history.wheels[p]!.delta_mm) : "—"}</td>}
                  <td>
                    <span className={`tone-pill tone-${STATUS[x.status].tone}`}>{STATUS[x.status].label}</span>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </section>

      <div className="actions no-print">
        {/* Print = the RODI-style A4 document (server template), not this page. */}
        <a className="btn btn--lg btn--block" href={data.pdf_url ?? data.html_url} target="_blank" rel="noreferrer noopener">
          <Icon name="report" /> {data.pdf_url ? "Descargar PDF" : "Informe para imprimir"}
        </a>
        <a className="btn btn--lg btn--block" href={`${data.html_url}?lang=ca`} target="_blank" rel="noreferrer noopener">
          Informe en català
        </a>
        <button className="btn btn--lg btn--block" onClick={share}>
          <Icon name="share" /> Compartir
        </button>
      </div>

      <footer className="cr-foot">
        <p>Izquierda y derecha son las del propio coche, vistas desde el asiento del conductor.</p>
        <p>
          Las medidas «con la app» se estiman a partir de fotos. Si una está cerca de un límite, pida una medición con
          profundímetro.
        </p>
      </footer>
    </article>
  );
}
