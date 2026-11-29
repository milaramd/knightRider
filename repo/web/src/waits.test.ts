import { describe, expect, it } from "vitest";
import { beginWait, isWaiting, waitedMs } from "./waits";
import { ensureDraft, getDraft, removeDraft } from "./drafts";

describe("server waits", () => {
  it("counts overlapping waits once and keeps finished ones in the draft", () => {
    const id = "wait-test";
    removeDraft(id);
    ensureDraft(id);
    let t = 1000;
    const now = () => t;
    const a = beginWait(id, now);
    t = 3000;
    const b = beginWait(id, now); // overlaps a
    expect(isWaiting(id)).toBe(true);
    expect(waitedMs(id, 4000)).toBe(3000);
    t = 5000;
    a();
    a(); // idempotent
    expect(isWaiting(id)).toBe(true);
    t = 6000;
    b();
    expect(isWaiting(id)).toBe(false);
    expect(getDraft(id)?.waitedMs).toBe(5000);
    expect(waitedMs(id, 99999)).toBe(5000);
    removeDraft(id);
  });
});
