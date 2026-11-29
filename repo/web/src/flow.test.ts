import { describe, expect, it } from "vitest";
import { CHECKOUT_STAGES, COMPARE_STEP, flowKind, flowTargets, isCheckoutPath, rememberKind, stageOf, stagePath, stagesFor, STAGES } from "./flow";
import { getDraft, removeDraft } from "./drafts";

describe("stages per kind", () => {
  it("check-in keeps its five stages; check-out has walk-around, review, comparison", () => {
    expect(stagesFor("CHECKIN")).toEqual(STAGES);
    expect(stagesFor("CHECKOUT")).toEqual(["Vuelta", "Revisión", "Comparación"]);
    expect(CHECKOUT_STAGES).toHaveLength(3);
  });

  it("maps route steps to stages", () => {
    expect([0, 1, 2, 3, 4, 5, 6].map((s) => stageOf(s, "CHECKIN"))).toEqual([0, 1, 1, 1, 2, 3, 4]);
    expect(stageOf(COMPARE_STEP, "CHECKIN")).toBeNull();
    expect([4, 5, COMPARE_STEP].map((s) => stageOf(s, "CHECKOUT"))).toEqual([0, 1, 2]);
    // Plate, wheels and Deliver are not part of a check-out.
    for (const s of [0, 1, 2, 3, 6]) expect(stageOf(s, "CHECKOUT")).toBeNull();
  });

  it("unknown kind draws a check-in, except on the comparison", () => {
    expect(flowKind(4, null)).toBe("CHECKIN");
    expect(flowKind(COMPARE_STEP, undefined)).toBe("CHECKOUT");
    expect(flowKind(4, "CHECKOUT")).toBe("CHECKOUT");
  });
});

describe("flowTargets", () => {
  it("check-in flow is unchanged", () => {
    expect(flowTargets(0, "x")).toEqual({ prev: null, next: "/i/x/ruedas" });
    expect(flowTargets(1, "x")).toEqual({ prev: "/recepcion/nueva?i=x", next: "/i/x/vuelta" });
    expect(flowTargets(2, "x")).toEqual({ prev: "/i/x/ruedas", next: "/i/x/vuelta" });
    expect(flowTargets(3, "x", "CHECKIN")).toEqual({ prev: "/i/x/ruedas", next: "/i/x/vuelta" });
    expect(flowTargets(4, "x", "CHECKIN")).toEqual({ prev: "/i/x/ruedas", next: "/i/x/revision" });
    expect(flowTargets(5, "x", "CHECKIN")).toEqual({ prev: "/i/x/vuelta", next: "/i/x/entregar" });
    expect(flowTargets(6, "x", "CHECKIN")).toEqual({ prev: "/i/x/revision", next: null });
    expect(flowTargets(4, undefined)).toEqual({ prev: null, next: null });
  });

  it("check-out moves only between walk-around, review and comparison", () => {
    expect(flowTargets(4, "x", "CHECKOUT")).toEqual({ prev: null, next: "/i/x/revision" });
    expect(flowTargets(5, "x", "CHECKOUT")).toEqual({ prev: "/i/x/vuelta", next: "/i/x/comparar" });
    expect(flowTargets(COMPARE_STEP, "x", "CHECKOUT")).toEqual({ prev: "/i/x/revision", next: null });
    expect(flowTargets(COMPARE_STEP, "x")).toEqual({ prev: "/i/x/revision", next: null });
  });

  it("never leads a check-out to the wheel map or Deliver", () => {
    for (const step of [0, 1, 2, 3, 4, 5, 6, COMPARE_STEP]) {
      const { prev, next } = flowTargets(step, "x", "CHECKOUT");
      for (const to of [prev, next]) {
        if (to) expect(isCheckoutPath(to, "x")).toBe(true);
      }
    }
    // A check-in page opened for a check-out: the only way on is its walk-around.
    expect(flowTargets(1, "x", "CHECKOUT")).toEqual({ prev: null, next: "/i/x/vuelta" });
    expect(flowTargets(6, "x", "CHECKOUT")).toEqual({ prev: null, next: "/i/x/vuelta" });
  });

  it("stage paths per kind", () => {
    expect([0, 1, 2].map((s) => stagePath(s, "x", "CHECKOUT"))).toEqual(["/i/x/vuelta", "/i/x/revision", "/i/x/comparar"]);
    expect(stagePath(4, "x")).toBe("/i/x/entregar");
  });
});

describe("isCheckoutPath", () => {
  it("accepts only the check-out's own pages", () => {
    expect(isCheckoutPath("/i/x/vuelta", "x")).toBe(true);
    expect(isCheckoutPath("/i/x/revision?t=1", "x")).toBe(true);
    expect(isCheckoutPath("/i/x/comparar", "x")).toBe(true);
    expect(isCheckoutPath("/i/x/ruedas", "x")).toBe(false);
    expect(isCheckoutPath("/i/x/entregar", "x")).toBe(false);
    expect(isCheckoutPath("/i/y/vuelta", "x")).toBe(false);
  });
});

describe("rememberKind", () => {
  it("stores the kind in the draft, skipping pseudo and demo ids", () => {
    rememberKind("k1", "CHECKOUT");
    expect(getDraft("k1")?.kind).toBe("CHECKOUT");
    rememberKind("demo-a", "CHECKOUT");
    rememberKind("_new", "CHECKIN");
    expect(getDraft("demo-a")).toBeNull();
    expect(getDraft("_new")).toBeNull();
    removeDraft("k1");
  });
});
