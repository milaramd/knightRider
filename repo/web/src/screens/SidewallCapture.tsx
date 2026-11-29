import { useEffect, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, subscribe } from "../api/client";
import type { TyreResult, WheelPos } from "../api/types";
import { useCapture, type CapturedFile, type PreviewHandle } from "../capture/CaptureProvider";
import { assessQuality } from "../capture/quality";
import { SourcePrompt } from "../capture/SourcePrompt";
import { getDraft, patchWheel } from "../drafts";
import { Alert, Icon } from "../ui/glass";
import { useHideTabBar } from "../ui/scrollHide";

/**
 * Step 2 (x4), L2 capture protocol (review: option A's two close-ups; a whole-wheel photo also
 * works, the worker unwraps it automatically — option B — and the VLM fallback, option C, is used
 * only when RODI_USE_CLOUD=1 and a field stays amber):
 *   shot 1 "MEDIDA": size string inside the guide box (e.g. 205/55 R16 91V)
 *   shot 2 "DOT":    the DOT line / date oval (e.g. DOT XXXX XXXX 3423)
 * Phone 20–30 cm from the sidewall, torch ON, phone tilted so the light rakes the letters
 * at 30–45° (embossed black-on-black text only shows as edge shading).
 * The decoded preview paints fields below 0.5 confidence amber for a 5 s manual fix.
 */
const SHOTS = [
  { key: "size", label: "MEDIDA", hint: "Encuadra 205/55 R16 91V dentro del recuadro" },
  { key: "dot", label: "DOT", hint: "Encuadra el código DOT (4 cifras en el óvalo)" },
] as const;
/** Which shot this wheel is on, kept in the draft so the flow arrows don't restart the wheel. */
function readShot(id: string, pos: string): number {
  return Math.min(SHOTS.length, Math.max(0, Number(getDraft(id)?.wheels[pos as WheelPos]?.sidewallShot) || 0));
}
const BLUR_MIN = 60; // Laplacian variance on 320 px; TODO calibrate Saturday on real tyres
const LOW = 0.5;
const WHEEL_ES: Record<string, string> = { FL: "delantera izquierda", FR: "delantera derecha", RL: "trasera izquierda", RR: "trasera derecha" };

/** One fresh instance per wheel, so state never leaks from one wheel to the next. */
export function SidewallCapture() {
  const { id = "", pos = "FL" } = useParams();
  return <SidewallWheel key={`${id}:${pos}`} id={id} pos={pos} />;
}

