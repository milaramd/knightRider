import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { l5api } from "./api";
import type { VideoEntry } from "./types";
import "./l5.css";

/** Processed walk-around videos (rodi-grade l5 → out/l5), served by rodi-api. */
export function L5Index() {
  const [v, setV] = useState<VideoEntry[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    l5api.videos().then(setV, (e: Error) => setErr(e.message));
  }, []);
  return (
    <section className="l5">
      <h2>Vueltas 360° procesadas</h2>
      {err && <p className="banner">{err} — ¿está rodi-api en marcha y existe out/l5 (make demo-seed)?</p>}
      {v?.length === 0 && <p className="muted">Ninguna todavía: <code>make demo-seed</code>.</p>}
      <ul>
        {v?.map((x) => (
          <li key={x.element}>
            <Link to={`/l5/${encodeURIComponent(x.element)}`}>{x.element}</Link>{" "}
            <span className="muted">{x.ok ? `${x.n_keyframes} fotogramas · vuelta ${x.direction}` : `error: ${x.error}`}</span>
          </li>
        ))}
      </ul>
      <p><Link to="/l5/comparar">Entrada vs salida</Link></p>
    </section>
  );
}
