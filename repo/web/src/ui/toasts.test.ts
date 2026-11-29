import { afterEach, describe, expect, it, vi } from "vitest";
import { dismissToasts, toast } from "./glass";

describe("toasts follow the screen", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });
  it("closes the previous screen's toasts but keeps one raised for the navigation", () => {
    const closed: string[] = [];
    vi.stubGlobal("window", { LG: { toast: (m: string) => () => closed.push(m) } });
    const t0 = 1_000_000;
    const now = vi.spyOn(Date, "now").mockReturnValue(t0);
    toast("Medida manual guardada");
    now.mockReturnValue(t0 + 2000);
    toast("Recién lanzado");
    dismissToasts(300, t0 + 2100);
    expect(closed).toEqual(["Medida manual guardada"]);
    dismissToasts(0, t0 + 2200);
    expect(closed).toEqual(["Medida manual guardada", "Recién lanzado"]);
  });
});
