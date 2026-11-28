import type { Report, WheelPos } from "../api/types";
import { mm, STATUS } from "./copy";

// Top view, front at the top. Seen from above with the front up, the vehicle's
// own LEFT (driver's side in Spain) is screen-left — the same convention as the
// L5 intake diagram (ARCHITECTURE §3).
const TYRES: Record<WheelPos, { x: number; y: number; labelX: number; anchor: "end" | "start" }> = {
  FL: { x: 22, y: 78, labelX: 14, anchor: "end" },
  FR: { x: 152, y: 78, labelX: 186, anchor: "start" },
  RL: { x: 22, y: 246, labelX: 14, anchor: "end" },
  RR: { x: 152, y: 246, labelX: 186, anchor: "start" },
};
const TW = 26;
const TH = 58;

export function CarDiagram({
  report,
  selected,
  onSelect,
}: {
  report: Report;
  selected: WheelPos | null;
  onSelect: (p: WheelPos) => void;
}) {
  return (
    <svg className="car" viewBox="-60 0 320 380" role="group" aria-label="Vista superior del coche. Toque una rueda para ver el detalle.">
      <text x="100" y="12" textAnchor="middle" className="car-front">▲ DELANTE</text>
      {/* body */}
      <rect x="36" y="24" width="128" height="330" rx="44" className="car-body" />
      <path d="M52 112 Q100 92 148 112 L140 150 Q100 140 60 150 Z" className="car-glass" />
      <path d="M60 282 Q100 290 140 282 L146 306 Q100 318 54 306 Z" className="car-glass" />
      <rect x="62" y="156" width="76" height="120" rx="12" className="car-roof" />
      <rect x="24" y="120" width="14" height="9" rx="3" className="car-body" />
      <rect x="162" y="120" width="14" height="9" rx="3" className="car-body" />
      <text x="100" y="222" textAnchor="middle" className="car-side">IZQ ◀ ▶ DCHA</text>
      {(Object.keys(TYRES) as WheelPos[]).map((pos) => {
        const t = TYRES[pos];
        const w = report.wheels[pos];
        const st = STATUS[w.status];
        const sel = selected === pos;
        return (
          <g
            key={pos}
            role="button"
            tabIndex={0}
            aria-pressed={sel}
            aria-label={`Rueda ${pos}: ${st.label}, mínimo ${mm(w.min_mm)}`}
            className={`tyre tone-${st.tone}${sel ? " selected" : ""}`}
            onClick={() => onSelect(pos)}
            onKeyDown={(e) => (e.key === "Enter" || e.key === " ") && onSelect(pos)}
          >
            {/* generous invisible hit area (>= 44 px on a 390 px screen) */}
            <rect x={t.anchor === "end" ? t.x - 70 : t.x - 8} y={t.y - 14} width={TW + 78} height={TH + 28} className="hit" />
            <rect x={t.x} y={t.y} width={TW} height={TH} rx="7" className="tyre-shape" />
            <text x={t.labelX} y={t.y + 24} textAnchor={t.anchor} className="tyre-mm">
              {mm(w.min_mm)}
            </text>
            <text x={t.labelX} y={t.y + 44} textAnchor={t.anchor} className="tyre-label">
              {st.label}
            </text>
          </g>
        );
      })}
    </svg>
  );
}
