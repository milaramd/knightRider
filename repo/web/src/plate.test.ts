import { describe, expect, it } from "vitest";
import { plateChoices, type PlateCandidate } from "./plate";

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
