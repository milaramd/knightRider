/* Receptionist name. There are no accounts: the name lives on the device and is sent as
 * `created_by` on POST /api/v1/inspections, so Home can group unfinished inspections by person. */

const KEY = "rodi:receptionist";

export function getReceptionist(): string {
  try { return (localStorage.getItem(KEY) ?? "").trim(); } catch { return ""; }
}

export function setReceptionist(name: string): void {
  try {
    const n = name.trim();
    if (n) localStorage.setItem(KEY, n);
    else localStorage.removeItem(KEY);
  } catch { /* private mode: the name just isn't remembered */ }
}

/** Same person? (trimmed, case-insensitive) */
export function samePerson(a: string | null | undefined, b: string | null | undefined): boolean {
  return !!a && !!b && a.trim().toLocaleLowerCase("es") === b.trim().toLocaleLowerCase("es");
}
