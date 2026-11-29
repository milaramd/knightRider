/**
 * Draft cache: everything the receptionist has typed or chosen for an inspection, kept on
 * this device so a reload, a wrong tap, the browser killing the tab or a dropped network
 * never loses work. One JSON record per inspection under `rodi:draft:<id>` in localStorage.
 *
 * Public API
 *   type Draft, WheelDraft, TreadDraft, FrozenReport, WheelStep
 *   NEW_INSPECTION                    pseudo id for the plate typed before the inspection exists
 *   getDraft(id)                      the draft, or null
 *   saveDraft(draft)                  write a whole draft (sets updatedAt, fills startedAt)
 *   patchDraft(id, patch)             shallow-merge fields into a draft, creating it if missing
 *   ensureDraft(id)                   the draft, created empty if missing (e.g. for startedAt)
 *   patchWheel(id, pos, patch)        shallow-merge into draft.wheels[pos]
 *   markWheelDone(id, pos, step)      record a finished wheel step (SIDEWALL / TREAD)
 *   setDraftField(id, key, value)     free-form form field (undefined deletes it)
 *   finishDraft(id, patch?)           mark finished (finalize succeeded); hidden from listDrafts
 *   listDrafts(opts?)                 unfinished drafts, most recently updated first
 *   removeDraft(id)                   delete a draft (e.g. "discard" on an unfinished list)
 *   pruneDrafts(now?)                 drop finished drafts > 7 days old and stale drafts > 30 days
 *   subscribeDrafts(fn)               change listener (same tab + other tabs); returns unsubscribe
 *   useDraftField(id, key, initial)   React state backed by draft.fields[key]
 *
 * Every storage access is wrapped in try/catch. When localStorage is unavailable (private
 * mode, quota, disabled) an in-memory copy keeps the cache working for the life of the page.
 * Old ad-hoc keys (rodi:done:, rodi:sw:, rodi:tread:, rodi:report:, rodi:t0:) are folded into
 * the draft the first time it is read, then deleted.
 */
import { useCallback, useEffect, useRef, useState } from "react";
import type { WheelPos } from "./api/types";

export type WheelStep = "SIDEWALL" | "TREAD";

/** Tread capture progress for one wheel (TreadCapture). */
export interface TreadDraft {
  method: string;
  shots: { zone: string; pass: number; ok: boolean; err?: string }[];
  /** Manual depth-gauge values, mm, by zone (INNER / CENTER / OUTER). */
  manual: Record<string, number>;
}

export interface WheelDraft {
  /** Wheel steps finished on this device, shown before the backend reports back. */
  done?: WheelStep[];
  /** Index of the next sidewall shot (SidewallCapture). */
  sidewallShot?: number;
  /** Manual tyre-code text typed in the sidewall screen, before or after "Editar". */
  tyreCode?: string;
  tread?: TreadDraft;
}

/** The customer report frozen by Deliver (so a reload doesn't create a new version). */
export interface FrozenReport {
  token: string;
  url: string;
  version: number | null;
  /** Fingerprint of the data the report was built from. */
  fp?: string;
}

export interface Draft {
  /** Inspection id (or NEW_INSPECTION for the plate typed before creating one). */
  id: string;
  /** Last plate known for this inspection (submitted). */
  plate?: string;
  /** Last visited flow path, including the query string, e.g. "/i/<id>/rueda/FL/banda". */
  path?: string;
  /** Route step of `path` (routes.tsx `step`). */
  step?: number;
  /** Inspection kind, once known (flow.ts rememberKind): a check-out has its own short flow. */
  kind?: "CHECKIN" | "CHECKOUT";
  wheels: Partial<Record<WheelPos, WheelDraft>>;
  /** Free-form unsubmitted form state, e.g. { plateInput: "1234 ABC" }. */
  fields: Record<string, unknown>;
  report?: FrozenReport;
  /** Receptionist who started the inspection on this device. */
  createdBy?: string;
  /** Epoch ms. */
  startedAt: number;
  /** Ms spent only waiting for the server (finished waits, see waits.ts): not receptionist time. */
  waitedMs?: number;
  updatedAt: number;
  /** Set when the inspection was finalized (Deliver); finished drafts are not listed. */
  finishedAt?: number;
}

