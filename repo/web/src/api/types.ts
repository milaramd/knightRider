// Mirrors /schemas/*.json (source of truth) and internal/schema (Go).
export type WheelPos = "FL" | "FR" | "RL" | "RR";
export type Side = "LEFT" | "RIGHT" | "CENTER" | "BOTH";
export type TreadStatus = "ILLEGAL" | "CHANGE" | "PLAN" | "OK" | "UNKNOWN";
export type DamageType = "SCRATCH" | "SCUFF" | "DENT" | "CHIP" | "CRACK" | "MISSING" | "FADED" | "OTHER";
export type DamageStatus = "PENDING" | "CONFIRMED" | "REJECTED";
export type MediaKind = "SIDEWALL" | "TREAD" | "WALKAROUND" | "PLATE" | "DAMAGE";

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
  evidence?: { frame_t_s: number; overview_path?: string; crop_path?: string; bbox?: number[]; media_url?: string };
  diagram?: { x: number; y: number };
  group_id: string | null;
  /** Idempotency key of a damage added by hand on this device (sent with the POST; a retry
   *  returns the stored row instead of a second damage). */
  client_id?: string;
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

/** PATCH /inspections/{id}/damages/{did}: only the fields that changed. "" clears group_id/position. */
export interface DamagePatch {
  status?: DamageStatus;
  part?: string;
  side?: Side;
  position?: string;
  zone_label_es?: string;
  type?: DamageType;
  description_es?: string;
  group_id?: string;
  evidence?: { media_url: string };
  diagram?: { x: number; y: number };
}

export interface InspectionAggregate extends Inspection {
  media: Array<{ id: string; kind: string; wheel_pos: WheelPos | null; sha256: string; ext: string }>;
  tyres: Partial<Record<WheelPos, TyreResult>>;
  tread: Partial<Record<WheelPos, TreadResult>>;
  damages: Damage[];
  /** The review's single-take video of all the damage (PATCH /inspections/{id} damage_video). */
  damage_video?: { media_url: string; name?: string } | null;
  /** Latest stored version per kind: CUSTOMER (rodi.report.v1), ANALYSIS (raw walk-around
   *  rodi.intake.v1), INTAKE (reviewed sheet frozen at finalize), ... */
  reports?: Record<string, unknown>;
  tyre_source?: Partial<Record<WheelPos, string>>;
  tread_source?: Partial<Record<WheelPos, string>>;
  jobs?: Array<{ id: number; kind: string; state: string; attempt: number; last_error?: string; media_id?: string | null }>;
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

// ---------- L4 (rodi.report.v1 + public payload) ----------
export type Priority = "URGENT" | "ACTION" | "ADVICE" | "INFO";
export type ValueSource = "AUTO" | "CORRECTED" | "MANUAL" | "GAUGE" | "MISSING";
export type WearPattern = "EVEN" | "INNER" | "OUTER" | "CENTER" | "SHOULDERS" | "UNKNOWN";

export interface TyreSummary {
  size: string | null;
  load_index: number | null;
  speed_symbol: string | null;
  dot_week: number | null;
  dot_year: number | null;
  age_years: number | null;
  source: ValueSource;
}

export interface WheelReport {
  wheel_pos: WheelPos;
  inner_mm: number | null;
  center_mm: number | null;
  outer_mm: number | null;
  min_mm: number | null;
  status: TreadStatus;
  tread_source: ValueSource;
  tread_confidence: number | null;
  wear_pattern: WearPattern;
  tyre: TyreSummary | null;
}

export interface AxleReport {
  status: TreadStatus;
  action: "NONE" | "PLAN" | "REPLACE" | "REPLACE_NOW";
  diff_mm: number | null;
}

export interface Recommendation {
  code: string;
  priority: Priority;
  scope: "VEHICLE" | "AXLE_FRONT" | "AXLE_REAR" | WheelPos;
  text_es: string;
  text_ca?: string;
  estimate?: boolean;
}

export interface Report extends Envelope {
  generated_at: string;
  ref_date: string;
  lang: "es" | "ca";
  vehicle: { plate: string | null; make_model: string | null; color: string | null };
  wheels: Record<WheelPos, WheelReport>;
  axles: { front: AxleReport; rear: AxleReport };
  overall_status: TreadStatus;
  recommendations: Recommendation[];
  summary_es?: string;
  /** Tread change since the same car's previous finalized visit; absent when there is none. */
  history?: WearHistory | null;
}

/** Go: schema.WearHistory (report.v1 "history"). */
export interface WearHistory {
  previous_date: string; // YYYY-MM-DD
  days: number;
  text_es: string;
  text_ca?: string;
  /** Only wheels measured on both visits. */
  wheels: Partial<Record<WheelPos, WheelWear>>;
}

/** Go: schema.WheelWear. Month ranges are estimates [lo, hi] from the measured wear rate. */
export interface WheelWear {
  previous_mm: number;
  min_mm: number;
  delta_mm: number; // negative = worn
  mm_per_month: number | null;
  months_to_3mm: [number, number] | null;
  months_to_1_6mm: [number, number] | null;
  tyre_changed?: boolean;
  text_es: string;
  text_ca?: string;
}

/** GET /api/v1/public/{token} (Go: api.PublicReport). */
export interface PublicReport {
  schema: "rodi.public-report.v1";
  report: Report;
  draft: boolean;
  demo: boolean;
  inspected_at: string | null;
  html_url: string;
  pdf_url: string | null;
}

/** POST /api/v1/inspections/{id}/finalize */
export interface FinalizeResult {
  report: Report;
  version: number;
  public_token: string;
  public_url: string;
  /** L5 intake sheet frozen next to the report (rodi.intake.v1, see web/src/l5/types.ts); null when none. */
  intake?: import("../l5/types").Intake | null;
  /** New INTAKE version, 0 when the stored one was returned unchanged. */
  intake_version?: number;
  /** Staff-only sheet: /api/v1/inspections/{id}/intake.html (also /intake, /intake.pdf). */
  intake_url?: string | null;
}

/** One row of GET /api/v1/inspections?unfinished=1 (Home "Recepciones sin terminar"). */
export interface UnfinishedInspection {
  id: string;
  /** CHECKOUT rows resume at the walk-around / comparison, not the wheel map. */
  kind?: Inspection["kind"];
  plate: string;
  status: Exclude<Inspection["status"], "DONE">;
  /** Receptionist name sent at creation; null when the device had none. */
  created_by: string | null;
  started_at: string;
  /** Uploaded originals (photos + videos), a light progress hint. */
  media_count: number;
  has_walkaround: boolean;
}

/** One row of GET /api/v1/reports: latest finalized CUSTOMER report per inspection. */
export interface ReportListItem {
  inspection_id: string;
  kind?: Inspection["kind"];
  plate: string;
  version: number;
  created_at: string;
  public_token: string;
  public_url: string;
  /** From the stored report; "" when the stored JSON has none. */
  overall_status: TreadStatus | "";
  summary_es: string;
  created_by: string | null;
}

/** One row of GET /api/v1/vehicles/{plate}/inspections (newest first). */
export interface VehicleInspection {
  id: string;
  kind: Inspection["kind"];
  checkin_id: string | null;
  status: Inspection["status"];
  created_by: string | null;
  started_at: string;
  finished_at: string | null;
  public_token: string;
  has_analysis: boolean;
  has_intake: boolean;
  has_compare: boolean;
  damages: { total: number; pending: number; confirmed: number; rejected: number };
}
