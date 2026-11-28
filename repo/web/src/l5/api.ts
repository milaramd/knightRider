import type { Compare, Intake, VideoEntry } from "./types";

const BASE = "/api/v1/l5";

async function ok<T>(r: Response): Promise<T> {
  if (!r.ok) {
    const b = await r.json().catch(() => ({ error: r.statusText }));
    throw new Error(b.error ?? `HTTP ${r.status}`);
  }
  return r.json() as Promise<T>;
}

const post = (path: string, body: unknown) =>
  fetch(`${BASE}${path}`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });

/** Stateless L5 helpers served by rodi-api from out/l5 (internal/api/l5.go). */
export const l5api = {
  fileURL: (p: string) => `${BASE}/files/${p}`,
  videos: () => fetch(`${BASE}/videos`).then(ok<VideoEntry[]>),
  intake: (element: string) => fetch(`${BASE}/files/${encodeURIComponent(element)}.json`).then(ok<Intake>),
  finalize: (i: Intake) => post("/finalize", i).then(ok<Intake>),
  compare: (checkin: Intake, checkout: Intake) => post("/compare", { checkin, checkout }).then(ok<Compare>),
  async sheetURL(i: Intake): Promise<string> {
    const r = await post(`/sheet?base=${encodeURIComponent(`${location.origin}${BASE}/files/`)}`, i);
    if (!r.ok) throw new Error(`HTTP ${r.status}`);
    return URL.createObjectURL(new Blob([await r.text()], { type: "text/html" }));
  },
};

/** Review edits survive reloads (demo mode has no DB yet). */
export const draft = {
  key: (el: string) => `rodi.l5.review.${el}`,
  load(el: string): Intake | null {
    try {
      const s = localStorage.getItem(this.key(el));
      return s ? (JSON.parse(s) as Intake) : null;
    } catch {
      return null;
    }
  },
  save(i: Intake) {
    try { localStorage.setItem(this.key(i.element), JSON.stringify(i)); } catch { /* private mode */ }
  },
  clear(el: string) {
    localStorage.removeItem(this.key(el));
  },
};