export type DraftPatch = Partial<Omit<Draft, "id">>;

/** Pseudo id holding the new-inspection form before the server returns a real id. */
export const NEW_INSPECTION = "_new";

const PREFIX = "rodi:draft:";
const DAY = 24 * 60 * 60 * 1000;
const FINISHED_TTL = 7 * DAY;
const STALE_TTL = 30 * DAY;
const POSITIONS: WheelPos[] = ["FL", "FR", "RL", "RR"];

/* ---------- storage with in-memory fallback ---------- */

const mem = new Map<string, string>();

function ls(): Storage | null {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}
function read(k: string): string | null {
  try {
    const v = ls()?.getItem(k);
    if (v != null) return v;
  } catch { /* unavailable */ }
  return mem.get(k) ?? null;
}
function write(k: string, v: string) {
  mem.set(k, v);
  try { ls()?.setItem(k, v); } catch { /* quota / private mode: memory copy remains */ }
}
function del(k: string) {
  mem.delete(k);
  try { ls()?.removeItem(k); } catch { /* unavailable */ }
}
function keys(): string[] {
  const out = new Set(mem.keys());
  try {
    const s = ls();
    if (s) for (let i = 0; i < s.length; i++) {
      const k = s.key(i);
      if (k != null) out.add(k);
    }
  } catch { /* unavailable */ }
  return [...out];
}

/* ---------- change notification ---------- */

type Listener = (id: string) => void;
const listeners = new Set<Listener>();
function emit(id: string) {
  for (const l of listeners) {
    try { l(id); } catch { /* a bad listener must not break saving */ }
  }
}

/** Calls `fn(id)` after any draft changes, in this tab or another one. Returns unsubscribe. */
export function subscribeDrafts(fn: Listener): () => void {
  listeners.add(fn);
  const onStorage = (e: StorageEvent) => {
    if (e.key?.startsWith(PREFIX)) fn(e.key.slice(PREFIX.length));
  };
  try { globalThis.addEventListener?.("storage", onStorage); } catch { /* no window */ }
  return () => {
    listeners.delete(fn);
    try { globalThis.removeEventListener?.("storage", onStorage); } catch { /* no window */ }
  };
}

/* ---------- parsing / legacy migration ---------- */

function parse(raw: string | null): Draft | null {
  if (!raw) return null;
  try {
    const d = JSON.parse(raw) as Partial<Draft> | null;
    if (!d || typeof d !== "object" || typeof d.id !== "string" || !d.id) return null;
    const now = Date.now();
    return {
      ...d,
      id: d.id,
      wheels: d.wheels && typeof d.wheels === "object" ? d.wheels : {},
      fields: d.fields && typeof d.fields === "object" ? d.fields : {},
      startedAt: typeof d.startedAt === "number" ? d.startedAt : now,
      updatedAt: typeof d.updatedAt === "number" ? d.updatedAt : now,
    };
  } catch {
    return null;
  }
}

function json<T>(k: string): T | null {
  try { return JSON.parse(read(k) ?? "null") as T | null; } catch { return null; }
}

