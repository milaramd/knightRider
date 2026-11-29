import type { MouseEvent } from "react";
import type { Damage } from "../api/types";

/** Top view, front at the top, x = 0 is the vehicle's LEFT (schemas/zones.json frame).
 *  Same drawing as the intake sheet (internal/intake/templates/intake.html). */
const X0 = 20, W = 80, Y0 = 14, H = 200;
const toSvg = (x: number, y: number) => ({ x: X0 + W * x, y: Y0 + H * y });

export function CarDiagram({
  damages,
  onTap,
  selected,
  onSelect,
}: {
  damages: Damage[];
  onTap?: (x: number, y: number) => void;
  selected?: number | null;
  onSelect?: (n: number) => void;
}) {
  const click = (e: MouseEvent<SVGSVGElement>) => {
    if (!onTap) return;
    const svg = e.currentTarget;
    const pt = svg.createSVGPoint();
    pt.x = e.clientX;
    pt.y = e.clientY;
    const m = svg.getScreenCTM();
    if (!m) return;
    const p = pt.matrixTransform(m.inverse());
    onTap(Math.min(1, Math.max(0, (p.x - X0) / W)), Math.min(1, Math.max(0, (p.y - Y0) / H)));
  };
  // nudge pins sharing a spot (same rule as the sheet)
  const placed: Array<{ d: Damage; x: number; y: number }> = [];
  for (const d of damages) {
    if (!d.diagram || d.status === "REJECTED") continue;
    let { x, y } = d.diagram;
    for (let k = 0; k < 8 && placed.some((p) => Math.hypot(p.x - x, (p.y - y) * 2) < 0.07); k++) {
      x = Math.min(1, Math.max(0, x + (x > 0.5 ? -0.08 : 0.08)));
      y = Math.max(0, y - 0.035);
    }
    placed.push({ d, x, y });
  }
  return (
    <svg className="car-diagram" viewBox="0 0 120 236" onClick={click} role="img"
      aria-label="Diagrama del vehículo visto desde arriba; toca para añadir un daño">
      <text x="60" y="8" textAnchor="middle" fontSize="7" fill="currentColor" opacity=".6">DELANTE</text>
      <text x="6" y="122" fontSize="6.5" fill="currentColor" opacity=".6" transform="rotate(-90 6 122)" textAnchor="middle">IZQ · conductor</text>
      <text x="116" y="122" fontSize="6.5" fill="currentColor" opacity=".6" transform="rotate(90 116 122)" textAnchor="middle">DER</text>
      <rect x="20" y="14" width="80" height="200" rx="22" className="body" />
      <path d="M30 74 Q60 62 90 74 L86 92 Q60 84 34 92 Z" className="win" />
      <path d="M34 168 Q60 176 86 168 L90 184 Q60 194 30 184 Z" className="win" />
      {[[14, 52], [99, 52], [14, 164], [99, 164]].map(([x, y]) => (
        <rect key={`${x}-${y}`} x={x} y={y} width="7" height="20" rx="2" className="wheel" />
      ))}
      {placed.map(({ d, x, y }) => {
        const p = toSvg(x, y);
        return (
          <g key={d.n} className={`pin ${d.status.toLowerCase()} ${selected === d.n ? "sel" : ""}`}
            onClick={(e) => { e.stopPropagation(); onSelect?.(d.n); }}>
            <title>{`Daño ${d.n} · ${d.status === "CONFIRMED" ? "Confirmado" : "Pendiente"}`}</title>
            <circle cx={p.x} cy={p.y} r="5.5" />
            <text x={p.x} y={p.y} dy="2.3" textAnchor="middle" fontSize="6.5" fontWeight="700">{d.n}</text>
          </g>
        );
      })}
    </svg>
  );
}
