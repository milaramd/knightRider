// Mirrors /schemas/*.json (source of truth) and internal/schema (Go).
export type WheelPos = "FL" | "FR" | "RL" | "RR";
export type Side = "LEFT" | "RIGHT" | "CENTER" | "BOTH";
export type TreadStatus = "ILLEGAL" | "CHANGE" | "PLAN" | "OK" | "UNKNOWN";
export type DamageType = "SCRATCH" | "SCUFF" | "DENT" | "CHIP" | "CRACK" | "MISSING" | "FADED" | "OTHER";
export type DamageStatus = "PENDING" | "CONFIRMED" | "REJECTED";
export type MediaKind = "SIDEWALL" | "TREAD" | "WALKAROUND" | "PLATE";

export interface Envelope {
  schema: string;
  level: number;
  element: string;
  ok: boolean;
  error?: string;
  elapsed_ms: number;
}

export interface TyreResult extends Envelope {
  source: string;
  raw_text: string | null;
  normalized: string | null;
  width_mm: number | null;
  aspect_pct: number | null;
  construction: "R" | "D" | "B" | null;
  rim_in: number | null;
  load_index: number | null;
  load_kg: number | null;
  speed_symbol: string | null;
  speed_kmh: number | null;
  dot_week: number | null;
  dot_year: number | null;
  age_years: number | null;
  flags: string[];
  warnings: string[];
  confidence: number | null;
  fields_confidence?: Record<string, number>;
}

export interface TreadResult extends Envelope {
  wheel_pos?: WheelPos;
  images: string[];
  inner_mm: number | null;
  center_mm: number | null;
  outer_mm: number | null;
  mean_mm: number | null;
  min_mm: number | null;
  status: TreadStatus | null;
  method: string;
  confidence: number | null;
}

export interface Damage {
  n: number;
  id?: string;
  part: string;
  side: Side;
  position: string | null;
  zone_label_es: string;
  type: DamageType;
  description_es: string;
  confidence: number;
  status: DamageStatus;
  source: "AI" | "MANUAL";
  t_start_s: number;
  t_end_s: number;
  evidence?: { frame_t_s: number; overview_path?: string; crop_path?: string; bbox?: number[] };
  diagram?: { x: number; y: number };
  group_id: string | null;
}

export interface Inspection {
  id: string;
  plate: string;
  kind: "CHECKIN" | "CHECKOUT";
  checkin_id: string | null;
  status: "CAPTURING" | "PROCESSING" | "REVIEW" | "DONE";
  public_token: string;
  started_at: string;
}

export interface InspectionAggregate extends Inspection {
  media: Array<{ id: string; kind: string; wheel_pos: WheelPos | null; sha256: string; ext: string }>;
  tyres: Partial<Record<WheelPos, TyreResult>>;
  tread: Partial<Record<WheelPos, TreadResult>>;
  damages: Damage[];
}

export type SSEEventType =
  | "job.queued"
  | "job.progress"
  | "job.failed"
  | "media.stored"
  | "tyre.decoded"
  | "tread.measured"
  | "damage.proposed"
  | "damage.updated"
  | "intake.ready"
  | "report.ready"
  | "inspection.status";
