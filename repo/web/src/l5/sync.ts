// Server sync of the L5 review (DB-backed inspections). Every edit of the
// review is sent to the server: hand-added damages are POSTed, edits of
// stored ones PATCHed with only the fields that changed, and the single-take
// damage video PATCHed on the inspection. The localStorage draft (l5/api.ts)
// stays as the offline fallback: when a call fails the inspection is marked
// "unsynced" and its draft is what reopening the review and finalize use.
import type { Damage, DamagePatch } from "../api/types";
import type { Intake } from "./types";

/** Idempotency key of a hand-added damage (made once, when it is added; sent with the POST).
 *  crypto.randomUUID needs a secure context, which a phone on the LAN over http is not. */
export function newClientId(): string {
  try {
    if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  } catch { /* insecure context */ }
  const r = () => Math.random().toString(36).slice(2, 10);
  return `${Date.now().toString(36)}-${r()}-${r()}`;
}

/** The fields of `after` that differ from `before`, as a PATCH body (null: nothing changed). */
export function damagePatch(before: Damage, after: Damage): DamagePatch | null {
  const p: DamagePatch = {};
  if (after.status !== before.status) p.status = after.status;
  if (after.part !== before.part) p.part = after.part;
  if (after.side !== before.side) p.side = after.side;
  if ((after.position ?? "") !== (before.position ?? "")) p.position = after.position ?? "";
  if (after.zone_label_es !== before.zone_label_es) p.zone_label_es = after.zone_label_es;
  if (after.type !== before.type) p.type = after.type;
  if (after.description_es !== before.description_es) p.description_es = after.description_es;
  if ((after.group_id ?? "") !== (before.group_id ?? "")) p.group_id = after.group_id ?? "";
  const url = after.evidence?.media_url;
  if (url && url !== before.evidence?.media_url) p.evidence = { media_url: url };
  if (after.diagram && (after.diagram.x !== before.diagram?.x || after.diagram.y !== before.diagram?.y)) {
    p.diagram = after.diagram;
  }
  return Object.keys(p).length ? p : null;
}

export type SyncOp =
  | { op: "add"; n: number; damage: Damage }
  | { op: "patch"; n: number; damageId: string; patch: DamagePatch }
  | { op: "video"; video: Intake["damage_video"] | null };

/** What to send so the server matches `next`, given what it (or the last state) had in `prev`.
 *  Damages are matched by server id; one without an id is new (POST) unless it is the same,
 *  unchanged, unsent damage of `prev` (matched by n) whose POST is already on its way. */
export function syncOps(prev: Intake, next: Intake, posting: ReadonlySet<number> = new Set()): SyncOp[] {
  const ops: SyncOp[] = [];
  const byId = new Map(prev.damages.filter((d) => d.id).map((d) => [d.id as string, d]));
  for (const d of next.damages) {
    if (d.id) {
      const before = byId.get(d.id);
      const patch = before ? damagePatch(before, d) : null;
      if (patch) ops.push({ op: "patch", n: d.n, damageId: d.id, patch });
    } else if (!posting.has(d.n)) {
      ops.push({ op: "add", n: d.n, damage: d });
    }
  }
  if ((prev.damage_video?.media_url ?? "") !== (next.damage_video?.media_url ?? "")) {
    ops.push({ op: "video", video: next.damage_video ?? null });
  }
  return ops;
}

/** The review as the server holds it: the raw analysis (keyframes, sectors) with the stored
 *  damage rows and damage video, or an empty intake when the walk-around was skipped. */
export function serverIntake(
  id: string,
  agg: { plate: string; damages: Damage[]; damage_video?: Intake["damage_video"] | null; reports?: Record<string, unknown> },
): Intake {
  const analysed = agg.reports?.ANALYSIS as Intake | undefined;
  const base: Intake = analysed
    ? { ...analysed, element: id }
    : {
        schema: "rodi.intake.v1", level: 5, element: id, ok: true, elapsed_ms: 0,
        side_convention: "VEHICLE_DRIVER_SEAT",
        vehicle: { plate: agg.plate, make_model: null, color: null },
        video: { file: "", duration_s: null, fps: null, width: null, height: null },
        walk: { direction: "UNKNOWN" }, damages: [], no_damage_parts: [],
      };
  const out: Intake = { ...base, vehicle: { ...base.vehicle, plate: agg.plate }, damages: agg.damages };
  delete out.damage_video;
  return agg.damage_video?.media_url ? { ...out, damage_video: agg.damage_video } : out;
}

/** Inspections whose review has changes the server has not got (a call failed). */
export const unsynced = {
  key: (id: string) => `rodi.l5.unsynced.${id}`,
  has(id: string): boolean {
    try { return localStorage.getItem(this.key(id)) === "1"; } catch { return false; }
  },
  mark(id: string) {
    try { localStorage.setItem(this.key(id), "1"); } catch { /* private mode */ }
  },
  clear(id: string) {
    try { localStorage.removeItem(this.key(id)); } catch { /* private mode */ }
  },
};

/** The device draft finalize must send: only when it holds changes the server lacks
 *  (a failed call, or a damage added before it could be stored). Otherwise the server
 *  builds the intake sheet from its own rows. */
export function draftToSend(id: string, draft: Intake | null): Intake | null {
  if (!draft) return null;
  return unsynced.has(id) || draft.damages.some((d) => !d.id) ? draft : null;
}
