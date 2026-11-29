import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api, subscribe } from "../api/client";
import type { InspectionAggregate, TreadStatus, WheelPos } from "../api/types";
import { Icon } from "../ui/glass";
import { getDraft, markWheelDone, patchDraft } from "../drafts";

/** Step 1: top view, FL -> FR -> RR -> RL (natural walk). The next wheel glows.
 *  Tiles sit where the wheel is (left wheels left = vehicle's own sides), see .wt-* in rodi-glass.css. */
const ORDER: WheelPos[] = ["FL", "FR", "RR", "RL"];
const LABEL: Record<WheelPos, string> = {
  FL: "Delantera izquierda",
  FR: "Delantera derecha",
  RL: "Trasera izquierda",
  RR: "Trasera derecha",
};
const TONE: Record<TreadStatus, [string, string]> = {
  OK: ["ok", "Bien"],
  PLAN: ["plan", "Planificar"],
  CHANGE: ["change", "Cambiar"],
  ILLEGAL: ["illegal", "Ilegal"],
  UNKNOWN: ["unknown", "Sin medir"],
};

export function WheelMap() {
  const { id = "" } = useParams();
  const [agg, setAgg] = useState<InspectionAggregate | null>(null);
  // Local "uploaded" marks so progress shows even before the backend jobs report back.
  const done = readDone(id);

  useEffect(() => {
    let live = true;
    const load = () =>
      api.getInspection(id).then((a) => {
        if (!live) return;
        setAgg(a);
        if (a.plate && getDraft(id)?.plate !== a.plate) patchDraft(id, { plate: a.plate });
      }, () => {});
    load();
    const off = subscribe(id, { "tyre.decoded": load, "tread.measured": load, "media.stored": load });
    return () => {
      live = false;
      off();
    };
  }, [id]);

  const has = (pos: WheelPos, kind: "SIDEWALL" | "TREAD") =>
    done.has(`${pos}:${kind}`) ||
    (kind === "SIDEWALL" ? !!agg?.tyres[pos] : !!agg?.tread[pos]) ||
    !!agg?.media.some((m) => m.wheel_pos === pos && m.kind === kind);
  const complete = (pos: WheelPos) => has(pos, "SIDEWALL") && has(pos, "TREAD");
  const next = ORDER.find((p) => !complete(p));
  const allDone = !next;

  return (
    <section className="glass card">
      <div className="page-head">
        <span className="eyebrow">Paso 2 · {ORDER.filter(complete).length} de 4 ruedas</span>
        <h2>Ruedas</h2>
        <p>Flanco (medida) y banda (profundidad) de cada rueda. Empieza por la que brilla.</p>
      </div>

      <div className="wheelmap">
        <svg className="car-top" viewBox="0 0 100 200" aria-hidden="true">
          <text x="50" y="9" textAnchor="middle">DELANTE</text>
          <rect x="18" y="16" width="64" height="176" rx="22" className="car-body" />
          <path d="M27 62 Q50 52 73 62 L70 80 Q50 74 30 80 Z" className="car-win" />
          <path d="M30 150 Q50 156 70 150 L73 164 Q50 172 27 164 Z" className="car-win" />
          {(["FL", "FR", "RL", "RR"] as WheelPos[]).map((p) => (
            <rect key={p} x={p.endsWith("L") ? 9 : 81} y={p.startsWith("F") ? 40 : 138} width="10" height="26" rx="3"
              className={`car-wheel ${complete(p) ? "is-done" : p === next ? "is-next" : ""}`} />
          ))}
        </svg>

        {ORDER.map((pos) => {
          const tyre = agg?.tyres[pos];
          const tread = agg?.tread[pos];
          const tone = tread?.status ? TONE[tread.status] : null;
          const lowConf = tyre?.confidence != null && tyre.confidence < 0.6;
          return (
            <div key={pos} className={`wheel-tile wt-${pos} glass-inset ${pos === next ? "is-next" : ""}`}>
              <h3>
                <span>{LABEL[pos]}</span>
                <span className="pos">{pos}</span>
              </h3>
              <div className={`tyre-size ${lowConf ? "low-conf" : ""}`}>
                {tyre?.normalized ?? (has(pos, "SIDEWALL") ? "Leyendo flanco…" : " ")}
              </div>
              <Link className="btn" to={`/i/${id}/rueda/${pos}/flanco`}>
                Flanco {has(pos, "SIDEWALL") ? <span className="ok"><Icon name="check" /></span> : <Icon name="camera" />}
              </Link>
              <Link className="btn" to={`/i/${id}/rueda/${pos}/banda`}>
                Banda {has(pos, "TREAD") ? <span className="ok"><Icon name="check" /></span> : <Icon name="camera" />}
              </Link>
              {tone && (
                <span className={`tone-pill tone-${tone[0]}`}>
                  {tone[1]}
                  {tread?.min_mm != null && ` · ${tread.min_mm.toFixed(1).replace(".", ",")} mm`}
                </span>
              )}
            </div>
          );
        })}
      </div>

      <div className="actions-stack">
        {next ? (
          <Link className="btn btn--filled btn--xl btn--block" to={`/i/${id}/rueda/${next}/${has(next, "SIDEWALL") ? "banda" : "flanco"}`}>
            {LABEL[next]}: {has(next, "SIDEWALL") ? "banda" : "flanco"} <Icon name="chevron" />
          </Link>
        ) : null}
        <Link className={`btn btn--lg btn--block ${allDone ? "btn--filled" : ""}`} to={`/i/${id}/vuelta`}>
          <Icon name="video" /> {allDone ? "Siguiente: vuelta 360°" : "Saltar a la vuelta 360°"}
        </Link>
      </div>
    </section>
  );
}

/** Wheel steps the receptionist finished on this device (capture screens write these). */
export function markDone(id: string, pos: WheelPos, kind: "SIDEWALL" | "TREAD") {
  markWheelDone(id, pos, kind);
}
function readDone(id: string): Set<string> {
  const wheels = getDraft(id)?.wheels ?? {};
  return new Set(Object.entries(wheels).flatMap(([p, w]) => (w?.done ?? []).map((k) => `${p}:${k}`)));
}
