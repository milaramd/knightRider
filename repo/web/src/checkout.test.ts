import { describe, expect, it } from "vitest";
import type { VehicleInspection } from "./api/types";
import { checkoutPath, openCheckout } from "./checkout";

const row = (id: string, extra: Partial<VehicleInspection>): VehicleInspection => ({
  id, kind: "CHECKIN", checkin_id: null, status: "DONE", created_by: null, started_at: "", finished_at: null,
  public_token: "", has_analysis: false, has_intake: false, has_compare: false,
  damages: { total: 0, pending: 0, confirmed: 0, rejected: 0 }, ...extra,
});

describe("openCheckout", () => {
  it("finds the latest check-out of this check-in only", () => {
    const rows = [
      row("co3", { kind: "CHECKOUT", checkin_id: "other", status: "CAPTURING" }),
      row("co2", { kind: "CHECKOUT", checkin_id: "ci", status: "REVIEW", has_analysis: true }),
      row("co1", { kind: "CHECKOUT", checkin_id: "ci", status: "DONE" }),
      row("ci", {}),
    ];
    expect(openCheckout(rows, "ci")?.id).toBe("co2");
    expect(openCheckout(rows.slice(2), "ci")?.id).toBe("co1");
    expect(openCheckout(rows.slice(3), "ci")).toBeUndefined();
  });
});

describe("checkoutPath", () => {
  it("goes to the walk-around until it is analysed, then to the comparison", () => {
    expect(checkoutPath({ id: "x" })).toBe("/i/x/vuelta");
    expect(checkoutPath({ id: "x", has_analysis: true })).toBe("/i/x/comparar");
    expect(checkoutPath({ id: "x", has_walkaround: true })).toBe("/i/x/comparar");
  });
});
