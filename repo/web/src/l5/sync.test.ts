import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Damage } from "../api/types";
import { reconcile, reduce } from "./review";
import { damagePatch, draftToSend, newClientId, serverIntake, syncOps, unsynced } from "./sync";
import type { Intake } from "./types";

const dmg = (n: number, extra: Partial<Damage> = {}): Damage => ({
  n, id: `d${n}`, part: "DOOR_FRONT", side: "LEFT", position: null, zone_label_es: "Puerta", type: "SCRATCH",
  description_es: "", confidence: 1, status: "PENDING", source: "AI", t_start_s: 0, t_end_s: 0,
  group_id: null, ...extra,
} as Damage);

const intake = (damages: Damage[], extra: Partial<Intake> = {}): Intake => ({
  schema: "rodi.intake.v1", level: 5, element: "x", ok: true, elapsed_ms: 0, side_convention: "VEHICLE_DRIVER_SEAT",
  vehicle: { plate: null, make_model: null, color: null },
  video: { file: "", duration_s: null, fps: null, width: null, height: null },
  walk: { direction: "UNKNOWN" }, damages, no_damage_parts: [], ...extra,
});

describe("damagePatch", () => {
  it("is null when nothing changed", () => {
    expect(damagePatch(dmg(1), dmg(1))).toBeNull();
  });
  it("carries only the changed fields; cleared group and position become empty strings", () => {
    const a = dmg(1, { group_id: "G1", position: "upper" });
    const b = dmg(1, { status: "CONFIRMED", group_id: null, position: null, evidence: { frame_t_s: 0, media_url: "/b/1.jpg" } });
    expect(damagePatch(a, b)).toEqual({ status: "CONFIRMED", group_id: "", position: "", evidence: { media_url: "/b/1.jpg" } });
  });
});

describe("syncOps", () => {
  it("turns each review action into the server calls it needs", () => {
    const s0 = intake([dmg(1), dmg(2)]);
    // status → one PATCH
    const s1 = reduce(s0, { kind: "status", n: 1, status: "REJECTED" });
    expect(syncOps(s0, s1)).toEqual([{ op: "patch", n: 1, damageId: "d1", patch: { status: "REJECTED" } }]);
    // merge → group on both damages
    const s2 = reduce(s1, { kind: "merge", src: 1, dst: 2 });
    expect(syncOps(s1, s2).map((o) => o.op === "patch" && o.patch)).toEqual([{ group_id: "G1" }, { group_id: "G1" }]);
    // edit → part, side, label, diagram
    const s3 = reduce(s2, { kind: "edit", n: 2, zone: { part: "BONNET", side: "CENTER", position: "" } });
    const [edit] = syncOps(s2, s3);
    expect(edit.op === "patch" && Object.keys(edit.patch).sort()).toEqual(["diagram", "part", "side", "zone_label_es"]);
    // add → POST, unless already on its way
    const s4 = reduce(s3, { kind: "add", zone: { part: "ROOF", side: "CENTER", position: "" }, type: "DENT", t: 3, media_url: "/b/x.jpg" });
    const ops = syncOps(s3, s4);
    expect(ops).toHaveLength(1);
    expect(ops[0].op === "add" && ops[0].damage).toMatchObject({ n: 3, part: "ROOF", source: "MANUAL", status: "CONFIRMED" });
    expect(syncOps(s3, s4, new Set([3]))).toEqual([]);
    // the server answered: later edits PATCH it
    const s5 = reduce(s4, { kind: "stored", n: 3, id: "d9" });
    expect(syncOps(s4, s5)).toEqual([]);
    const s6 = reduce(s5, { kind: "media", n: 3, media_url: "/b/y.jpg" });
    expect(syncOps(s5, s6)).toEqual([{ op: "patch", n: 3, damageId: "d9", patch: { evidence: { media_url: "/b/y.jpg" } } }]);
    // damage video on / off
    const s7 = reduce(s6, { kind: "video", video: { media_url: "/b/v.mp4" } });
    expect(syncOps(s6, s7)).toEqual([{ op: "video", video: { media_url: "/b/v.mp4" } }]);
    expect(syncOps(s7, reduce(s7, { kind: "video", video: null }))).toEqual([{ op: "video", video: null }]);
  });

  it("re-sends an offline draft against the server rows by id", () => {
    const server = intake([dmg(1), dmg(2)]);
    const draft = intake([dmg(1, { status: "CONFIRMED" }), dmg(2), dmg(3, { id: undefined, source: "MANUAL" }), dmg(4, { id: "gone" })]);
    expect(syncOps(server, draft).map((o) => o.op + ("n" in o ? o.n : ""))).toEqual(["patch1", "add3"]);
  });
});

