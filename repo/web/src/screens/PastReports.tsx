import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import type { ReportListItem } from "../api/types";
import { STATUS } from "../report/copy";
import { Alert, Icon, toast } from "../ui/glass";
import { startCheckout } from "../checkout";
import { CustomerReport } from "./CustomerReport";

const WHEN = new Intl.DateTimeFormat("es-ES", { dateStyle: "medium", timeStyle: "short" });

/** Staff log of finalized customer reports (/informes): a row opens the full report. A finished
 *  check-in also offers "Salida": the check-out walk-around of the same car, compared with it
 *  afterwards (it never adds a step to the check-in flow). */
export function PastReports() {
  const [rows, setRows] = useState<ReportListItem[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [starting, setStarting] = useState<string | null>(null);
  const nav = useNavigate();

  const checkout = async (r: ReportListItem) => {
    setStarting(r.inspection_id);
    try {
      nav(await startCheckout(r.inspection_id, r.plate));
    } catch (e) {
      toast(`No se pudo registrar la salida de ${r.plate}: ${(e as Error).message}`, { type: "danger" });
      setStarting(null);
    }
  };

  const load = useCallback(() => {
    let live = true;
    setErr(null);
    setRows(null);
    api.listReports().then(
      (r) => live && setRows(r),
      (e: Error) => live && setErr(e.message),
    );
    return () => {
      live = false;
    };
  }, []);
  useEffect(load, [load]);

  return (
    <section className="glass card past-reports">
      <div className="page-head">
        <span className="eyebrow">Historial</span>
        <h2>Informes</h2>
        <p>Último informe cerrado de cada vehículo, del más reciente al más antiguo.</p>
      </div>

      {err && (
        <>
          <Alert type="warning">No se han podido cargar los informes: {err}</Alert>
          <button type="button" className="btn btn--lg btn--block" onClick={load}>
            Reintentar
          </button>
        </>
      )}
      {rows == null && !err && (
        <div className="row" role="status">
          <span className="spinner" /> <span className="muted">Cargando…</span>
        </div>
      )}
      {rows?.length === 0 && (
        <div className="empty">
          <p className="muted">Todavía no hay informes. Aparecen aquí al entregar una recepción al cliente.</p>
          <Link className="btn btn--lg" to="/recepcion/nueva">Nueva recepción</Link>
        </div>
      )}

      {!!rows?.length && (
        <ul className="list" aria-label="Informes entregados">
          {rows.map((r) => {
            const st = STATUS[r.overall_status || "UNKNOWN"];
            return (
              <li key={r.inspection_id} className="report-row glass-inset">
                <Link className="list-item" to={`/informes/${encodeURIComponent(r.public_token)}`}>
                  <span className="grow">
                    <b>{r.plate}</b>
                    <span className="meta">
                      <time dateTime={r.created_at}>{WHEN.format(new Date(r.created_at))}</time> · v{r.version}
                      {r.created_by && ` · ${r.created_by}`}
                    </span>
                  </span>
                  <span className={`tone-pill tone-${st.tone}`}>{st.label}</span>
                  <Icon name="chevron" />
                </Link>
                {r.kind !== "CHECKOUT" && (
                  <button
                    type="button"
                    className={`btn btn--plain report-out ${starting === r.inspection_id ? "is-loading" : ""}`}
                    disabled={starting !== null}
                    aria-label={`Registrar salida de ${r.plate}`}
                    title="Registrar salida"
                    onClick={() => void checkout(r)}
                  >
                    <Icon name="car" /> Salida
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

/** /informes/:token: the same view the customer gets, inside the staff chrome, with a way back. */
export function StaffReport() {
  return (
    <>
      <Link className="btn btn--lg btn--plain staff-report-back" to="/informes">
        <Icon name="back" /> Informes
      </Link>
      <CustomerReport />
    </>
  );
}
