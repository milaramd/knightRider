import type { WheelReport } from "../api/types";
import { classify, mm, STATUS } from "./copy";

// Tread cross-section of one tyre as three bars (inner / centre / outer).
// Bars are laid out as the zones sit on the car seen from behind the wheel's
// axle line: for a LEFT wheel the outer shoulder is on screen-left, for a RIGHT
// wheel on screen-right — consistent with the car diagram above it.
const MAX_MM = 9; // new tyre ≈ 8 mm
const H = 120;
const TOP = 16;
const y = (v: number) => TOP + H - (Math.min(v, MAX_MM) / MAX_MM) * H;

export function ZoneBars({ wheel }: { wheel: WheelReport }) {
  const left = wheel.wheel_pos === "FL" || wheel.wheel_pos === "RL";
  const zones = [
    { key: "outer", label: "Exterior", v: wheel.outer_mm },
    { key: "center", label: "Centro", v: wheel.center_mm },
    { key: "inner", label: "Interior", v: wheel.inner_mm },
  ];
  if (!left) zones.reverse();
  const single = wheel.inner_mm == null && wheel.outer_mm == null && wheel.center_mm != null;

  return (
    <svg className="zones" viewBox="0 0 316 190" role="img" aria-label={zones.map((z) => `${z.label} ${mm(z.v)} (${STATUS[classify(z.v)].label})`).join(", ")}>
      {[
        { v: 4, t: "4" },
        { v: 3, t: "3" },
        { v: 1.6, t: "1,6" },
      ].map((l) => (
        <g key={l.t}>
          <line x1="8" x2="262" y1={y(l.v)} y2={y(l.v)} className={`thr thr-${l.t.replace(",", "")}`} />
          <text x="268" y={y(l.v) + 4} className="thr-label">
            {l.t}
          </text>
        </g>
      ))}
      <line x1="8" x2="262" y1={y(8)} y2={y(8)} className="thr-new" />
      <text x="268" y={y(8) + 4} className="thr-label">
        8 nuevo
      </text>
      <line x1="8" x2="262" y1={TOP + H} y2={TOP + H} className="base" />
      {zones.map((z, i) => {
        const x = 20 + i * 84;
        const st = classify(z.v);
        const skip = single && z.key !== "center";
        return (
          <g key={z.key}>
            {z.v == null || skip ? (
              <rect x={x} y={TOP + 40} width="60" height={H - 40} rx="6" className="bar-missing" />
            ) : (
              <rect x={x} y={y(z.v)} width="60" height={TOP + H - y(z.v)} rx="6" className={`bar tone-${STATUS[st].tone}`} />
            )}
            <text x={x + 30} y={z.v == null || skip ? TOP + 34 : y(z.v) - 5} textAnchor="middle" className="bar-value">
              {skip ? "" : mm(z.v)}
            </text>
            <text x={x + 30} y={TOP + H + 18} textAnchor="middle" className="bar-label">
              {single && z.key === "center" ? "Medida única" : z.label}
            </text>
            {/* Tone always carries its text label (never colour alone). */}
            {!skip && z.v != null && (
              <text x={x + 30} y={TOP + H + 34} textAnchor="middle" className={`bar-status tone-${STATUS[st].tone}`}>
                {STATUS[st].label}
              </text>
            )}
          </g>
        );
      })}
      <text x="296" y={TOP + H + 18} textAnchor="end" className="thr-label">
        mm
      </text>
    </svg>
  );
}
