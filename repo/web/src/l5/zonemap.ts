// Mirror of internal/intake/zonemap.go (ZoneFromTap / ZoneFromDiagram).
// Cases: testdata/l5/tapzone_cases.json (checked by the Go test). Keep in sync.
import zones from "../../../schemas/zones.json";
import type { Side } from "../api/types";
import type { View } from "./types";

export interface TapZone { part: string; side: Side; position: string }

const clamp = (x: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, x));

export function viewSide(v: View): Side {
  if (v === "FRONT_RIGHT" || v === "RIGHT" || v === "REAR_RIGHT") return "RIGHT";
  if (v === "REAR_LEFT" || v === "LEFT" || v === "FRONT_LEFT") return "LEFT";
  return "CENTER";
}

const sideFromFrontX = (x: number): Side => (x < 0.35 ? "RIGHT" : x > 0.65 ? "LEFT" : "CENTER");
const sideFromRearX = (x: number): Side => (x < 0.35 ? "LEFT" : x > 0.65 ? "RIGHT" : "CENTER");

function frontFace(side: Side, y: number): TapZone {
  if (y < 0.3) return { part: "WINDSHIELD", side: "CENTER", position: "" };
  if (y < 0.55) return { part: "BONNET", side, position: side === "CENTER" ? "zona central" : "lateral" };
  if (y < 0.7 && side !== "CENTER") return { part: "HEADLIGHT", side, position: "" };
  return { part: "BUMPER_FRONT", side, position: side === "CENTER" ? "centro" : "esquina" };
}

function rearFace(side: Side, y: number): TapZone {
  if (y < 0.35) return { part: "REAR_WINDOW", side: "CENTER", position: "" };
  if (y < 0.6 && side !== "CENTER") return { part: "TAILLIGHT", side, position: "" };
  if (y < 0.6) return { part: "TAILGATE", side: "CENTER", position: "" };
  return { part: "BUMPER_REAR", side, position: side === "CENTER" ? "centro" : "esquina" };
}

/** along = 0 at the front end of the flank, 1 at the rear end. */
function flank(side: Side, along: number, y: number): TapZone {
  along = clamp(along, 0, 1);
  const vert = y > 0.65 ? "zona baja" : y < 0.4 ? "zona alta" : "";
  if (y < 0.18) return { part: "ROOF_EDGE", side, position: "" };
  if (y > 0.7 && along < 0.22) return { part: "RIM_FRONT", side, position: "" };
  if (y > 0.7 && along > 0.78) return { part: "RIM_REAR", side, position: "" };
  if (y > 0.82) return { part: "SILL", side, position: "" };
  if (along < 0.22) return { part: "FENDER_FRONT", side, position: vert };
  if (y < 0.4) return { part: "SIDE_WINDOW", side, position: "" };
  if (along < 0.5) return { part: "DOOR_FRONT", side, position: vert };
  if (along < 0.78) return { part: "DOOR_REAR", side, position: vert };
  return { part: "QUARTER_REAR", side, position: vert };
}

/** Tap at (x, y) in [0,1]² on an upright keyframe of `view`. */
export function zoneFromTap(view: View, x: number, y: number): TapZone {
  x = clamp(x, 0, 1);
  y = clamp(y, 0, 1);
  switch (view) {
    case "FRONT": return frontFace(sideFromFrontX(x), y);
    case "REAR": return rearFace(sideFromRearX(x), y);
    case "LEFT": return flank("LEFT", x, y);
    case "RIGHT": return flank("RIGHT", 1 - x, y);
    case "FRONT_LEFT": return x < 0.45 ? frontFace("LEFT", y) : flank("LEFT", ((x - 0.45) / 0.55) * 0.6, y);
    case "FRONT_RIGHT": return x > 0.55 ? frontFace("RIGHT", y) : flank("RIGHT", ((0.55 - x) / 0.55) * 0.6, y);
    case "REAR_LEFT": return x > 0.55 ? rearFace("LEFT", y) : flank("LEFT", 1 - ((0.55 - x) / 0.55) * 0.6, y);
    case "REAR_RIGHT": return x < 0.45 ? rearFace("RIGHT", y) : flank("RIGHT", 1 - ((x - 0.45) / 0.55) * 0.6, y);
  }
}

/** Tap on the top-view diagram (front at the top, x = 0 is the vehicle's LEFT). */
export function zoneFromDiagram(x: number, y: number): TapZone {
  let best: TapZone = { part: "OTHER", side: "CENTER", position: "" };
  let bd = Infinity;
  for (const p of zones.parts) {
    if (p.part === "OTHER") continue;
    for (const [s, a] of Object.entries(p.anchors) as Array<[string, number[]]>) {
      const d = Math.hypot(a[0] - x, a[1] - y);
      if (d < bd) {
        bd = d;
        best = { part: p.part, side: s as Side, position: "" };
      }
    }
  }
  return best;
}

export function partLabel(part: string): string {
  return zones.parts.find((p) => p.part === part)?.label_es ?? part;
}

/** Same rule as schema.ZoneCatalog.Label in Go. */
export function zoneLabel(part: string, side: Side, position: string): string {
  const sideES = side === "LEFT" ? "izquierda" : side === "RIGHT" ? "derecha" : side === "BOTH" ? "ambos lados" : "";
  let l = partLabel(part);
  if (position && sideES) l += `, ${position} ${sideES}`;
  else if (position) l += `, ${position}`;
  else if (sideES) l += ` ${sideES}`;
  return l;
}

export function anchor(part: string, side: Side): { x: number; y: number } | undefined {
  const p = zones.parts.find((q) => q.part === part);
  if (!p) return undefined;
  const a = p.anchors as Record<string, number[] | undefined>;
  for (const s of [side, "CENTER", "BOTH", "LEFT"]) {
    const v = a[s];
    if (v) return { x: v[0], y: v[1] };
  }
  return undefined;
}
