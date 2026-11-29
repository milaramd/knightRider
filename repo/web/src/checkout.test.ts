import { describe, expect, it } from "vitest";
import type { VehicleInspection } from "./api/types";
import { checkoutPath, openCheckout, walkaroundFailed } from "./checkout";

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

describe("walkaroundFailed", () => {
  const m = (id: string, kind = "WALKAROUND") => ({ id, kind, wheel_pos: null, sha256: "", ext: "mp4" });
  const j = (id: number, media_id: string, state: string) => ({ id, kind: "l5.damage", state, attempt: 1, media_id });
  it("is true only when the newest job of the latest walk-around failed", () => {
    expect(walkaroundFailed({ media: [], jobs: [] })).toBe(false);
    expect(walkaroundFailed({ media: [m("w1")], jobs: [j(1, "w1", "running")] })).toBe(false);
    expect(walkaroundFailed({ media: [m("w1")], jobs: [j(1, "w1", "done"), j(2, "w1", "failed")] })).toBe(true);
    // re-recorded: the old video's failure no longer counts
    expect(walkaroundFailed({ media: [m("w1"), m("w2")], jobs: [j(1, "w1", "failed"), j(2, "w2", "queued")] })).toBe(false);
    // a damage photo's job is not the walk-around
    expect(walkaroundFailed({ media: [m("w1"), m("p1", "DAMAGE")], jobs: [j(1, "w1", "done"), j(2, "p1", "failed")] })).toBe(false);
  });
});