describe("serverIntake", () => {
  it("takes walk/video from the analysis and damages + video from the rows", () => {
    const analysis = intake([dmg(9)], { element: "old", walk: { direction: "CW", keyframes: [{ t_s: 1, view: "FRONT", path: "k.jpg" }] } });
    const i = serverIntake("abc", { plate: "1234 ABC", damages: [dmg(1)], damage_video: { media_url: "/v.mp4" }, reports: { ANALYSIS: analysis } });
    expect(i.element).toBe("abc");
    expect(i.walk.direction).toBe("CW");
    expect(i.damages.map((d) => d.id)).toEqual(["d1"]);
    expect(i.vehicle.plate).toBe("1234 ABC");
    expect(i.damage_video).toEqual({ media_url: "/v.mp4" });
  });
  it("builds an empty intake when the walk-around was skipped", () => {
    const i = serverIntake("abc", { plate: "X", damages: [], damage_video: null });
    expect(i.walk.direction).toBe("UNKNOWN");
    expect(i.damage_video).toBeUndefined();
  });
});

describe("draftToSend", () => {
  beforeEach(() => {
    const m = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v),
      removeItem: (k: string) => void m.delete(k),
    });
  });
  afterEach(() => vi.unstubAllGlobals());
  it("sends the draft only when it has changes the server lacks", () => {
    const synced = intake([dmg(1)]);
    expect(draftToSend("i1", null)).toBeNull();
    expect(draftToSend("i1", synced)).toBeNull();
    expect(draftToSend("i1", intake([dmg(1), dmg(2, { id: undefined })]))).not.toBeNull();
    unsynced.mark("i1");
    expect(draftToSend("i1", synced)).toBe(synced);
    unsynced.clear("i1");
    expect(draftToSend("i1", synced)).toBeNull();
  });
});

describe("hand-added damage idempotency (client_id)", () => {
  const add = (s: Intake, client_id: string) =>
    reduce(s, { kind: "add", zone: { part: "DOOR_FRONT", side: "LEFT", position: "" }, type: "DENT", t: 0, media_url: "/b/x.jpg", client_id });

  it("keeps the caller's client_id on the damage and in its POST", () => {
    const s = add(intake([]), "k1");
    expect(s.damages[0].client_id).toBe("k1");
    const [op] = syncOps(intake([]), s);
    expect(op.op === "add" && op.damage.client_id).toBe("k1");
  });

  it("a stored answer finds the damage by client_id even after renumbering", () => {
    const s = add(intake([dmg(1)]), "k1"); // n 2
    const renumbered = { ...s, damages: [{ ...s.damages[1], n: 1 }] };
    const out = reduce(renumbered, { kind: "stored", n: 2, id: "srv", client_id: "k1" });
    expect(out.damages[0].id).toBe("srv");
  });

  it("left the review before the POST answered: reopening maps the draft damage to the stored row, no second POST", () => {
    const draft = add(intake([dmg(1)]), "k1"); // id-less on the device
    const rows = [dmg(1), dmg(2, { source: "MANUAL", status: "CONFIRMED", client_id: "k1", id: "srv" })];
    const merged = reconcile(draft, rows);
    expect(merged.damages.map((d) => d.id)).toEqual(["d1", "srv"]);
    // Pushing the merged draft against the server: nothing to add.
    expect(syncOps(intake(rows), merged).filter((o) => o.op === "add")).toEqual([]);
  });

  it("a draft damage whose POST never got through stays and is POSTed again with the same key", () => {
    const draft = add(intake([dmg(1)]), "k1");
    const merged = reconcile(draft, [dmg(1)]);
    const ops = syncOps(intake([dmg(1)]), merged);
    expect(ops.map((o) => o.op === "add" && o.damage.client_id)).toEqual(["k1"]);
  });

  it("newClientId gives distinct keys, also without crypto.randomUUID (http on the LAN)", () => {
    expect(newClientId()).not.toBe(newClientId());
    vi.stubGlobal("crypto", {});
    try {
      const c = newClientId();
      expect(c).not.toBe(newClientId());
      expect(c.length).toBeLessThanOrEqual(64);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
