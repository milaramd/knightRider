import { describe, expect, it } from "vitest";
import type { Damage } from "../api/types";
import { missingEvidence, reduce } from "./review";
import type { Intake } from "./types";

const dmg = (n: number, extra: Partial<Damage> = {}): Damage => ({
  n, part: "DOOR_FRONT", side: "LEFT", position: null, zone_label_es: "Puerta", type: "SCRATCH",
  description_es: "", confidence: 1, status: "PENDING", source: "MANUAL", t_start_s: 0, t_end_s: 0,
  group_id: null, ...extra,
} as Damage);

const intake = (damages: Damage[]): Intake => ({
  schema: "rodi.intake.v1", level: 5, element: "x", ok: true, elapsed_ms: 0, side_convention: "VEHICLE_DRIVER_SEAT",
  vehicle: { plate: null, make_model: null, color: null },
  video: { file: "", duration_s: null, fps: null, width: null, height: null },
  walk: { direction: "UNKNOWN" }, damages, no_damage_parts: [],
});

describe("missingEvidence", () => {
  it("flags live damages with no photo, frame or video", () => {
    const s = intake([
      dmg(1),
      dmg(2, { evidence: { frame_t_s: 0, media_url: "/m/1.jpg" } }),
      dmg(3, { evidence: { frame_t_s: 2, overview_path: "kf/2.jpg" } }),
      dmg(4, { status: "REJECTED" }),
    ]);
    expect(missingEvidence(s)).toEqual([1]);
  });

  it("is empty once a video of all the damage is attached, and back when removed", () => {
    const s = reduce(intake([dmg(1), dmg(2)]), { kind: "video", video: { media_url: "/m/all.mp4" } });
    expect(s.damage_video?.media_url).toBe("/m/all.mp4");
    expect(missingEvidence(s)).toEqual([]);
    const cleared = reduce(s, { kind: "video", video: null });
    expect(cleared.damage_video).toBeUndefined();
    expect(missingEvidence(cleared)).toEqual([1, 2]);
  });

  it("a manual damage added without a photo needs the video", () => {
    const s = reduce(intake([]), { kind: "add", zone: { part: "ROOF", side: "CENTER", position: "" }, type: "DENT", t: 0 });
    expect(missingEvidence(s)).toEqual([1]);
  });
});

describe("reduce media", () => {
  it("attaches a photo to an existing damage, clearing its missing evidence", () => {
    const s = intake([dmg(1, { t_start_s: 7 }), dmg(2)]);
    const next = reduce(s, { kind: "media", n: 1, media_url: "/m/late.jpg" });
    expect(next.damages[0].evidence).toEqual({ frame_t_s: 7, media_url: "/m/late.jpg" });
    expect(missingEvidence(next)).toEqual([2]);
    expect(s.damages[0].evidence).toBeUndefined();
  });

  it("keeps existing evidence fields and frame time", () => {
    const s = intake([dmg(1, { evidence: { frame_t_s: 3, overview_path: "kf/3.jpg", bbox: [0, 0, 0.1, 0.1] } })]);
    const next = reduce(s, { kind: "media", n: 1, media_url: "/m/x.jpg" });
    expect(next.damages[0].evidence).toEqual({ frame_t_s: 3, overview_path: "kf/3.jpg", bbox: [0, 0, 0.1, 0.1], media_url: "/m/x.jpg" });
  });

  it("ignores an unknown damage", () => {
    const s = intake([dmg(1)]);
    expect(reduce(s, { kind: "media", n: 9, media_url: "/m/x.jpg" })).toBe(s);
  });
});
