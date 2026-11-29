// What the frozen documents of an inspection (customer report + intake sheet) are built from.
// Deliver compares it with the one stored when they were frozen: if the receptionist went back
// with the flow arrows and changed any of it, finalize runs again (a new version of both).
import type { Damage, InspectionAggregate } from "./api/types";
import type { Intake } from "./l5/types";

/** The review fields the intake sheet shows (and the check-out comparison reads). */
const damageKey = (d: Damage) => [
  d.id ?? d.client_id ?? "", d.status, d.part, d.side, d.position ?? "", d.type, d.description_es,
  d.group_id ?? "", d.evidence?.media_url ?? "",
];

/** `pending`: the device's review draft when it holds changes the server lacks (draftToSend), which
 *  finalize sends along; a change there also needs a new sheet. */
export function deliverFingerprint(
  a: Pick<InspectionAggregate, "plate" | "media" | "tyres" | "tread" | "damages" | "damage_video">,
  pending?: Intake | null,
): string {
  return JSON.stringify([
    a.plate,
    a.media.map((m) => m.id).sort(),
    Object.entries(a.tyres).sort().map(([p, t]) => [p, t?.normalized, t?.dot_week, t?.dot_year, t?.source]),
    Object.entries(a.tread).sort().map(([p, t]) => [p, t?.inner_mm, t?.center_mm, t?.outer_mm, t?.method]),
    (a.damages ?? []).map(damageKey),
    a.damage_video?.media_url ?? "",
    pending ? [pending.damages.map(damageKey), pending.damage_video?.media_url ?? ""] : null,
  ]);
}
