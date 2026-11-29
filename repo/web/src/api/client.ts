import type { CapturedFile } from "../capture/CaptureProvider";
import type {
  Damage,
  DamagePatch,
  FinalizeResult,
  Inspection,
  InspectionAggregate,
  MediaKind,
  PublicReport,
  ReportListItem,
  SSEEventType,
  TyreResult,
  UnfinishedInspection,
  VehicleInspection,
  WheelPos,
} from "./types";
import type { Compare } from "../l5/types";
import { getReceptionist } from "../receptionist";
import type { PlateReading } from "../plate";

const BASE = "/api/v1";

async function json<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    throw new Error(body.error ?? `HTTP ${res.status}`);
  }
  return res.json() as Promise<T>;
}

/** An API error with its HTTP status and machine code (e.g. compare: NO_WALKAROUND). */
export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly code?: string) {
    super(message);
  }
}

async function jsonCoded<T>(res: Response): Promise<T> {
  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    throw new ApiError(body.error ?? `HTTP ${res.status}`, res.status, body.code);
  }
  return res.json() as Promise<T>;
}

/** PUT tyres answered 422: the typed text holds no tyre code. */
export class UnreadableTyreCode extends Error {
  constructor() {
    super("No se reconoce el código. Escribe, por ejemplo, 205/55 R16 91V DOT 3423.");
  }
}

