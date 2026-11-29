import { describe, expect, it } from "vitest";
import {
  currentPass, gaugeRequired, median, mm, nextZone, parseGauge, photoExt, sizeForTyre, slug, summaryGate, zonesDone, type L3Tyre,
} from "./logic";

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
    // Same cases as TestSlugAndNextID in internal/calib/calib_test.go.
    expect(slug(" Anna Pérez-Núñez ")).toBe("anna_perez-nunez");
    expect(slug("Zoë")).toBe("zoe");
    expect(slug("Jörg Ångström")).toBe("jorg_angstrom");
    expect(slug("Paral·lel")).toBe("parallel");
    expect(slug("Ça va")).toBe("ca_va");
    expect(slug("  ")).toBe("");
  });

  it("lets only the newest summary through", () => {
    const g = summaryGate();
    expect(g.accept(100)).toBe(true); // poll sent at 100
    expect(g.accept(250)).toBe(true); // upload answered at 250
    expect(g.accept(200)).toBe(false); // poll sent at 200 answers late: older than the upload
    expect(g.accept(300)).toBe(true); // next poll
  });

  it("keeps the real photo extension", () => {
    expect(photoExt({ mime: "image/jpeg", name: "x" })).toBe("jpg");
    expect(photoExt({ mime: "image/heic", name: "IMG_1.HEIC" })).toBe("heic");
    expect(photoExt({ mime: "", name: "IMG_1.HEIC" })).toBe("heic");
    expect(photoExt({ mime: "image/heif", name: "a" })).toBe("heic");
    expect(photoExt({ mime: "image/png", name: "a" })).toBe("png");
    expect(photoExt({ mime: "", name: "a.webp" })).toBe("webp");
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

  it("never carries one tyre's size over to another tyre", () => {
    // t01 was shot with a size, t02 without one: picking t02 after t01 must empty the field.
    const t01: L3Tyre = { ...tyre, id: "t01", tyre_size: "205/55 R16" };
    const t02: L3Tyre = { ...tyre, id: "t02" };
    expect(sizeForTyre(t01)).toBe("205/55 R16");
    expect(sizeForTyre(t02)).toBe("");
    expect(sizeForTyre(undefined)).toBe(""); // a new tyre, or an id still being typed
  });
});
