import { describe, expect, it } from "vitest";
import { TABS } from "./tabs";

const tab = (label: string) => TABS.find((t) => t.label === label)!;

describe("tab bar taps", () => {
  it("Vueltas goes back to the list from its sub-pages", () => {
    const t = tab("Vueltas");
    expect(t.match("/l5/abc")).toBe(true);
    expect(t.stays("/l5/abc", undefined)).toBe(false);
    expect(t.stays("/l5/comparar", undefined)).toBe(false);
    expect(t.stays("/l5", undefined)).toBe(true);
  });

  it("Nueva stays inside an inspection in progress", () => {
    const t = tab("Nueva");
    expect(t.stays("/recepcion/nueva", 0)).toBe(true);
    expect(t.stays("/i/x/ruedas", 1)).toBe(true);
    expect(t.stays("/i/x/revision", 5)).toBe(true);
  });

  it("Nueva starts a new reception from a finished or compare page", () => {
    const t = tab("Nueva");
    expect(t.match("/i/x/entregar")).toBe(true);
    expect(t.stays("/i/x/entregar", 6)).toBe(false);
    expect(t.match("/i/x/comparar")).toBe(true);
    expect(t.stays("/i/x/comparar", undefined)).toBe(false);
  });

  it("Inicio stays only on home", () => {
    expect(tab("Inicio").stays("/", undefined)).toBe(true);
    expect(tab("Inicio").stays("/informes", undefined)).toBe(false);
  });
});
