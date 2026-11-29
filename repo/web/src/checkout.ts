// Check-out: started from a finished check-in (Informes list), never from the check-in flow.
// The receptionist only records the walk-around; the comparison is computed by the server.
import { api } from "./api/client";
import type { VehicleInspection } from "./api/types";

/** Where an open check-out resumes: the comparison once the walk-around is analysed. */
export function checkoutPath(c: { id: string; has_analysis?: boolean; has_walkaround?: boolean }): string {
  return c.has_analysis || c.has_walkaround ? `/i/${c.id}/comparar` : `/i/${c.id}/vuelta`;
}

/** The latest check-out of this check-in, if any (rows come newest first). A car leaves once, so
 *  "Salida" again reopens it (its walk-around or its comparison) instead of starting another. */
export function openCheckout(rows: VehicleInspection[], checkinId: string): VehicleInspection | undefined {
  return rows.find((r) => r.kind === "CHECKOUT" && r.checkin_id === checkinId);
}

/** Starts (or resumes) the check-out of a check-in and returns the page to open. */
export async function startCheckout(checkinId: string, plate: string): Promise<string> {
  const open = openCheckout(await api.listVehicleInspections(plate).catch(() => []), checkinId);
  if (open) return checkoutPath(open);
  const co = await api.createInspection(plate, "CHECKOUT", checkinId);
  return `/i/${co.id}/vuelta`;
}
