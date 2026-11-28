import { useParams } from "react-router-dom";

/**
 * Public customer page /r/:token (no login, unguessable token).
 * L4 option A: the report is server-rendered by Go (html/template, same template
 * as the PDF). In production rodi-api answers /r/{token} itself; this SPA route
 * only matters in Vite dev (where /api is proxied), so it embeds the same HTML.
 */
export function CustomerReport() {
  const { token = "" } = useParams();
  const src = `/api/v1/public/${encodeURIComponent(token)}/report.html`;
  return (
    <iframe
      title="Informe del vehículo"
      src={src}
      style={{ position: "fixed", inset: 0, width: "100%", height: "100%", border: 0, background: "#fff" }}
    />
  );
}
