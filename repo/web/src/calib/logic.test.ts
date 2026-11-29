import { describe, expect, it } from "vitest";
import { currentPass, gaugeRequired, median, mm, nextZone, parseGauge, slug, zonesDone, type L3Tyre } from "./logic";

const tyre: L3Tyre = {
  id: "t03",
  gauge: { INNER: [4.1, 4.3] },
  last_at: "2026-11-29T10:00:00Z",
  sessions: [
    { method: "stick", operator: "anna_perez", pass: 1, zones: ["INNER", "CENTER", "OUTER"] },
    { method: "stick", operator: "anna_perez", pass: 2, zones: ["INNER"] },
    { method: "coin", operator: "marcel", pass: 1, zones: ["CENTER"] },
  ],
};

describe("calibration bench logic", () => {
  it("reads gauge values typed with a decimal comma or point", () => {
    expect(parseGauge("4,2")).toBe(4.2);
    expect(parseGauge(" 7.85 ")).toBe(7.9);
    expect(parseGauge("0")).toBe(0);
    expect(parseGauge("")).toBeNull();
    expect(parseGauge("4,2,1")).toBeNull();
    expect(parseGauge("42")).toBeNull(); // no tyre has 42 mm: a missing comma
    expect(mm(4.2)).toBe("4,2");
  });

  it("derives the operator folder like the server", () => {
    expect(slug(" Anna Pérez-Núñez ")).toBe("anna_perez-nunez");
    expect(slug("  ")).toBe("");
  });

  it("resumes the last pass of the tyre, method and operator", () => {
    expect(currentPass(tyre, "stick", "Anna Pérez")).toBe(2);
    expect(currentPass(tyre, "card", "Anna Pérez")).toBe(1);
    expect(currentPass(undefined, "stick", "x")).toBe(1);
    expect(zonesDone(tyre, "stick", "Anna Pérez", 2)).toEqual(["INNER"]);
    expect(nextZone(zonesDone(tyre, "stick", "Anna Pérez", 2))).toBe("CENTER");
    expect(nextZone(zonesDone(tyre, "stick", "Anna Pérez", 1))).toBeNull();
    expect(nextZone(zonesDone(tyre, "coin", "marcel", 1))).toBe("INNER");
  });

  it("asks for a gauge reading only on the first photo of each groove", () => {
    expect(gaugeRequired(tyre, "INNER")).toBe(false);
    expect(gaugeRequired(tyre, "CENTER")).toBe(true);
    expect(gaugeRequired(undefined, "OUTER")).toBe(true);
    expect(median([4.1, 4.3])).toBeCloseTo(4.2);
    expect(median([])).toBeNull();
  });
});
