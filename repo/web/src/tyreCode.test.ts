import { describe, expect, it } from "vitest";
import { splitTyreCode } from "./tyreCode";

describe("splitTyreCode", () => {
  it("puts the DOT on its own line", () => {
    expect(splitTyreCode("225/70 R17 91Y DOT 4B2X 3423")).toEqual({ main: "225/70 R17 91Y", dot: "DOT 4B2X 3423" });
  });
  it("keeps a code without DOT whole", () => {
    expect(splitTyreCode("205/55 R16 91V")).toEqual({ main: "205/55 R16 91V", dot: null });
    expect(splitTyreCode(null)).toEqual({ main: "", dot: null });
  });
  it("shows a lone DOT as the main line", () => {
    expect(splitTyreCode("DOT 3423")).toEqual({ main: "DOT 3423", dot: null });
  });
});
