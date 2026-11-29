// L5 shapes: mirrors schemas/intake.v1.json + compare.v1.json and internal/schema (Go).
import type { Damage, DamageStatus, DamageType, Side } from "../api/types";

export type View =
  | "FRONT" | "FRONT_RIGHT" | "RIGHT" | "REAR_RIGHT" | "REAR" | "REAR_LEFT" | "LEFT" | "FRONT_LEFT";

export interface Sector { view: View; t_start_s: number; t_end_s: number }
export interface Keyframe { t_s: number; view: View; path?: string; sharpness?: number }

export interface Intake {
  schema: "rodi.intake.v1";
  level: 5;
  element: string;
  ok: boolean;
  error?: string;
  elapsed_ms: number;
  side_convention: "VEHICLE_DRIVER_SEAT";
  vehicle: { plate: string | null; make_model: string | null; color: string | null };
  video: { file: string; duration_s: number | null; fps: number | null; width: number | null; height: number | null };
  walk: { direction: "CW" | "CCW" | "UNKNOWN"; sectors?: Sector[]; method?: string; keyframes?: Keyframe[] };
  damages: Damage[];
  no_damage_parts: string[];
  summary_es?: string;
  notes?: string[];
  /** One take showing all the damage; stands in for a per-damage photo. */
  damage_video?: { media_url: string; name?: string };
}

export interface CompareItem {
  checkout_n: number | null;
  checkin_n: number | null;
  part: string;
  side: Side;
  type?: DamageType;
  match_score: number | null;
  checkin_frame: string | null;
  checkout_frame: string | null;
  status?: DamageStatus;
  /** Only on a "new" item: it resembles a proposal discarded at check-in
   *  (same part, side and type). A hint, the item stays new. */
  similar_rejected?: { checkin_n: number; part: string; type?: DamageType };
}

export interface Compare {
  schema: "rodi.compare.v1";
  ok: boolean;
  checkin: string;
  checkout: string;
  new: CompareItem[];
  existing: CompareItem[];
  not_seen: CompareItem[];
}

export interface VideoEntry { element: string; ok: boolean; error?: string; n_keyframes: number; direction: string }

export const VIEW_ES: Record<View, string> = {
  FRONT: "Frontal", FRONT_RIGHT: "Frontal dcha.", RIGHT: "Lateral dcho.", REAR_RIGHT: "Trasera dcha.",
  REAR: "Trasera", REAR_LEFT: "Trasera izq.", LEFT: "Lateral izq.", FRONT_LEFT: "Frontal izq.",
};

export const SIDE_ES: Record<Side, string> = { LEFT: "izquierda", RIGHT: "derecha", CENTER: "centro", BOTH: "ambos lados" };

/** The 6 damage types of the tap-to-add sheet (shown as a dropdown). */
export const TYPE_CHIPS: Array<{ type: DamageType; es: string }> = [
  { type: "SCRATCH", es: "Rayada" },
  { type: "SCUFF", es: "Rozadura" },
  { type: "DENT", es: "Golpe" },
  { type: "CHIP", es: "Picotazo" },
  { type: "CRACK", es: "Grieta" },
  { type: "OTHER", es: "Otro" },
];
