// Pure review state (the receptionist's edits). Mirrors internal/intake/dedup.go
// (SetStatus / Merge / Unmerge / ManualDamage); the server's /l5/finalize does
// the final numbering + summary.
import type { Damage, DamageStatus, DamageType } from "../api/types";
import type { Intake, Keyframe } from "./types";
import { anchor, zoneLabel, type TapZone } from "./zonemap";
import zones from "../../../schemas/zones.json";

export type Action =
  | { kind: "status"; n: number; status: DamageStatus }
  | { kind: "merge"; src: number; dst: number }
  | { kind: "unmerge"; n: number }
  /** client_id: the damage's idempotency key, made by the caller (newClientId) so the reducer stays pure. */
  | { kind: "add"; zone: TapZone; type: DamageType; t: number; kf?: Keyframe; tap?: { x: number; y: number }; media_url?: string; client_id?: string }
  | { kind: "edit"; n: number; zone: TapZone }
  | { kind: "video"; video: Intake["damage_video"] | null }
  | { kind: "media"; n: number; media_url: string }
  /** The server stored damage n (POST answered): keep its id for later edits. Matched by
   *  client_id when given (numbers can change when a draft is reconciled), else by n. */
  | { kind: "stored"; n: number; id: string; client_id?: string }
  | { kind: "reset"; intake: Intake };

function nextGroup(ds: Damage[]): string {
  const used = new Set(ds.map((d) => d.group_id).filter(Boolean));
  for (let k = 1; ; k++) if (!used.has(`G${k}`)) return `G${k}`;
}

const typeES = zones.damage_types as Record<string, string>;

export function reduce(s: Intake, a: Action): Intake {
  const ds = s.damages.map((d) => ({ ...d }));
  const find = (n: number) => ds.find((d) => d.n === n);
  switch (a.kind) {
    case "reset":
      return a.intake;
    case "video": {
      const rest = { ...s };
      delete rest.damage_video;
      return a.video ? { ...rest, damage_video: a.video } : rest;
    }
    case "status": {
      const d = find(a.n);
      if (d) d.status = a.status;
      break;
    }
    case "merge": {
      const src = find(a.src), dst = find(a.dst);
      if (!src || !dst || src === dst) return s;
      const g = dst.group_id ?? src.group_id ?? nextGroup(ds);
      const old = src.group_id;
      dst.group_id = g;
      for (const d of ds) if (d === src || (old && d.group_id === old)) d.group_id = g;
      break;
    }
    case "unmerge": {
      const d = find(a.n);
      if (!d?.group_id) return s;
      const g = d.group_id;
      d.group_id = null;
      const left = ds.filter((x) => x.group_id === g);
      if (left.length === 1) left[0].group_id = null;
      break;
    }
    case "stored": {
      const d = a.client_id ? ds.find((x) => x.client_id === a.client_id) : find(a.n);
      if (!d || d.id === a.id) return s;
      d.id = a.id;
      break;
    }
    case "media": {
      // Photo attached after creation (e.g. a damage left without evidence once the video was removed).
      const d = find(a.n);
      if (!d) return s;
      d.evidence = { frame_t_s: d.t_start_s, ...d.evidence, media_url: a.media_url };
      break;
    }
    case "edit": {
      const d = find(a.n);
      if (!d) return s;
      d.part = a.zone.part;
      d.side = a.zone.side;
      d.position = a.zone.position || null;
      d.zone_label_es = zoneLabel(d.part, d.side, a.zone.position);
      d.diagram = anchor(d.part, d.side);
      break;
    }
    case "add": {
      const n = ds.reduce((m, d) => Math.max(m, d.n), 0) + 1;
      const d: Damage = {
        n, part: a.zone.part, side: a.zone.side, position: a.zone.position || null,
        zone_label_es: zoneLabel(a.zone.part, a.zone.side, a.zone.position),
        // The receptionist saw it herself: confirmed (the server's default for hand-added damages too).
        type: a.type, description_es: typeES[a.type] ?? "", confidence: 1,
        status: "CONFIRMED", source: "MANUAL", t_start_s: a.t, t_end_s: a.t,
        diagram: anchor(a.zone.part, a.zone.side), group_id: null,
        ...(a.client_id ? { client_id: a.client_id } : {}),
      };
      if (a.kf) {
        d.evidence = { frame_t_s: a.kf.t_s, overview_path: a.kf.path };
        if (a.tap) {
          d.evidence.bbox = [
            Math.min(Math.max(a.tap.x - 0.08, 0), 0.84), Math.min(Math.max(a.tap.y - 0.05, 0), 0.9), 0.16, 0.1,
          ];
        }
      }
      if (a.media_url) d.evidence = { frame_t_s: a.t, ...d.evidence, media_url: a.media_url };
      ds.push(d);
      break;
    }
  }
  return { ...s, damages: ds };
}

