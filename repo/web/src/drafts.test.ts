import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

/** Minimal Storage; `broken` makes every call throw like Safari private mode / disabled storage. */
class FakeStorage implements Storage {
  map = new Map<string, string>();
  constructor(private broken = false) {}
  private check() {
    if (this.broken) throw new DOMException("denied", "SecurityError");
  }
  get length() { this.check(); return this.map.size; }
  clear() { this.check(); this.map.clear(); }
  getItem(k: string) { this.check(); return this.map.get(k) ?? null; }
  key(i: number) { this.check(); return [...this.map.keys()][i] ?? null; }
  removeItem(k: string) { this.check(); this.map.delete(k); }
  setItem(k: string, v: string) { this.check(); this.map.set(k, String(v)); }
}

let store: FakeStorage;
// Fresh module per test: the in-memory fallback must not leak between tests.
const load = () => import("./drafts");

beforeEach(() => {
  vi.resetModules();
  store = new FakeStorage();
  vi.stubGlobal("localStorage", store);
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("drafts", () => {
  it("patchDraft creates, getDraft reads back, updatedAt moves, startedAt stays", async () => {
    vi.useFakeTimers({ now: 1000 });
    const d = await load();
    expect(d.getDraft("a")).toBeNull();
    d.patchDraft("a", { plate: "1234 ABC" });
    vi.setSystemTime(5000);
    d.patchDraft("a", { path: "/i/a/ruedas", step: 1 });
    const got = d.getDraft("a")!;
    expect(got).toMatchObject({ id: "a", plate: "1234 ABC", path: "/i/a/ruedas", step: 1, startedAt: 1000, updatedAt: 5000 });
    expect(got.wheels).toEqual({});
    expect(got.fields).toEqual({});
    expect(JSON.parse(store.getItem("rodi:draft:a")!).plate).toBe("1234 ABC");
  });

  it("saveDraft keeps createdBy", async () => {
    const d = await load();
    d.saveDraft({ id: "a", createdBy: "Laia" });
    expect(d.getDraft("a")?.createdBy).toBe("Laia");
    d.patchDraft("a", { plate: "X" });
    expect(d.getDraft("a")?.createdBy).toBe("Laia");
  });

  it("patchWheel merges per wheel and markWheelDone is idempotent", async () => {
    const d = await load();
    d.patchWheel("a", "FL", { sidewallShot: 1 });
    d.patchWheel("a", "FL", { tyreCode: "205/55 R16 91V" });
    d.markWheelDone("a", "FL", "TREAD");
    d.markWheelDone("a", "FL", "TREAD");
    d.patchWheel("a", "RR", { tread: { method: "coin", shots: [], manual: { INNER: 5, CENTER: 5, OUTER: 5 } } });
    const w = d.getDraft("a")!.wheels;
    expect(w.FL).toEqual({ sidewallShot: 1, tyreCode: "205/55 R16 91V", done: ["TREAD"] });
    expect(w.RR?.tread?.method).toBe("coin");
  });

  it("setDraftField sets and deletes fields", async () => {
    const d = await load();
    d.setDraftField("a", "plateInput", "12");
    d.setDraftField("a", "other", 3);
    expect(d.getDraft("a")!.fields).toEqual({ plateInput: "12", other: 3 });
    d.setDraftField("a", "plateInput", undefined);
    expect(d.getDraft("a")!.fields).toEqual({ other: 3 });
  });

  it("listDrafts: unfinished real inspections, newest first", async () => {
    vi.useFakeTimers({ now: 1000 });
    const d = await load();
    d.patchDraft("old", {});
    vi.setSystemTime(2000);
    d.patchDraft("new", {});
    d.patchDraft("done", {});
    d.finishDraft("done");
    d.setDraftField(d.NEW_INSPECTION, "plateInput", "12");
    d.patchDraft("demo-x", {});
    store.setItem("rodi:draft:bad", "{not json");
    store.setItem("unrelated", "1");
    expect(d.listDrafts().map((x) => x.id)).toEqual(["new", "old"]);
    expect(d.listDrafts({ includeFinished: true }).map((x) => x.id).sort()).toEqual(["done", "new", "old"]);
  });

  it("finishDraft keeps the report but hides the draft", async () => {
    const d = await load();
    d.patchDraft("a", { plate: "X" });
    d.finishDraft("a", { report: { token: "t", url: "u", version: 1 } });
    expect(d.getDraft("a")?.report?.token).toBe("t");
    expect(d.getDraft("a")?.finishedAt).toBeTypeOf("number");
    expect(d.listDrafts()).toEqual([]);
  });

  it("removeDraft deletes the draft and its legacy keys", async () => {
    const d = await load();
    d.patchDraft("a", {});
    d.patchDraft("b", {});
    store.setItem("rodi:tread:a:FL", "{}");
    d.removeDraft("a");
    expect(d.getDraft("a")).toBeNull();
    expect(store.getItem("rodi:tread:a:FL")).toBeNull();
    expect(d.listDrafts().map((x) => x.id)).toEqual(["b"]);
  });

  it("migrates legacy keys once and deletes them", async () => {
    store.setItem("rodi:done:a", JSON.stringify(["FL:TREAD", "FR:SIDEWALL", "XX:TREAD"]));
    store.setItem("rodi:sw:a:FL", "2");
    store.setItem("rodi:tread:a:FL", JSON.stringify({ method: "stick", shots: [{ zone: "INNER", pass: 1, ok: true }], manual: { INNER: 4, CENTER: 4, OUTER: 4 } }));
    store.setItem("rodi:t0:a", "1234");
    store.setItem("rodi:t0:b", "999");
    store.setItem("rodi:report:c", JSON.stringify({ token: "tok", url: "u", version: 2 }));
    const d = await load();
    const a = d.getDraft("a")!;
    expect(a.startedAt).toBe(1234);
    expect(a.wheels.FL).toMatchObject({ done: ["TREAD"], sidewallShot: 2 });
    expect(a.wheels.FL?.tread?.method).toBe("stick");
    expect(a.wheels.FR?.done).toEqual(["SIDEWALL"]);
    expect(store.getItem("rodi:done:a")).toBeNull();
    expect(store.getItem("rodi:tread:a:FL")).toBeNull();
    // listDrafts picks up inspections that only have legacy keys; a finalized one counts as finished.
    expect(d.listDrafts().map((x) => x.id).sort()).toEqual(["a", "b"]);
    expect(store.getItem("rodi:t0:b")).toBeNull();
    expect(d.getDraft("c")?.report?.token).toBe("tok");
    expect(d.getDraft("c")?.finishedAt).toBeTypeOf("number");
  });

  it("pruneDrafts drops old finished, stale and corrupt drafts", async () => {
    vi.useFakeTimers({ now: 0 });
    const d = await load();
    const DAY = 86_400_000;
    d.patchDraft("stale", {});
    d.patchDraft("fin", {});
    d.finishDraft("fin");
    vi.setSystemTime(20 * DAY);
    d.patchDraft("fresh", {});
    vi.setSystemTime(25 * DAY);
    d.patchDraft("finRecent", {});
    d.finishDraft("finRecent");
    store.setItem("rodi:draft:bad", "nope");
    vi.setSystemTime(31 * DAY);
    expect(d.pruneDrafts().sort()).toEqual(["bad", "fin", "stale"]);
    expect(d.listDrafts({ includeFinished: true }).map((x) => x.id).sort()).toEqual(["finRecent", "fresh"]);
  });

  it("works when localStorage throws (in-memory fallback)", async () => {
    vi.stubGlobal("localStorage", new FakeStorage(true));
    const d = await load();
    expect(() => d.patchDraft("a", { plate: "X" })).not.toThrow();
    expect(d.getDraft("a")?.plate).toBe("X");
    expect(d.listDrafts().map((x) => x.id)).toEqual(["a"]);
    d.removeDraft("a");
    expect(d.getDraft("a")).toBeNull();
  });

  it("works when localStorage is missing", async () => {
    vi.stubGlobal("localStorage", undefined);
    const d = await load();
    d.setDraftField("a", "plateInput", "12");
    expect(d.getDraft("a")?.fields.plateInput).toBe("12");
  });

  it("notifies subscribers and stops after unsubscribe", async () => {
    const d = await load();
    const seen: string[] = [];
    const off = d.subscribeDrafts((id) => seen.push(id));
    d.patchDraft("a", {});
    d.removeDraft("a");
    off();
    d.patchDraft("b", {});
    expect(seen).toEqual(["a", "a"]);
  });
});