/** Builds a draft from the pre-draft keys of one inspection, deleting them. Null if none. */
function migrateLegacy(id: string): Draft | null {
  const used: string[] = [];
  const wheels: Partial<Record<WheelPos, WheelDraft>> = {};
  const wheel = (p: WheelPos) => (wheels[p] ??= {});

  const doneKey = `rodi:done:${id}`;
  const done = json<string[]>(doneKey);
  if (read(doneKey) != null) used.push(doneKey);
  if (Array.isArray(done))
    for (const s of done) {
      const [p, kind] = String(s).split(":") as [WheelPos, WheelStep];
      if (POSITIONS.includes(p) && (kind === "SIDEWALL" || kind === "TREAD")) {
        const w = wheel(p);
        w.done = [...new Set([...(w.done ?? []), kind])];
      }
    }
  for (const p of POSITIONS) {
    const swKey = `rodi:sw:${id}:${p}`;
    const sw = read(swKey);
    if (sw != null) {
      used.push(swKey);
      const n = Number(sw);
      if (Number.isFinite(n) && n > 0) wheel(p).sidewallShot = n;
    }
    const trKey = `rodi:tread:${id}:${p}`;
    const tr = json<TreadDraft>(trKey);
    if (read(trKey) != null) used.push(trKey);
    if (tr && typeof tr.method === "string" && Array.isArray(tr.shots)) wheel(p).tread = tr;
  }
  const repKey = `rodi:report:${id}`;
  const report = json<FrozenReport>(repKey);
  if (read(repKey) != null) used.push(repKey);
  const t0Key = `rodi:t0:${id}`;
  const t0 = Number(read(t0Key));
  if (read(t0Key) != null) used.push(t0Key);

  if (!used.length) return null;
  const now = Date.now();
  const d: Draft = { id, wheels, fields: {}, startedAt: t0 > 0 ? t0 : now, updatedAt: now };
  if (report && typeof report.token === "string") {
    d.report = report;
    d.finishedAt = now; // it had been finalized
  }
  write(PREFIX + id, JSON.stringify(d));
  used.forEach(del);
  return d;
}

const LEGACY = /^rodi:(?:done|report|t0):(.+)$|^rodi:(?:sw|tread):(.+):(?:FL|FR|RL|RR)$/;

/** Migrates every inspection that still only has legacy keys. */
function migrateAllLegacy() {
  const ids = new Set<string>();
  for (const k of keys()) {
    const m = LEGACY.exec(k);
    if (m) ids.add(m[1] ?? m[2]);
  }
  for (const id of ids) if (read(PREFIX + id) == null) migrateLegacy(id);
}

/* ---------- public API ---------- */

/** The draft for `id`, or null. Never throws. */
export function getDraft(id: string): Draft | null {
  if (!id) return null;
  return parse(read(PREFIX + id)) ?? migrateLegacy(id);
}

/** Writes a whole draft. `updatedAt` is set to now; `startedAt` defaults to now. */
export function saveDraft(draft: Omit<Draft, "startedAt" | "updatedAt" | "wheels" | "fields"> & Partial<Draft>): Draft {
  const now = Date.now();
  const d: Draft = { wheels: {}, fields: {}, startedAt: now, ...draft, updatedAt: now };
  write(PREFIX + d.id, JSON.stringify(d));
  emit(d.id);
  return d;
}

/** The draft for `id`, created (and saved) empty if there is none. */
export function ensureDraft(id: string): Draft {
  return getDraft(id) ?? saveDraft({ id });
}

/** Shallow-merges `patch` into the draft (creating it). `wheels`/`fields` are replaced, use
 *  patchWheel / setDraftField to change one entry. */
export function patchDraft(id: string, patch: DraftPatch): Draft {
  const cur = getDraft(id);
  return saveDraft({ ...(cur ?? { id }), ...patch, id });
}

/** Shallow-merges `patch` into `draft.wheels[pos]`. */
export function patchWheel(id: string, pos: WheelPos, patch: Partial<WheelDraft>): Draft {
  const cur = getDraft(id);
  const wheels = { ...(cur?.wheels ?? {}) };
  wheels[pos] = { ...(wheels[pos] ?? {}), ...patch };
  return patchDraft(id, { wheels });
}

/** Records that a wheel step was finished on this device. */
export function markWheelDone(id: string, pos: WheelPos, step: WheelStep): Draft {
  const done = getDraft(id)?.wheels[pos]?.done ?? [];
  return done.includes(step) ? (getDraft(id) as Draft) : patchWheel(id, pos, { done: [...done, step] });
}

