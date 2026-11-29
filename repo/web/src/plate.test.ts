import { describe, expect, it } from "vitest";
import { PlateReadGate, plateChoices, type PlateCandidate } from "./plate";

const c = (plate: string, confidence: number): PlateCandidate => ({ plate, confidence, format: "current" });
const reading = (...candidates: PlateCandidate[]) => ({ candidates, raw_lines: [], elapsed_ms: 1 });

describe("plateChoices", () => {
  it("nothing read", () => {
    expect(plateChoices(reading())).toEqual({ best: null, others: [] });
  });

  it("one clear reading: no chips", () => {
    expect(plateChoices(reading(c("1234 BCD", 0.95)))).toEqual({ best: "1234 BCD", others: [] });
  });

  it("clear best hides far weaker alternatives", () => {
    expect(plateChoices(reading(c("1234 BCD", 0.95), c("1284 BCD", 0.5)))).toEqual({ best: "1234 BCD", others: [] });
  });

  it("close alternatives become chips", () => {
    expect(plateChoices(reading(c("1234 BCD", 0.9), c("1284 BCD", 0.85)))).toEqual({
      best: "1234 BCD",
      others: ["1284 BCD"],
    });
  });

  it("an unsure best always shows the alternatives, at most 3", () => {
    const r = reading(c("1234 BCD", 0.6), c("A", 0.31), c("B", 0.3), c("C", 0.3), c("D", 0.3));
    expect(plateChoices(r)).toEqual({ best: "1234 BCD", others: ["A", "B", "C"] });
  });
});

describe("PlateReadGate", () => {
  it("an untouched read fills the field", () => {
    const g = new PlateReadGate();
    expect(g.outcome(g.begin())).toBe("fill");
  });

  it("typing or picking a chip while it reads keeps the field; the read only offers chips", () => {
    const g = new PlateReadGate();
    const t = g.begin();
    g.userEdited();
    expect(g.outcome(t)).toBe("chips");
  });

  it("an edit made before a read does not carry over to it", () => {
    const g = new PlateReadGate();
    g.userEdited();
    expect(g.outcome(g.begin())).toBe("fill");
  });

  it("a newer read makes the older one stale", () => {
    const g = new PlateReadGate();
    const first = g.begin();
    const second = g.begin();
    expect(g.outcome(first)).toBe("stale");
    expect(g.outcome(second)).toBe("fill");
  });

  it("submitting or leaving the screen drops the read in flight", () => {
    const g = new PlateReadGate();
    const t = g.begin();
    g.cancel();
    expect(g.isCurrent(t)).toBe(false);
    expect(g.outcome(t)).toBe("stale");
  });
});
