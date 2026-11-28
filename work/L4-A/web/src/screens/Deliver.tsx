import { useEffect, useState } from "react";
import { useParams } from "react-router-dom";
import { api } from "../api/client";
import type { InspectionAggregate } from "../api/types";

/**
 * Step 6: hand the report to the customer in < 10 s.
 * Customer link (WhatsApp / copy), PDF to print, preview.
 * TODO(L4): QR code of the customer link (needs a QR lib; jury phones can scan it).
 * TODO(L5): intake sheet PDF link once /intake.pdf exists.
 */
export function Deliver() {
  const { id = "" } = useParams();
  const [agg, setAgg] = useState<InspectionAggregate | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    api.getInspection(id).then(setAgg, (e: Error) => setErr(e.message));
  }, [id]);

  if (err) return <section className="stub"><h2>Entregar</h2><p>{err}</p></section>;
  if (!agg) return <section className="stub"><h2>Entregar</h2><p>Cargando…</p></section>;

  const publicURL = `${window.location.origin}/r/${agg.public_token}`;
  const msg = `Hola, este es el informe de los neumáticos de su vehículo ${agg.plate}: ${publicURL}`;
  return (
    <section className="stub">
      <h2>Entregar · {agg.plate}</h2>
      <p>
        <a className="button" href={`https://wa.me/?text=${encodeURIComponent(msg)}`} target="_blank" rel="noreferrer">
          Enviar por WhatsApp
        </a>
      </p>
      <p>
        <button onClick={() => navigator.clipboard?.writeText(publicURL)}>Copiar enlace del cliente</button>
      </p>
      <p>
        <a href={`/api/v1/inspections/${agg.id}/report.pdf`} target="_blank" rel="noreferrer">PDF para imprimir y firmar</a>
        {" · "}
        <a href={`/api/v1/inspections/${agg.id}/report.html`} target="_blank" rel="noreferrer">Vista previa</a>
      </p>
      <p><small>{publicURL}</small></p>
    </section>
  );
}
