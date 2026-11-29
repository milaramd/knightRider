import { describe, expect, it } from "vitest";
import type { WearHistory, WheelWear } from "../api/types";
import { deltaMM, historyRows } from "./copy";

const wear = (delta: number): WheelWear => ({
  previous_mm: 5,
  min_mm: 5 + delta,
  delta_mm: delta,
  mm_per_month: null,
  months_to_3mm: null,
  months_to_1_6mm: null,
  text_es: "x",
});

describe("deltaMM", () => {
  it("uses a typographic minus, a sign for growth and none for zero", () => {
    expect(deltaMM(-1.2)).toBe("−1,2 mm");
    expect(deltaMM(0.3)).toBe("+0,3 mm");
    expect(deltaMM(0)).toBe("0,0 mm");
    expect(deltaMM(-0.04)).toBe("0,0 mm");
  });
});

describe("historyRows", () => {
  it("is empty without a previous visit", () => {
    expect(historyRows(undefined)).toEqual([]);
    expect(historyRows(null)).toEqual([]);
  });
  it("keeps FL, FR, RL, RR order and only measured wheels", () => {
    const h: WearHistory = { previous_date: "2026-03-12", days: 262, text_es: "", wheels: { RR: wear(-1.1), FL: wear(-0.8) } };
    expect(historyRows(h).map((r) => r.pos)).toEqual(["FL", "RR"]);
  });
});
