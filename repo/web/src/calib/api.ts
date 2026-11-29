/* Staff calibration bench API (internal/api/calib.go). Kept apart from the inspection client. */
import type { CapturedFile } from "../capture/CaptureProvider";
import type { Method, Zone } from "../capture/treadGuide";
import { photoExt, type CalibSummary } from "./logic";

const BASE = "/api/v1/calib";
export const L3_ZIP = `${BASE}/l3.zip`;
export const L2_ZIP = `${BASE}/l2.zip`;

/** A failed request; `status` lets the UI handle 409 (that sidewall already exists). */
export class CalibError extends Error {
  constructor(message: string, readonly status: number) {
    super(message);
  }
}

async function json<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    throw new CalibError(body.error ?? `HTTP ${res.status}`, res.status);
  }
  return res.json() as Promise<T>;
}

const newId = (path: string) => fetch(`${BASE}/${path}`, { method: "POST" }).then(json<{ id: string }>).then((r) => r.id);

export const calibApi = {
  summary: () => fetch(`${BASE}/summary`, { cache: "no-store" }).then(json<CalibSummary>),

  /** Reserves the next free tyre id (t01, t02, ...): two phones never get the same one. */
  newL3Tyre: () => newId("l3/tyre"),
  /** Reserves the next free sidewall id (s01, s02, ...). */
  newL2Element: () => newId("l2/element"),

  /** One tread photo of the bench (+ the gauge reading typed for that groove, if any). A groove
   *  that already has a photo answers 409 unless `retake` (the operator tapped it to repeat it). */
  l3Photo(
    meta: {
      tyre: string; method: Method; operator: string; pass: number; zone: Zone;
      gauge_mm?: number | null; tyre_size?: string; retake?: boolean;
    },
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
    if (meta.retake) fd.set("retake", "1");
    fd.set("file", file.blob, file.name);
    return fetch(`${BASE}/l3/photo`, { method: "POST", body: fd }).then(json<{ summary: CalibSummary }>);
  },

  /** Seconds of one finished pass -> timing.csv (the bake-off tie-break). */
  l3Timing: (t: { tyre: string; method: Method; operator: string; pass: number; seconds: number; retakes: number }) =>
    fetch(`${BASE}/l3/timing`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(t) }).then(json<unknown>),

  /** One sidewall: its photos (file name stem = shot) and the code typed from them. An element
   *  saved before answers 409 unless `replace` (the operator confirmed replacing it). */
  l2(
    label: { element: string; size: string; load_speed: string; dot: string; notes: string },
    files: { shot: string; file: CapturedFile }[],
    replace = false,
  ) {
    const fd = new FormData();
    for (const [k, v] of Object.entries(label)) fd.set(k, v);
    if (replace) fd.set("replace", "1");
    for (const { shot, file } of files) fd.append("file", file.blob, `${shot}.${photoExt(file)}`);
    return fetch(BASE + "/l2", { method: "POST", body: fd }).then(json<{ summary: CalibSummary }>);
  },
};
