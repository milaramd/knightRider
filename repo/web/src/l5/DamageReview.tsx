import { useEffect, useMemo, useReducer, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import zones from "../../../schemas/zones.json";
import type { DamageStatus, DamageType, Side } from "../api/types";
import { api } from "../api/client";
import { CarDiagram } from "../components/CarDiagram";
import { SectorStrip } from "../components/SectorStrip";
import { draft, l5api } from "./api";
import { counts, missingEvidence, reconcile, reduce, type Action } from "./review";
import { draftToSend, newClientId, serverIntake, syncOps, unsynced } from "./sync";
import { SIDE_ES, TYPE_CHIPS, VIEW_ES, type Intake, type Keyframe } from "./types";
import { zoneFromDiagram, zoneFromTap, zoneLabel, type TapZone } from "./zonemap";
import { Alert, GlassSelect, Icon, toast } from "../ui/glass";
import { useCapture, type CapturedFile } from "../capture/CaptureProvider";
import { rememberKind, useLeaveGuard, useNextBlock } from "../flow";
import "./l5.css";

/** Step 5 (L5 part): confirm the damage list in < 90 s.
 *  - Tap a keyframe (sector strip) or the diagram → part + side auto-filled → pick the type.
 *  - Evidence: a photo per damage, or one video showing all the damage in a single take.
 *    The flow's "next" arrow and "Hoja de entrada" stay blocked while a live damage has neither;
 *    a "Foto" button on each such row fixes it in place.
 *  - Per item: Confirmado / Pendiente / Descartar, "Unir" (same incident, group_id).
 *  - Hoja de entrada: server renders RODI's sheet from the reviewed intake.
 *  Routes: /l5/:element (demo, files from out/l5, local only) and /i/:id/revision (DB: AI proposals
 *  from the walk-around job; every edit is stored on the server as it happens: added damages POSTed,
 *  edits PATCHed, the damage video PATCHed on the inspection, see sync.ts). The device draft is the
 *  offline fallback: when a call fails the notice says so, and the draft is re-sent on the next
 *  open (and by finalize). */
export function DamageReview() {
  const { element, id } = useParams();
  const [state, dispatch] = useReducer(
    (s: Intake | null, a: Action) => (a.kind === "reset" ? a.intake : s ? reduce(s, a) : s),
    null,
  );
  const [error, setError] = useState<string | null>(null);
  const [adding, setAdding] = useState<{ zone: TapZone; t: number; kf?: Keyframe; tap?: { x: number; y: number } } | null>(null);
  const [mergeFrom, setMergeFrom] = useState<number | null>(null);
  const [selected, setSelected] = useState<number | null>(null);
  const [apiNote, setApiNote] = useState<string | null>(null);
  // Instruction prompt shown once when the review opens; the screen itself carries no prose.
  const [intro, setIntro] = useState(true);
  const started = useRef(performance.now());
  const [now, setNow] = useState(0);
  const cap = useCapture();
  const [videoBusy, setVideoBusy] = useState(false);
  const [checkout, setCheckout] = useState(false); // a check-out's review (DB inspections)
  // Latest review state (acts compute the next state from it to know what to send) and the
  // damages whose POST is on its way (not sent twice).
  const latest = useRef<Intake | null>(null);
  const posting = useRef(new Set<number>());

  /** Sends what changed from prev to next (DB inspections only). Resolves false when a call
   *  failed: the inspection is marked unsynced and the notice shown; the draft keeps the edits. */
  const push = async (prev: Intake, next: Intake): Promise<boolean> => {
    if (!id) return true;
    const fail = (e: Error) => {
      unsynced.mark(id);
      setApiNote(`Cambios guardados solo en este dispositivo (${e.message}).`);
      return false;
    };
    const results = await Promise.all(syncOps(prev, next, posting.current).map(async (o) => {
      try {
        if (o.op === "patch") await api.patchDamage(id, o.damageId, o.patch);
        else if (o.op === "video") await api.setDamageVideo(id, o.video ?? null);
        else {
          posting.current.add(o.n);
          try {
            // Idempotent by client_id: a retry of a POST already stored returns that row.
            const stored = await api.addDamage(id, o.damage);
            const got: Action = { kind: "stored", n: o.n, id: stored.id!, client_id: o.damage.client_id };
            dispatch(got);
            // The review may be gone by now (flow arrow, tab bar): put the id in the saved draft
            // too, so it never holds this damage id-less once the server has it.
            const saved = got.client_id ? draft.load(id) : null;
            if (saved) draft.save(reduce(saved, got));
            // Edited while the POST was on its way: send the difference too.
            const now = latest.current?.damages.find((d) => (o.damage.client_id ? d.client_id === o.damage.client_id : d.n === o.n));
            if (latest.current && now) {
              latest.current = reduce(latest.current, got);
              const later = syncOps({ ...next, damages: [{ ...o.damage, id: stored.id }] },
                { ...next, damages: [{ ...now, id: stored.id }] }).filter((x) => x.op === "patch");
              for (const x of later) if (x.op === "patch") await api.patchDamage(id, x.damageId, x.patch);
            }
          } finally {
            posting.current.delete(o.n);
          }
        }
        return true;
      } catch (e) {
        return fail(e as Error);
      }
    }));
    return results.every(Boolean);
  };

  /** "Reintentar": push the whole device review against what the server has now. */
  const resync = async () => {
    if (!id || !latest.current) return;
    setApiNote(null);
    try {
      const server = serverIntake(id, await api.getInspection(id));
      if (await push(server, latest.current)) unsynced.clear(id);
    } catch (e) {
      setApiNote(`Cambios guardados solo en este dispositivo (${(e as Error).message}).`);
    }
  };

  useEffect(() => {
    const t = setInterval(() => setNow(performance.now()), 1000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    started.current = performance.now();
    if (element) {
      const saved = draft.load(element);
      if (saved) dispatch({ kind: "reset", intake: saved });
      else l5api.intake(element).then((i) => dispatch({ kind: "reset", intake: i }), (e: Error) => setError(e.message));
    } else if (id) {
      // The server holds the review; the device draft only matters when it has changes the
      // server lacks (a call failed): then it is shown and pushed again.
      const saved = draft.load(id);
      api.getInspection(id).then(
        (agg) => {
          setCheckout(agg.kind === "CHECKOUT");
          rememberKind(id, agg.kind);
          const server = serverIntake(id, agg);
          const local = draftToSend(id, saved);
          if (!local) {
            latest.current = server;
            dispatch({ kind: "reset", intake: server });
            return;
          }
          // The unsynced draft is reconciled with the server before it is pushed again: a
          // re-analysis (another walk-around) replaced the pending proposals and the keyframes,
          // so stale ids are dropped (never resurrected), server rows the draft lacks are added,
          // the walk comes from the latest analysis, and id-less (not yet stored) damages stay.
          const analysed = agg.reports?.ANALYSIS as Intake | undefined;
          const merged = reconcile({ ...local, vehicle: { ...local.vehicle, plate: agg.plate } }, agg.damages, analysed);
          latest.current = merged;
          dispatch({ kind: "reset", intake: merged });
          void push(server, merged).then((ok) => ok && unsynced.clear(id));
        },
        (e: Error) => (saved ? dispatch({ kind: "reset", intake: saved }) : setError(e.message)),
      );
    }
  }, [element, id]);

  useEffect(() => {
    latest.current = state;
    if (state && (element || id)) draft.save(state);
  }, [state, element, id]);

  const c = useMemo(() => (state ? counts(state) : null), [state]);
  const missing = useMemo(() => (state ? missingEvidence(state) : []), [state]);
  const [photoBusy, setPhotoBusy] = useState<number | null>(null);
  const block = videoBusy
    ? "Subiendo el vídeo de los daños…"
    : missing.length
      ? `Falta foto o vídeo ${missing.length === 1 ? "del daño" : "de los daños"} ${missing.join(", ")}. ` +
        "Añade una foto a cada daño o graba un vídeo con todos los daños."
      : null;
  useNextBlock(block);
  useLeaveGuard(videoBusy ? "Se está subiendo el vídeo de los daños. ¿Salir igualmente?" : null);
  if (error) return <section className="l5 glass card"><Alert type="danger" title="No se pudo cargar">{error}</Alert><Link className="btn btn--lg btn--block" to="/l5">Vídeos procesados</Link></section>;
  if (!state || !c) return <section className="l5 glass card row"><span className="spinner" /> Cargando…</section>;

  const act = (a: Action) => {
    // The reducer is pure: compute the next state here too, to send exactly what changed.
    const prev = latest.current ?? state;
    const next = reduce(prev, a);
    latest.current = next;
    dispatch(a);
    if (id) void push(prev, next);
  };
  const url = (p: string) => l5api.fileURL(p);
  const keyframes = state.walk.keyframes ?? [];
  const sectors = state.walk.sectors ?? [];
  const elapsed = Math.max(0, Math.round((now - started.current) / 1000));

  const openSheet = async () => {
    if (block) {
      toast(block, { type: "warning" });
      return;
    }
    try {
      const withTime: Intake = { ...state, notes: [...(state.notes ?? []), `Revisión en recepción: ${elapsed} s.`] };
      window.open(await l5api.sheetURL(withTime), "_blank");
    } catch (e) {
      setError((e as Error).message);
    }
  };
  const exportJSON = async () => {
    const fin = await l5api.finalize(state).catch(() => state);
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([JSON.stringify(fin, null, 2)], { type: "application/json" }));
    a.download = `${state.element}.reviewed.json`;
    a.click();
  };

  // The busy flag goes up only once a file is in hand: a cancelled camera or picker must
  // never leave the buttons disabled or the sheet blocked.
  const attachVideo = async (get: () => Promise<CapturedFile | null>) => {
    const f = await get().catch((e: Error) => (setApiNote(e.message), null));
    if (!f) return;
    setVideoBusy(true);
    try {
      const media_url = id ? (await api.uploadMedia(id, f, { kind: "DAMAGE" })).url : URL.createObjectURL(f.blob);
      act({ kind: "video", video: { media_url, name: f.name } });
    } catch (e) {
      setApiNote((e as Error).message);
    } finally {
      setVideoBusy(false);
    }
  };

  // Per-damage fix for "sin foto ni vídeo": one photo straight from the camera.
  const attachPhoto = async (n: number) => {
    const f = await cap.systemCamera("photo").catch((e: Error) => (setApiNote(e.message), null));
    if (!f) return;
    setPhotoBusy(n);
    try {
      const media_url = id ? (await api.uploadMedia(id, f, { kind: "DAMAGE" })).url : URL.createObjectURL(f.blob);
      act({ kind: "media", n, media_url });
    } catch (e) {
      setApiNote((e as Error).message);
    } finally {
      setPhotoBusy(null);
    }
  };

  return (
    <section className="l5">
      {apiNote && (
        <Alert type="warning">
          {apiNote}
          {id && <> <button className="btn btn--sm btn--plain" onClick={resync}>Reintentar</button></>}
        </Alert>
      )}

      {keyframes.length > 0 && (
        <div className="glass card card--sm strip-card">
        <SectorStrip keyframes={keyframes} sectors={sectors} damages={state.damages} url={url}
          onTap={(kf, x, y) => setAdding({ zone: zoneFromTap(kf.view, x, y), t: kf.t_s, kf, tap: { x, y } })} />
        </div>
      )}

      <div className="glass card card--sm diagram-card">
        <CarDiagram damages={state.damages} selected={selected} onSelect={setSelected}
          onTap={(x, y) => setAdding({ zone: zoneFromDiagram(x, y), t: 0 })} />
      </div>

      <div className="glass card card--sm damage-video">
        {state.damage_video ? (
          <div className="media-attached glass-inset">
            <Icon name="video" />
            <a className="grow small" href={state.damage_video.media_url} target="_blank" rel="noreferrer">Vídeo de todos los daños</a>
            <span className="ok"><Icon name="check" /></span>
            <button className="btn btn--sm btn--plain" onClick={() => act({ kind: "video", video: null })}>Quitar</button>
          </div>
        ) : (
          <div className="video-pick">
            <button className={`btn btn--lg ${videoBusy ? "is-loading" : ""}`} disabled={videoBusy} onClick={() => attachVideo(() => cap.systemCamera("video"))}>
              <Icon name="video" /> Vídeo de todos los daños
            </button>
            <button className="btn btn--lg btn--icon" aria-label="Subir vídeo" title="Subir vídeo" disabled={videoBusy}
              onClick={() => attachVideo(async () => (await cap.pickFiles("video/*", false))[0] ?? null)}>
              <Icon name="upload" />
            </button>
          </div>
        )}
      </div>

      <ol className="dmg-list">
        {state.damages.map((d) => (
          <li key={d.n} className={`dmg glass-inset ${d.status.toLowerCase()} ${selected === d.n ? "sel" : ""}`} onClick={() => setSelected(d.n)}>
            <span className="num">{d.n}</span>
            <div>
              <div className="zone">
                {d.zone_label_es || zoneLabel(d.part, d.side, d.position ?? "")}
                <span className={`badge ${STATUS_BADGE[d.status][1]}`}>{STATUS_BADGE[d.status][0]}</span>
                {d.group_id && <span className="group-tag">mismo golpe {d.group_id}</span>}
                {missing.includes(d.n) && <span className="badge badge--warning">sin foto ni vídeo</span>}
              </div>
              <div className="meta">
                {TYPE_CHIPS.find((t) => t.type === d.type)?.es ?? d.type} · {d.source === "AI" ? `propuesta (${Math.round(d.confidence * 100)} %)` : "añadido"} · {d.t_start_s.toFixed(0)} s
                {d.evidence?.overview_path && <> · <a href={url(d.evidence.overview_path)} target="_blank" rel="noreferrer">fotograma</a></>}
                {d.evidence?.media_url && <> · <a href={d.evidence.media_url} target="_blank" rel="noreferrer" onClick={(e) => e.stopPropagation()}>foto</a></>}
              </div>
            </div>
            <div className="acts">
              {missing.includes(d.n) && (
                <button className={`btn btn--sm btn--accent ${photoBusy === d.n ? "is-loading" : ""}`} disabled={photoBusy !== null}
                  onClick={(e) => { e.stopPropagation(); attachPhoto(d.n); }}>
                  <Icon name="camera" /> Foto
                </button>
              )}
              {([["CONFIRMED", "Confirmado", "conf"], ["PENDING", "Pendiente", "pend"], ["REJECTED", "Descartar", "rej"]] as Array<[DamageStatus, string, string]>).map(([st, es, cls]) => (
                <button key={st} className={`btn btn--sm ${cls} ${d.status === st ? "on" : ""}`} aria-pressed={d.status === st} onClick={(e) => { e.stopPropagation(); act({ kind: "status", n: d.n, status: st }); }}>{es}</button>
              ))}
              {mergeFrom === null ? (
                <button className="btn btn--sm btn--plain" onClick={(e) => { e.stopPropagation(); setMergeFrom(d.n); }}>Unir…</button>
              ) : mergeFrom === d.n ? (
                <button className="btn btn--sm btn--plain" onClick={(e) => { e.stopPropagation(); setMergeFrom(null); }}>Cancelar unir</button>
              ) : (
                <button className="btn btn--sm btn--plain btn--accent" onClick={(e) => { e.stopPropagation(); act({ kind: "merge", src: mergeFrom, dst: d.n }); setMergeFrom(null); }}>Unir {mergeFrom} aquí</button>
              )}
              {d.group_id && <button className="btn btn--sm btn--plain" onClick={(e) => { e.stopPropagation(); act({ kind: "unmerge", n: d.n }); }}>Separar</button>}
            </div>
          </li>
        ))}
      </ol>

      <div className="footer-acts glass glass--float">
        <button className="btn btn--filled btn--lg" onClick={openSheet}>Hoja de entrada</button>
        <button className="btn btn--lg" onClick={exportJSON}>Exportar JSON</button>
        {element && (
          <button className="btn btn--lg btn--plain" onClick={() => { draft.clear(element); l5api.intake(element).then((i) => dispatch({ kind: "reset", intake: i })); }}>
            Reiniciar
          </button>
        )}
        {/* A check-out compares with its own check-in; elsewhere the demo picks two videos. */}
        <Link className="btn btn--lg btn--plain" to={id && checkout ? `/i/${id}/comparar` : "/l5/comparar"}>Entrada vs salida</Link>
      </div>

      {intro && !adding && (
        <div className="sheet-modal glass glass--thick glass--float" role="dialog" aria-label="Instrucciones">
          <p className="mb-0"><b>Toca el punto en el diagrama y rellena los datos</b></p>
          <button className="btn btn--filled btn--lg btn--block" onClick={() => setIntro(false)} autoFocus>Entendido</button>
        </div>
      )}

      {adding && (
        <AddSheet
          initial={adding.zone}
          where={adding.kf ? `${VIEW_ES[adding.kf.view]} · ${adding.t.toFixed(1)} s` : "diagrama"}
          covered={!!state.damage_video || !!adding.kf}
          onCancel={() => { setAdding(null); setIntro(false); }}
          onAdd={async (zone, type, file) => {
            // A photo is required unless the damage video or the tapped keyframe covers it. Inspections upload it;
            // the /l5 demo has no inspection, so it stays a local blob URL.
            const media_url = !file ? undefined : id ? (await api.uploadMedia(id, file, { kind: "DAMAGE" })).url : URL.createObjectURL(file.blob);
            act({ kind: "add", zone, type, t: adding.t, kf: adding.kf, tap: adding.tap, media_url, client_id: newClientId() });
            setAdding(null);
            setIntro(false);
          }}
        />
      )}
    </section>
  );
}

/** Status is never shown by colour alone: pending = amber, confirmed = red, rejected = neutral. */
const STATUS_BADGE: Record<DamageStatus, [string, string]> = {
  PENDING: ["Pendiente", "badge--warning"],
  CONFIRMED: ["Confirmado", "badge--danger"],
  REJECTED: ["Descartado", ""],
};

/** Bottom sheet: zone pre-filled from the tap; pick a type and attach a photo, then add.
 *  The photo is optional when a video of all the damage or the tapped keyframe covers it. */
function AddSheet({ initial, where, covered, onAdd, onCancel }: {
  initial: TapZone;
  where: string;
  /** A damage video or the tapped keyframe already counts as evidence, so the photo is optional. */
  covered: boolean;
  onAdd: (z: TapZone, t: DamageType, media: CapturedFile | null) => Promise<void>;
  onCancel: () => void;
}) {
  const cap = useCapture();
  const [zone, setZone] = useState(initial);
  const [type, setType] = useState<DamageType | null>(null);
  const [media, setMedia] = useState<CapturedFile | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const sided = zones.parts.find((p) => p.part === zone.part)?.sided ?? true;
  const preview = useMemo(() => (media ? URL.createObjectURL(media.blob) : null), [media]);
  useEffect(() => () => { if (preview) URL.revokeObjectURL(preview); }, [preview]);

  const take = async (get: () => Promise<CapturedFile | null>) => {
    setErr(null);
    try {
      const f = await get();
      if (f) setMedia(f);
    } catch (e) {
      setErr((e as Error).message);
    }
  };
  const add = async () => {
    if (!type || (!media && !covered)) return;
    setBusy(true);
    setErr(null);
    try {
      await onAdd(zone, type, media);
    } catch (e) {
      setErr((e as Error).message);
      setBusy(false);
    }
  };

  return (
    <div className="sheet-modal glass glass--thick glass--float" role="dialog" aria-label="Añadir daño">
      <div className="bar">
        <strong>{zoneLabel(zone.part, zone.side, zone.position)}</strong>
        <span className="muted">{where}</span>
      </div>
      <GlassSelect label="Pieza" value={zone.part} onChange={(part) => setZone({ ...zone, part, position: "" })}
        options={zones.parts.map((p) => ({ value: p.part, label: p.label_es }))} />
      <div className="sides">
        {(["LEFT", "CENTER", "RIGHT"] as Side[]).filter((s) => sided || s === "CENTER" || s === zone.side).map((s) => (
          <button key={s} className="chip" aria-pressed={zone.side === s} onClick={() => setZone({ ...zone, side: s })}>{SIDE_ES[s]}</button>
        ))}
      </div>
      <GlassSelect<DamageType | "">
        label="Tipo de daño" value={type ?? ""} placeholder="Tipo de daño" onChange={(t) => setType(t || null)}
        options={TYPE_CHIPS.map((c) => ({ value: c.type, label: c.es }))} />
      <div className="media-pick">
        <button className={`btn ${media || covered ? "" : "btn--accent"}`} onClick={() => take(() => cap.systemCamera("photo"))} disabled={busy}>
          <Icon name="camera" /> Foto
        </button>
        <button className="btn" onClick={() => take(async () => (await cap.pickFiles("image/*", false))[0] ?? null)} disabled={busy}>
          <Icon name="upload" /> Subir
        </button>
      </div>
      {media && (
        <div className="media-attached glass-inset">
          {preview && <img src={preview} alt="" />}
          <span className="grow small">{media.name}</span>
          <span className="ok"><Icon name="check" /></span>
        </div>
      )}
      {err && <Alert type="danger">{err}</Alert>}
      <button className={`btn btn--filled btn--lg btn--block ${busy ? "is-loading" : ""}`} onClick={add} disabled={!type || (!media && !covered) || busy}>
        {!media && !covered ? "Añade una foto" : !type ? "Elige el tipo de daño" : "Añadir daño"}
      </button>
      <button className="btn btn--plain btn--block" onClick={onCancel} disabled={busy}>Cancelar</button>
    </div>
  );
}