/** Unsynced device draft reconciled with the server when the review reopens (before it is
 *  pushed again, see sync.ts). The server is the
 *  source of truth for every damage with an id: a re-analysis ("grabar otra vuelta")
 *  deletes the PENDING proposals, so a draft damage whose id is gone is dropped; the
 *  draft's copy of a surviving row is kept (it holds this device's edits whose PATCH
 *  failed), server rows the draft lacks are appended, and id-less damages (added by
 *  hand here, POST not yet stored) stay. Walk/video always come from the latest analysis: the review never
 *  edits them. Damages are renumbered 1..k and lone "same incident" groups cleared.
 *  Finalize does the same server-side (reconcileReviewed in internal/api/finalize_intake.go). */
export function reconcile(saved: Intake, server: Damage[], analysed?: Pick<Intake, "walk" | "video">): Intake {
  const rows = new Map(server.filter((d) => d.id).map((d) => [d.id!, d]));
  const byClient = new Map(server.filter((d) => d.id && d.client_id).map((d) => [d.client_id!, d.id!]));
  const seen = new Set<string>();
  // An id-less damage whose client_id is stored is that row: its POST was stored but the
  // answer never reached the draft (review left before it came, or lost on the network).
  const withIds = saved.damages.map((d) =>
    !d.id && d.client_id && byClient.has(d.client_id) ? { ...d, id: byClient.get(d.client_id) } : d);
  const kept = withIds.filter((d) => {
    if (!d.id) return true;
    if (!rows.has(d.id) || seen.has(d.id)) return false;
    seen.add(d.id);
    return true;
  });
  const ds = [...kept, ...[...rows.values()].filter((d) => !seen.has(d.id!))].map((d, i) => ({ ...d, n: i + 1 }));
  const size = new Map<string, number>();
  for (const d of ds) if (d.group_id) size.set(d.group_id, (size.get(d.group_id) ?? 0) + 1);
  for (const d of ds) if (d.group_id && size.get(d.group_id)! < 2) d.group_id = null;
  return { ...saved, ...(analysed ? { walk: analysed.walk, video: analysed.video } : {}), damages: ds };
}

export function counts(s: Intake) {
  const live = s.damages.filter((d) => d.status !== "REJECTED");
  return {
    live: live.length,
    pending: live.filter((d) => d.status === "PENDING").length,
    confirmed: live.filter((d) => d.status === "CONFIRMED").length,
    rejected: s.damages.length - live.length,
  };
}

/** Numbers of the live (not rejected) damages that still need a photo or video.
 *  A damage has evidence when it carries its own photo/video or a walk-around frame;
 *  a single-take damage video covers every damage. */
export function missingEvidence(s: Intake): number[] {
  if (s.damage_video?.media_url) return [];
  return s.damages
    .filter((d) => d.status !== "REJECTED")
    .filter((d) => !(d.evidence?.media_url || d.evidence?.overview_path || d.evidence?.crop_path))
    .map((d) => d.n);
}
