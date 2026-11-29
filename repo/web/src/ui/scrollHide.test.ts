import { describe, expect, it } from "vitest";
import { nextScrollHide, type ScrollHideState } from "./scrollHide";

const run = (ys: number[], max = 2000): ScrollHideState =>
  ys.reduce((s, y) => nextScrollHide(s, y, max), { y: 0, hidden: false } as ScrollHideState);

describe("nextScrollHide", () => {
  it("hides when scrolling down past the top zone", () => {
    expect(run([100]).hidden).toBe(true);
  });
  it("shows again when scrolling up", () => {
    expect(run([300, 250]).hidden).toBe(false);
  });
  it("ignores jitter below the threshold", () => {
    expect(run([300, 296]).hidden).toBe(true);
    expect(run([300, 250, 254]).hidden).toBe(false);
  });
  it("adds up slow scrolls in small steps", () => {
    expect(run([300, 250, 253, 256, 259]).hidden).toBe(true);
  });
  it("always shows near the top", () => {
    expect(run([300, 10]).hidden).toBe(false);
  });
  it("clamps overscroll so the bottom bounce doesn't reveal the bar", () => {
    expect(run([1500, 2000, 2060, 2000], 2000).hidden).toBe(true);
  });
  it("clamps negative overscroll at the top", () => {
    expect(run([-40], 2000)).toEqual({ y: 0, hidden: false });
  });
});
