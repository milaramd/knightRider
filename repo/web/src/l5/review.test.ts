import { describe, expect, it } from "vitest";
import type { Damage } from "../api/types";
import { missingEvidence, reconcile, reduce } from "./review";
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

describe("reconcile", () => {
  const walk = (dir: "CW" | "CCW", file: string) => ({
    walk: { direction: dir, keyframes: [{ t_s: 1, view: "FRONT", path: `${file}/kf1.jpg` }] },
    video: { file, duration_s: 10, fps: 30, width: 1920, height: 1080 },
  }) as Pick<Intake, "walk" | "video">;

  it("drops proposals a re-analysis deleted, keeps hand-added ones and adds the new rows", () => {
    const saved = {
      ...intake([
        dmg(1, { id: "old1", source: "AI", group_id: "G1" }),
        dmg(2, { id: "kept", source: "AI", status: "CONFIRMED", group_id: "G1", zone_label_es: "editada" }),
        dmg(3, { id: "old2", source: "AI" }),
        dmg(4, { part: "ROOF" }),
      ]),
      ...walk("CW", "first.mp4"),
    };
    const server = [
      dmg(1, { id: "kept", source: "AI", status: "CONFIRMED" }),
      dmg(2, { id: "new1", source: "AI", part: "HOOD" }),
      dmg(3, { id: "new2", source: "AI", part: "TRUNK" }),
    ];
    const next = reconcile(saved, server, walk("CCW", "second.mp4"));
    expect(next.damages.map((d) => [d.n, d.id ?? d.part])).toEqual([[1, "kept"], [2, "ROOF"], [3, "new1"], [4, "new2"]]);
    expect(next.damages[0].zone_label_es).toBe("editada");
    expect(next.damages[0].group_id).toBeNull();
    expect(next.walk.direction).toBe("CCW");
    expect(next.video.file).toBe("second.mp4");
  });

  it("keeps the draft as is when nothing changed on the server", () => {
    const saved = { ...intake([dmg(1, { id: "a", status: "REJECTED" }), dmg(2)]), ...walk("CW", "v.mp4") };
    const next = reconcile(saved, [dmg(1, { id: "a" })], walk("CW", "v.mp4"));
    expect(next.damages).toEqual(saved.damages);
    expect(next.walk).toEqual(saved.walk);
  });

  it("keeps the draft's walk when there is no analysis yet", () => {
    const saved = { ...intake([]), ...walk("CW", "v.mp4") };
    expect(reconcile(saved, []).walk.direction).toBe("CW");
  });
});
