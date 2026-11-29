import { describe, expect, it } from "vitest";
import type { Damage, InspectionAggregate } from "./api/types";
import { deliverFingerprint } from "./fingerprint";
import type { Intake } from "./l5/types";

const dmg = (extra: Partial<Damage> = {}): Damage => ({
  n: 1, id: "d1", part: "DOOR_FRONT", side: "LEFT", position: null, zone_label_es: "Puerta", type: "SCRATCH",
  description_es: "", confidence: 0.8, status: "PENDING", source: "AI", t_start_s: 0, t_end_s: 0, group_id: null, ...extra,
});
const agg = (extra: Partial<InspectionAggregate> = {}) => ({
  plate: "1234 ABC", media: [{ id: "m1", kind: "TREAD", wheel_pos: null, sha256: "", ext: "jpg" }],
  tyres: {}, tread: {}, damages: [dmg(), dmg({ n: 2, id: "d2", part: "HOOD" })], damage_video: null, ...extra,
});

describe("deliverFingerprint", () => {
  const base = deliverFingerprint(agg());

  it("is stable for the same data", () => {
    expect(deliverFingerprint(agg())).toBe(base);
  });

  it("changes with every review edit the intake sheet shows", () => {
    const edits: Array<Partial<Damage>> = [
      { status: "REJECTED" }, { status: "CONFIRMED" }, { part: "FENDER_FRONT" }, { side: "RIGHT" },
      { type: "DENT" }, { description_es: "rayón" }, { group_id: "G1" }, { position: "lower" },
      { evidence: { frame_t_s: 0, media_url: "/b/p.jpg" } },
    ];
    for (const e of edits) {
      expect(deliverFingerprint(agg({ damages: [dmg(e), dmg({ n: 2, id: "d2", part: "HOOD" })] })), JSON.stringify(e)).not.toBe(base);
    }
    // a damage added (no new photo) or removed
    expect(deliverFingerprint(agg({ damages: [dmg()] }))).not.toBe(base);
    expect(deliverFingerprint(agg({ damages: [...agg().damages, dmg({ n: 3, id: "d3", source: "MANUAL" })] }))).not.toBe(base);
  });

  it("changes with the damage video", () => {
    expect(deliverFingerprint(agg({ damage_video: { media_url: "/b/v.mp4" } }))).not.toBe(base);
  });

  it("changes when the device holds review changes the server lacks", () => {
    const pending = { damages: [dmg({ status: "REJECTED" })] } as unknown as Intake;
    expect(deliverFingerprint(agg(), pending)).not.toBe(base);
    expect(deliverFingerprint(agg(), pending)).toBe(deliverFingerprint(agg(), pending));
  });

  it("still covers plate, photos and tyres", () => {
    expect(deliverFingerprint(agg({ plate: "9999 ZZZ" }))).not.toBe(base);
    expect(deliverFingerprint(agg({ media: [] }))).not.toBe(base);
  });
});