/** Sets one free-form field (`undefined` deletes it). */
export function setDraftField(id: string, key: string, value: unknown): Draft {
  const fields = { ...(getDraft(id)?.fields ?? {}) };
  if (value === undefined) delete fields[key];
  else fields[key] = value;
  return patchDraft(id, { fields });
}

/** Marks the inspection finalized: kept (e.g. for the frozen report) but no longer listed. */
export function finishDraft(id: string, patch: DraftPatch = {}): Draft {
  return patchDraft(id, { ...patch, finishedAt: Date.now() });
}

/** Deletes the draft (and any legacy keys left for it). */
export function removeDraft(id: string): void {
  if (!id) return;
  del(PREFIX + id);
  for (const k of keys()) {
    const m = LEGACY.exec(k);
    if (m && (m[1] ?? m[2]) === id) del(k);
  }
  emit(id);
}

/**
 * Drafts on this device, most recently updated first. By default only unfinished, real
 * inspections: finished drafts, NEW_INSPECTION (ids starting with "_") and demo inspections
 * ("demo-…") are left out.
 */
export function listDrafts(opts: { includeFinished?: boolean } = {}): Draft[] {
  migrateAllLegacy();
  const out: Draft[] = [];
  for (const k of keys()) {
    if (!k.startsWith(PREFIX)) continue;
    const d = parse(read(k));
    if (!d) continue;
    if (d.id.startsWith("_") || d.id.startsWith("demo-")) continue;
    if (d.finishedAt && !opts.includeFinished) continue;
    out.push(d);
  }
  return out.sort((a, b) => b.updatedAt - a.updatedAt);
}

/** Removes finished drafts older than 7 days, any draft untouched for 30 days and corrupt
 *  records. Returns the removed ids. */
export function pruneDrafts(now = Date.now()): string[] {
  const gone: string[] = [];
  for (const k of keys()) {
    if (!k.startsWith(PREFIX)) continue;
    const d = parse(read(k));
    const old = !d || (d.finishedAt ? now - d.finishedAt > FINISHED_TTL : now - d.updatedAt > STALE_TTL);
    if (old) {
      del(k);
      gone.push(d?.id ?? k.slice(PREFIX.length));
    }
  }
  return gone;
}

type SetValue<T> = (v: T | ((prev: T) => T)) => void;

/**
 * React state backed by `draft.fields[key]` of inspection `id`: restored on mount, written on
 * every change. With no `id` it behaves like plain useState.
 */
export function useDraftField<T>(id: string | undefined | null, key: string, initial: T): [T, SetValue<T>] {
  // `initial` is only the default: changing it later must not re-read the draft.
  const initialRef = useRef(initial);
  const readValue = useCallback((): T => {
    const v = id ? getDraft(id)?.fields[key] : undefined;
    return v === undefined ? initialRef.current : (v as T);
  }, [id, key]);
  const [value, setValue] = useState<T>(readValue);
  const ref = useRef(value);
  ref.current = value;

  // A different inspection or field: load its value.
  const [loaded, setLoaded] = useState(`${id}\u0000${key}`);
  if (loaded !== `${id}\u0000${key}`) {
    setLoaded(`${id}\u0000${key}`);
    const v = readValue();
    ref.current = v;
    setValue(v);
  }

  // Changed elsewhere (another tab, removeDraft): follow it.
  useEffect(() => {
    if (!id) return;
    return subscribeDrafts((changed) => {
      if (changed !== id) return;
      const v = readValue();
      if (JSON.stringify(v) !== JSON.stringify(ref.current)) {
        ref.current = v;
        setValue(v);
      }
    });
  }, [id, readValue]);

  const set = useCallback<SetValue<T>>(
    (v) => {
      const next = typeof v === "function" ? (v as (p: T) => T)(ref.current) : v;
      ref.current = next;
      setValue(next);
      if (id) setDraftField(id, key, next);
    },
    [id, key],
  );
  return [value, set];
}
