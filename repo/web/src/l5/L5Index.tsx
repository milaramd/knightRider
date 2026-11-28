import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { l5api } from "./api";
import { Icon } from "../ui/glass";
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
    <section className="l5 l5-videos glass card">
      <div className="page-head">
        <span className="eyebrow">L5 · sin base de datos</span>
        <h2>Vueltas 360° procesadas</h2>
      </div>
      {err && <p className="banner alert alert--warning">{err} — ¿está rodi-api en marcha y existe out/l5 (make demo-seed)?</p>}
      {v == null && !err && <div className="row"><span className="spinner" /> <span className="muted">Cargando…</span></div>}
      {v?.length === 0 && <p className="muted">Ninguna todavía: <code>make demo-seed</code>.</p>}
      <ul className="list">
        {v?.map((x) => (
          <li key={x.element}>
            <Link className="list-item glass-inset" to={`/l5/${encodeURIComponent(x.element)}`}>
              <span className="icon-tile"><Icon name="video" /></span>
              <span className="grow">
                <b>{x.element}</b>
                <span className="meta">{x.ok ? `${x.n_keyframes} fotogramas · vuelta ${x.direction}` : `error: ${x.error}`}</span>
              </span>
              {x.ok ? <span className="badge badge--success">Listo</span> : <span className="badge badge--danger">Error</span>}
            </Link>
          </li>
        ))}
      </ul>
      <Link className="btn btn--lg btn--block" to="/l5/comparar">Entrada vs salida</Link>
    </section>
  );
}
