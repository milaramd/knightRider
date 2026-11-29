/* Pure helpers of the staff calibration bench (/calibracion). Kept free of React so they are
 * unit-tested (logic.test.ts). Server side: internal/calib, GET /api/v1/calib/summary. */
import type { Method, Zone } from "../capture/treadGuide";
import { ZONES } from "../capture/treadGuide";

export interface L3Session { method: Method; operator: string; pass: number; zones: Zone[]; seconds?: number }
export interface L3Tyre { id: string; tyre_size?: string; gauge: Partial<Record<Zone, number[]>>; sessions: L3Session[]; last_at: string }
export interface L3MethodStats { method: Method; photos: number; tyres: number; tyres_complete: number; zones: Record<Zone, number> }
export interface L3Photo { tyre: string; method: Method; operator: string; pass: number; zone: Zone; gauge_mm?: number; at: string }
export interface L3Summary {
  photos: number;
  labelled_zones: number;
  timed_passes: number;
  last_at?: string;
  last?: L3Photo;
  methods: L3MethodStats[];
  tyres: L3Tyre[];
  operators: string[];
}
export interface L2Sidewall { element: string; size: string; load_speed: string; dot: string; notes?: string; files: string[]; at: string }
export interface L2Summary { elements: number; photos: number; last_at?: string; items: L2Sidewall[] }
export interface CalibSummary { l3: L3Summary; l2: L2Summary }

/**
 * Several requests return a summary (the 15 s poll, every upload). A poll sent before an upload
 * can answer after it with older data; `accept(stamp)` lets only the newest through. Stamp a
 * poll with the time it was SENT and an upload's summary with the time it ARRIVED: a poll sent
 * after that arrival was computed after the save, an earlier one may not have been.
 */
export function summaryGate() {
  let last = -Infinity;
  return {
    accept(stamp: number): boolean {
      if (stamp < last) return false;
      last = stamp;
      return true;
    },
  };
}

/** File extension to upload a photo with: the real one (HEIC stays HEIC, never named .jpg). */
export function photoExt(f: { mime: string; name: string }): "jpg" | "png" | "webp" | "heic" {
  const m = f.mime.toLowerCase();
  const n = f.name.toLowerCase();
  if (/hei[cf]/.test(m) || /\.hei[cf]$/.test(n)) return "heic";
  if (/png$/.test(m) || (!m && n.endsWith(".png"))) return "png";
  if (/webp$/.test(m) || (!m && n.endsWith(".webp"))) return "webp";
  return "jpg";
}

/** Gauge reading typed with the numeric keypad: "4,2" or "4.2" -> 4.2 (one decimal).
 *  null = empty or not a plausible depth (0..20 mm). */
export function parseGauge(s: string): number | null {
  const t = s.trim().replace(",", ".");
  if (!/^\d{1,2}(\.\d*)?$|^\.\d+$/.test(t)) return null;
  const v = Math.round(Number(t) * 10) / 10;
  return Number.isFinite(v) && v >= 0 && v <= 20 ? v : null;
}

/** "4.2" -> "4,2" (Spanish decimal comma). */
export const mm = (v: number) => v.toFixed(1).replace(".", ",");

/** Same folder name the server derives (internal/calib.Slug), to match sessions to the operator:
 *  lower case, "l·l" -> "ll", Unicode NFD with every combining mark dropped, spaces -> "_",
 *  anything but [a-z0-9_-] dropped, max 32. */
export function slug(name: string): string {
  return name
    .trim()
    .toLowerCase()
    .replace(/l·l/g, "ll")
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .replace(/ /g, "_")
    .replace(/[^a-z0-9_-]+/g, "")
    .replace(/^[_-]+|[_-]+$/g, "")
    .slice(0, 32);
}

/** Sessions of one tyre for one method and operator, by pass. */
export function sessionsOf(tyre: L3Tyre | undefined, method: Method, operator: string): L3Session[] {
  const op = slug(operator);
  return (tyre?.sessions ?? []).filter((s) => s.method === method && s.operator === op).sort((a, b) => a.pass - b.pass);
}

/** Pass to resume when the tyre/method/operator is (re)selected: the last one, or 1. */
export function currentPass(tyre: L3Tyre | undefined, method: Method, operator: string): number {
  const ss = sessionsOf(tyre, method, operator);
  return ss.length ? ss[ss.length - 1].pass : 1;
}

/** Zones already photographed in that pass. */
export function zonesDone(tyre: L3Tyre | undefined, method: Method, operator: string, pass: number): Zone[] {
  return sessionsOf(tyre, method, operator).find((s) => s.pass === pass)?.zones ?? [];
}

/** First zone still missing in protocol order (null = pass complete). */
export function nextZone(done: readonly Zone[]): Zone | null {
  return ZONES.find((z) => !done.includes(z)) ?? null;
}

/** Size field once the tyre field changes: that tyre's known size, else empty. A size shown for
 *  one tyre must never stay for another: every photo uploads the field as its tyre_size, and
 *  rodi-l3-calib takes the tyre radius from it. */
export function sizeForTyre(tyre: L3Tyre | undefined): string {
  return tyre?.tyre_size ?? "";
}

/** A gauge reading is required for the first photo of each tyre zone; later photos may add one. */
export function gaugeRequired(tyre: L3Tyre | undefined, zone: Zone): boolean {
  return !(tyre?.gauge[zone]?.length);
}

/** What a typed gauge reading (or a photo waiting for one) is for: one groove of one pass of one
 *  tyre, method and operator, as a first shot or a retake. */
export interface L3Target { tyre: string; method: Method; operator: string; pass: number; zone: Zone | null; retake: boolean }

/** Key of a target; operator compared by its folder name, like the server. */
export function targetKey(t: L3Target): string {
  return [t.tyre, t.method, slug(t.operator), t.pass, t.zone ?? "-", t.retake ? "retake" : "first"].join("|");
}

/** A value bound to the target it was entered for. */
export interface Bound<T> { key: string; value: T }

/** The bound value only while its target is still the current one: a reading typed for CENTER
 *  must never be saved against INNER after a retake tap, a method/operator/pass/tyre switch or a
 *  progress update from another phone. Any change of target drops it, whatever the code path. */
export function boundTo<T>(b: Bound<T> | null, key: string): T | null {
  return b != null && b.key === key ? b.value : null;
}

export function median(v: number[]): number | null {
  if (!v.length) return null;
  const s = [...v].sort((a, b) => a - b);
  const n = s.length;
  return n % 2 ? s[(n - 1) / 2] : (s[n / 2 - 1] + s[n / 2]) / 2;
}

/** "hace 3 min" from an RFC 3339 time. */
export function ago(iso: string | undefined, now = Date.now()): string {
  if (!iso) return "—";
  const s = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (s < 60) return `hace ${s} s`;
  if (s < 3600) return `hace ${Math.floor(s / 60)} min`;
  return `hace ${Math.floor(s / 3600)} h`;
}

const OP_KEY = "rodi:calib-operator";
export function getOperator(fallback = ""): string {
  try { return localStorage.getItem(OP_KEY) ?? fallback; } catch { return fallback; }
}
export function setOperator(name: string): void {
  try { localStorage.setItem(OP_KEY, name.trim()); } catch { /* private mode: not remembered */ }
}
