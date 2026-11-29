/* Staff calibration bench API (internal/api/calib.go). Kept apart from the inspection client. */
import type { CapturedFile } from "../capture/CaptureProvider";
import type { Method, Zone } from "../capture/treadGuide";
import type { CalibSummary } from "./logic";

const BASE = "/api/v1/calib";
export const L3_ZIP = `${BASE}/l3.zip`;
export const L2_ZIP = `${BASE}/l2.zip`;

async function json<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    throw new Error(body.error ?? `HTTP ${res.status}`);
  }
  return res.json() as Promise<T>;
}

export const calibApi = {
  summary: () => fetch(`${BASE}/summary`, { cache: "no-store" }).then(json<CalibSummary>),

  /** One tread photo of the bench (+ the gauge reading typed for that groove, if any). */
  l3Photo(
    meta: { tyre: string; method: Method; operator: string; pass: number; zone: Zone; gauge_mm?: number | null; tyre_size?: string },
    file: CapturedFile,
  ) {
    const fd = new FormData();
    fd.set("tyre", meta.tyre);
    fd.set("method", meta.method);
    fd.set("operator", meta.operator);
    fd.set("pass", String(meta.pass));
    fd.set("zone", meta.zone);
    if (meta.gauge_mm != null) fd.set("gauge_mm", String(meta.gauge_mm));
    if (meta.tyre_size) fd.set("tyre_size", meta.tyre_size);
    fd.set("file", file.blob, file.name);
    return fetch(`${BASE}/l3/photo`, { method: "POST", body: fd }).then(json<{ summary: CalibSummary }>);
  },

  /** Seconds of one finished pass -> timing.csv (the bake-off tie-break). */
  l3Timing: (t: { tyre: string; method: Method; operator: string; pass: number; seconds: number; retakes: number }) =>
    fetch(`${BASE}/l3/timing`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(t) }).then(json<unknown>),

  /** One sidewall: its photos (file name stem = shot) and the code typed from them. */
  l2(label: { element: string; size: string; load_speed: string; dot: string; notes: string }, files: { shot: string; file: CapturedFile }[]) {
    const fd = new FormData();
    for (const [k, v] of Object.entries(label)) fd.set(k, v);
    for (const { shot, file } of files) {
      const ext = /png$/i.test(file.mime) ? "png" : /webp$/i.test(file.mime) ? "webp" : "jpg";
      fd.append("file", file.blob, `${shot}.${ext}`);
    }
    return fetch(BASE + "/l2", { method: "POST", body: fd }).then(json<{ summary: CalibSummary }>);
  },
};
