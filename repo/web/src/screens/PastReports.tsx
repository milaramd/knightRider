import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { ReportListItem } from "../api/types";
import { STATUS } from "../report/copy";
import { Alert, Icon } from "../ui/glass";
import { CustomerReport } from "./CustomerReport";

const WHEN = new Intl.DateTimeFormat("es-ES", { dateStyle: "medium", timeStyle: "short" });

/** Staff log of finalized customer reports (/informes). Read-only: a row opens the full report. */
export function PastReports() {
  const [rows, setRows] = useState<ReportListItem[] | null>(null);
  const [err, setErr] = useState<string | null>(null);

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
              <li key={r.inspection_id}>
                <Link className="list-item glass-inset" to={`/informes/${encodeURIComponent(r.public_token)}`}>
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
