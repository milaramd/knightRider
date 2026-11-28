import type { MouseEvent } from "react";
import type { Damage } from "../api/types";
import { VIEW_ES, type Keyframe, type Sector } from "../l5/types";
import { viewSide } from "../l5/zonemap";

/** Keyframes grouped by sector, in walk order. Tap a spot on a frame to add a
 *  damage there: part + side + evidence fill themselves (option C). */
export function SectorStrip({
  keyframes,
  sectors,
  damages,
  url,
  onTap,
}: {
  keyframes: Keyframe[];
  sectors: Sector[];
  damages: Damage[];
  url: (path: string) => string;
  onTap: (kf: Keyframe, x: number, y: number) => void;
}) {
  const click = (kf: Keyframe) => (e: MouseEvent<HTMLImageElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    onTap(kf, (e.clientX - r.left) / r.width, (e.clientY - r.top) / r.height);
  };
  return (
    <div className="strip" role="list">
      {sectors.map((s, si) => {
        const kfs = keyframes.filter((k) => k.path && k.t_s >= s.t_start_s && k.t_s <= s.t_end_s && k.view === s.view);
        if (kfs.length === 0) return null;
        const side = viewSide(s.view);
        return (
          <div className="sector" role="listitem" key={`${si}-${s.view}`}>
            <div className={`sector-label side-${side.toLowerCase()}`}>
              {VIEW_ES[s.view]} <small>{s.t_start_s.toFixed(0)}–{s.t_end_s.toFixed(0)} s</small>
            </div>
            <div className="frames">
              {kfs.map((kf) => (
                <figure key={kf.t_s} className="kf">
                  <img src={url(kf.path!)} alt={`${VIEW_ES[kf.view]} ${kf.t_s.toFixed(1)} s`} onClick={click(kf)} loading="lazy" />
                  {damages
                    .filter((d) => d.status !== "REJECTED" && d.evidence?.overview_path === kf.path && d.evidence?.bbox)
                    .map((d) => {
                      const b = d.evidence!.bbox!;
                      return (
                        <span key={d.n} className={`dot ${d.status.toLowerCase()}`}
                          style={{ left: `${(b[0] + b[2] / 2) * 100}%`, top: `${(b[1] + b[3] / 2) * 100}%` }}>{d.n}</span>
                      );
                    })}
                </figure>
              ))}
            </div>
          </div>
        );
      })}
    </div>
  );
}