export const api = {
  createInspection: (plate: string, kind: "CHECKIN" | "CHECKOUT" = "CHECKIN", checkin_id?: string) =>
    fetch(`${BASE}/inspections`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ plate, kind, checkin_id, created_by: getReceptionist() || undefined }),
    }).then(json<Inspection>),

  /** Home: inspections still in progress (not finalized, not dismissed), newest first. */
  listUnfinished: () =>
    fetch(`${BASE}/inspections?unfinished=1`, { cache: "no-store" })
      .then(json<{ inspections: UnfinishedInspection[] }>)
      .then((d) => d.inspections),

  /** Soft-dismiss: hides it from the unfinished list; nothing is deleted. */
  dismissInspection: async (id: string) => {
    const res = await fetch(`${BASE}/inspections/${encodeURIComponent(id)}/dismiss`, { method: "POST" });
    if (!res.ok) await json<unknown>(res);
  },

  /** Fix the plate of an inspection already in progress (keeps all its photos). */
  setPlate: (id: string, plate: string) =>
    fetch(`${BASE}/inspections/${id}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ plate }),
    }).then(json<Inspection>),

  /** L5 review: a hand-added damage (source MANUAL); returns the stored damage with its id. */
  addDamage: (id: string, d: Omit<Damage, "n" | "id"> & { n?: number }) =>
    fetch(`${BASE}/inspections/${id}/damages`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ...d, n: undefined }),
    }).then(json<Damage>),

  /** L5 review: one edit of a stored damage (only the changed fields). */
  patchDamage: (id: string, damageId: string, patch: DamagePatch) =>
    fetch(`${BASE}/inspections/${id}/damages/${encodeURIComponent(damageId)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(patch),
    }).then(json<Damage>),

  /** L5 review: store (null removes) the single-take video of all the damage. */
  setDamageVideo: (id: string, video: { media_url: string; name?: string } | null) =>
    fetch(`${BASE}/inspections/${id}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ damage_video: video }),
    }).then(json<Inspection>),

  /** Check-out lookup: the car's inspections, newest first. */
  listVehicleInspections: (plate: string) =>
    fetch(`${BASE}/vehicles/${encodeURIComponent(plate)}/inspections`, { cache: "no-store" })
      .then(json<{ plate: string; inspections: VehicleInspection[] }>)
      .then((d) => d.inspections),

  /** Check-out {id} vs its check-in, computed and stored by the server (rodi.compare.v1).
   *  Throws ApiError with code NO_WALKAROUND / NO_CHECKIN_WALKAROUND / NO_CHECKIN / NOT_CHECKOUT. */
  compareInspection: (id: string) =>
    fetch(`${BASE}/inspections/${id}/compare`, { cache: "no-store" }).then(jsonCoded<Compare>),

  /** Read the licence plate from one photo (worker OCR, nothing stored). */
  readPlate: (photo: Blob, name = "plate.jpg") => {
    const fd = new FormData();
    fd.set("file", photo, name);
    return fetch(`${BASE}/plate/read`, { method: "POST", body: fd }).then(json<PlateReading>);
  },

  getInspection: (id: string) => fetch(`${BASE}/inspections/${id}`).then(json<InspectionAggregate>),

  decodeTyre: (text: string) =>
    fetch(`${BASE}/decode/tyre`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text }),
    }).then(json<TyreResult>),

  /** Manual/corrected tyre code for one wheel. Missing groups (e.g. the DOT) are kept from the
   *  stored read; unreadable text is rejected (HTTP 422, nothing stored). */
  putTyre: async (id: string, pos: WheelPos, text: string, source: "MANUAL" | "CORRECTED" = "MANUAL") => {
    const res = await fetch(`${BASE}/inspections/${id}/tyres/${pos}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text, source }),
    });
    if (res.status === 422) throw new UnreadableTyreCode();
    return json<TyreResult & { wheel_pos: WheelPos }>(res);
  },

  /** L4: customer page data. Token = 26-char base32 (or demo-<name> with RODI_DEMO_DIR). */
  getPublicReport: (token: string) =>
    fetch(`${BASE}/public/${encodeURIComponent(token)}`, { cache: "no-store" }).then(json<PublicReport>),

  /** Staff "Informes" log: finalized customer reports, newest first. */
  listReports: (limit = 50) =>
    fetch(`${BASE}/reports?limit=${limit}`, { cache: "no-store" })
      .then(json<{ reports: ReportListItem[] }>)
      .then((d) => d.reports),

  /** L4: freeze the customer report and get the public link for the QR.
   *  L5: pass the reviewed intake to also freeze the intake sheet (kind INTAKE).
   *  Throws ApiError with code CHECKOUT_NO_REPORT for a check-out (it has no customer report). */
  finalize: (id: string, intake?: unknown) =>
    fetch(`${BASE}/inspections/${id}/finalize`, {
      method: "POST",
      ...(intake ? { headers: { "Content-Type": "application/json" }, body: JSON.stringify({ intake }) } : {}),
    }).then(jsonCoded<FinalizeResult>),

  /** Plain multipart (P0). XHR instead of fetch so the UI gets upload progress. */
  uploadMedia(
    id: string,
    file: CapturedFile,
    meta: { kind: MediaKind; wheel_pos?: WheelPos; zone_hint?: "INNER" | "CENTER" | "OUTER" },
    onProgress?: (fraction: number) => void,
  ): Promise<{ media: { id: string }; job_id: number; url: string }> {
    const fd = new FormData();
    fd.set("kind", meta.kind);
    if (meta.wheel_pos) fd.set("wheel_pos", meta.wheel_pos);
    if (meta.zone_hint) fd.set("zone_hint", meta.zone_hint);
    if (file.quality) fd.set("quality", JSON.stringify(file.quality));
    fd.set("file", file.blob, file.name); // file last: server streams it
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open("POST", `${BASE}/inspections/${id}/media`);
      xhr.upload.onprogress = (e) => e.lengthComputable && onProgress?.(e.loaded / e.total);
      xhr.onload = () =>
        xhr.status < 300 ? resolve(JSON.parse(xhr.responseText)) : reject(new Error(xhr.responseText));
      xhr.onerror = () => reject(new Error("network error"));
      xhr.send(fd);
    });
  },
};

/** SSE subscription; EventSource reconnects and sends Last-Event-ID by itself. */
export function subscribe(
  inspectionId: string,
  handlers: Partial<Record<SSEEventType, (data: unknown) => void>>,
): () => void {
  const es = new EventSource(`${BASE}/inspections/${inspectionId}/events`);
  for (const [type, fn] of Object.entries(handlers)) {
    es.addEventListener(type, (e) => fn?.(JSON.parse((e as MessageEvent).data)));
  }
  return () => es.close();
}