function SidewallWheel({ id, pos }: { id: string; pos: string }) {
  const nav = useNavigate();
  const cap = useCapture();
  const video = useRef<HTMLVideoElement>(null);
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [torch, setTorch] = useState(false);
  const [shot, setShot] = useState(() => readShot(id, pos));
  const [warn, setWarn] = useState<string | null>(null);
  const [pending, setPending] = useState<CapturedFile | null>(null);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<TyreResult | null>(null);
  // Media id of the latest uploaded photo: until its read arrives, an earlier (partial) read is not
  // the result. A ref too, so the SSE handlers see it without re-subscribing.
  const waitMedia = useRef<string | null>(null);
  const [waiting, setWaiting] = useState(false);
  const [failed, setFailed] = useState(false);
  const [manual, setManual] = useState(() => getDraft(id)?.wheels[pos as WheelPos]?.tyreCode ?? "");
  // Camera only opens once the receptionist picks it in the source prompt.
  const [camera, setCamera] = useState(false);
  const live = camera && shot < SHOTS.length;
  useHideTabBar(live);

  useEffect(() => {
    if (!live || !video.current) return;
    let cancelled = false;
    let h: PreviewHandle | null = null;
    cap.startPreview(video.current).then(async (p) => {
      // Switched to files or left while the camera was starting: release it at once.
      if (cancelled) return p.stop();
      h = p;
      setPreview(p);
      const on = await p.setTorch(true); // raking light is the whole trick
      if (!cancelled) setTorch(on);
    }).catch((e) => !cancelled && setWarn(String(e)));
    return () => {
      cancelled = true;
      h?.stop();
      setPreview(null);
      setTorch(false);
    };
  }, [cap, live]);

  // Already read earlier (back/forward arrows): show the stored result, re-shooting stays possible.
  useEffect(() => {
    let live = true;
    api.getInspection(id).then((a) => {
      const r = a.tyres[pos as WheelPos];
      if (!live || !r) return;
      setResult((cur) => cur ?? r);
      setShot((s) => (s === 0 ? SHOTS.length : s));
    }, () => {});
    return () => { live = false; };
  }, [id, pos]);
  useEffect(() => {
    if (getDraft(id)?.wheels[pos as WheelPos]?.sidewallShot !== shot) patchWheel(id, pos as WheelPos, { sidewallShot: shot });
  }, [id, pos, shot]);
  useEffect(() => {
    if ((getDraft(id)?.wheels[pos as WheelPos]?.tyreCode ?? "") !== manual) patchWheel(id, pos as WheelPos, { tyreCode: manual || undefined });
  }, [id, pos, manual]);

  useEffect(() => {
    const done = () => {
      waitMedia.current = null;
      setWaiting(false);
    };
    return subscribe(id, {
      "tyre.decoded": (d) => {
        const r = d as TyreResult & { wheel_pos?: WheelPos; media_id?: string };
        if (r.wheel_pos !== pos) return;
        if (waitMedia.current && r.media_id !== waitMedia.current) return; // read of an older photo
        done();
        setResult(r);
      },
      // Photo read, but the stored result stays (typed by hand, or a better earlier read).
      "job.progress": (d) => {
        const p = d as { media_id?: string; kept?: boolean };
        if (!p.kept || !waitMedia.current || p.media_id !== waitMedia.current) return;
        done();
        api.getInspection(id).then((a) => setResult(a.tyres[pos as WheelPos] ?? null), () => {});
      },
      "job.failed": (d) => {
        if (!waitMedia.current || (d as { media_id?: string }).media_id !== waitMedia.current) return;
        done();
        setFailed(true);
        setWarn("No se pudo leer el flanco. Escribe el código a mano.");
      },
    });
  }, [id, pos]);

  async function upload(f: CapturedFile) {
    setBusy(true);
    try {
      const up = await api.uploadMedia(id, f, { kind: "SIDEWALL", wheel_pos: pos as WheelPos });
      waitMedia.current = up.media.id;
      setWaiting(true);
      setFailed(false);
      setPending(null);
      setWarn(null);
      setShot((s) => s + 1);
    } catch (e) {
      setWarn((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  /** Same blur gate for camera and gallery photos: below BLUR_MIN, wait for "Usar igualmente" or a retake. */
  async function gateAndUpload(f: CapturedFile) {
    f.quality = await assessQuality(f.blob);
    if ((f.quality.blurVar ?? 999) < BLUR_MIN) {
      setPending(f);
      setWarn("Foto movida o desenfocada. Repite, o usa igualmente.");
      return;
    }
    await upload(f);
  }

  async function take() {
    if (!preview) return;
    const f = await cap.takePhoto(preview);
    f.name = `${pos}-${SHOTS[shot].key}.jpg`;
    await gateAndUpload(f);
  }

  /** One existing photo per visit, so MEDIDA and DOT close-ups can come from separate picks. */
  async function pickFile() {
    const [f] = await cap.pickFiles("image/*", false);
    if (!f) return;
    setPending(null);
    setWarn(null);
    f.name = `${pos}-${SHOTS[shot].key}-${f.name}`;
    await gateAndUpload(f);
  }

  /** Stored as MANUAL; groups not typed (e.g. the DOT) keep the photo's read. Unreadable text: 422, shown. */
  async function saveManual() {
    setWarn(null);
    try {
      const r = await api.putTyre(id, pos as WheelPos, manual);
      waitMedia.current = null;
      setWaiting(false);
      setResult(r);
    } catch (e) {
      setWarn((e as Error).message);
    }
  }

  const fc = result?.fields_confidence ?? {};
  const low = (k: string) => (fc[k] ?? 0) < LOW;
  const size = result?.width_mm ? `${result.width_mm}/${result.aspect_pct} ${result.construction ?? "R"}${result.rim_in}` : "—";
  const ls = result?.load_index ? `${result.load_index}${result.speed_symbol ?? ""}` : "—";
  const dot = result?.dot_week ? `${String(result.dot_week).padStart(2, "0")}/${result.dot_year}` : "—";
  const rows = result
    ? [
        { k: "size", label: "Medida", value: size, meta: "" },
        { k: "load_speed", label: "Carga/velocidad", value: ls, meta: result.load_kg ? `${result.load_kg} kg, ${result.speed_kmh} km/h` : "" },
        { k: "dot", label: "DOT", value: dot, meta: result.age_years != null ? `${result.age_years} años` : "" },
      ]
    : [];

  return (
    <section className="sidewall-capture">
      <div className="page-head">
        <span className="eyebrow">Flanco · {pos}</span>
        <h2>Rueda {WHEEL_ES[pos] ?? pos}</h2>
      </div>
      {shot < SHOTS.length && !camera ? (
        <>
          <SourcePrompt
            what={shot === 0 ? "las fotos del flanco" : "la foto DOT"}
            filesLabel={shot === 0 ? "Subir foto" : "Añadir foto DOT"}
            filesHint={shot === 0 ? "Primero la medida (o la rueda entera); el DOT después" : "El código DOT (4 cifras en el óvalo)"}
            busy={busy}
            onCamera={() => { setPending(null); setWarn(null); setCamera(true); }}
            onFiles={pickFile}
          />
          {warn && <Alert type={pending ? "warning" : "danger"}>{warn}</Alert>}
          {pending && (
            <button className="btn btn--lg btn--block" onClick={() => upload({ ...pending, quality: { ...pending.quality, forced: true } })}>
              Usar igualmente
            </button>
          )}
          {shot > 0 ? (
            <button className="btn btn--plain btn--block" disabled={busy} onClick={() => setShot(SHOTS.length)}>
              Listo: la foto muestra la rueda entera
            </button>
          ) : (
            <button className="btn btn--plain btn--block" onClick={() => setShot(SHOTS.length)}>Saltar</button>
          )}
        </>
      ) : shot < SHOTS.length ? (
        <>
          <ol className="guide glass card card--sm">
            <li><b>{SHOTS[shot].label}</b>: {SHOTS[shot].hint}.</li>
            <li>Linterna encendida, móvil inclinado 30–45°.</li>
          </ol>
          <div className="capture-stage">
            <video ref={video} playsInline muted autoPlay />
            <svg className="overlay" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
              <rect x="8" y="38" width="84" height="24" rx="2" className="ov-guide" strokeWidth="2" strokeDasharray="8 5" vectorEffect="non-scaling-stroke" />
            </svg>
            <div className="capture-top">
              <span className="pill-clear">Foto {shot + 1} de {SHOTS.length} · {SHOTS[shot].label}</span>
              <button
                className="btn btn--clear"
                aria-pressed={torch}
                onClick={async () => setTorch(preview ? await preview.setTorch(!torch) : false)}
              >
                <Icon name="flash" /> Linterna {torch ? "ON" : "OFF"}
              </button>
            </div>
            <div className="capture-controls">
              <button
                className={`shutter ${busy ? "is-busy" : ""}`}
                disabled={busy || !preview}
                onClick={take}
                aria-label={`Foto ${SHOTS[shot].label}`}
              />
            </div>
          </div>
          {warn && <Alert type={pending ? "warning" : "danger"}>{warn}</Alert>}
          {pending && (
            <button className="btn btn--lg btn--block" onClick={() => upload({ ...pending, quality: { ...pending.quality, forced: true } })}>
              Usar igualmente
            </button>
          )}
          <button className="btn btn--plain btn--block" onClick={() => setShot(SHOTS.length)}>Saltar</button>
          <button className="btn btn--plain btn--sm btn--block" onClick={() => { setPending(null); setWarn(null); setCamera(false); }}>
            <Icon name="upload" /> Subir archivos en su lugar
          </button>
        </>
      ) : (
        <>
          {(waiting || (!result && !failed)) && (
            <div className="glass card card--sm stack" style={{ ["--gap" as string]: "var(--sp-2)" }}>
              <b>Leyendo el flanco…</b>
              <div className="progress progress--indeterminate"><span /></div>
            </div>
          )}
          {result && !waiting && (
            <ul className="list glass card card--sm sidewall-result">
              {rows.map((r) => (
                <li key={r.k} className={`list-item ${low(r.k) ? "is-low" : ""}`}>
                  <span className="grow">
                    <span className="meta">{r.label}</span>
                    <b className={`num ${low(r.k) ? "low-conf" : ""}`}>{r.value}</b>
                    {r.meta && <span className="meta">{r.meta}</span>}
                  </span>
                  {low(r.k) && <span className="badge badge--warning badge--dot">Revisar</span>}
                </li>
              ))}
            </ul>
          )}
          {result?.source?.includes("vlm") && (
            <Alert type="info">Lectura asistida por IA (Claude): revisa los campos en ámbar.</Alert>
          )}
          <form
            className="glass card card--sm field"
            onSubmit={(e) => {
              e.preventDefault();
              if (manual) void saveManual();
            }}
          >
            <label className="label" htmlFor="sw-manual">Corregir a mano</label>
            <div className="sidewall-manual">
              <input
                id="sw-manual"
                className="input input--lg"
                value={manual}
                onChange={(e) => setManual(e.target.value.toUpperCase())}
                placeholder="205/55 R16 91V DOT 3423"
                autoCapitalize="characters"
                autoComplete="off"
                autoCorrect="off"
                spellCheck={false}
                enterKeyHint="done"
              />
              <button className="btn btn--lg" type="submit" disabled={!manual}><Icon name="edit" /> Editar</button>
            </div>
          </form>
          {warn && <Alert type="danger">{warn}</Alert>}
          <button className="btn btn--filled btn--xl btn--block" onClick={() => nav(`/i/${id}/rueda/${pos}/banda`)}>
            <Icon name="check" /> Correcto
          </button>
          <button className="btn btn--plain btn--block" onClick={() => { setResult(null); setFailed(false); setShot(0); setCamera(false); }}>
            Repetir fotos
          </button>
        </>
      )}
    </section>
  );
}
