import { useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { WheelPos } from "../api/types";
import { useCapture, type CapturedFile, type PreviewHandle } from "../capture/CaptureProvider";
import { Alert, Icon, Segmented, Stepper, toast } from "../ui/glass";
import { markDone } from "./WheelMap";
import { SourcePrompt } from "../capture/SourcePrompt";

/**
 * Step 3 (x4): L3 tread capture, merged (docs/03-levels/L3/REVIEW.md).
 * Three reference objects, one screen; the worker's router detects which one is in each
 * photo, so a wrong toggle never mislabels a reading. The default order is the venue
 * bake-off result (VITE_L3_ORDER, e.g. "stick,coin,card"; reviewer default below).
 *  - Pal (A2 depth stick): strip on the groove floor, leaning on the wall on your side;
 *    phone 8-15 deg above the tread, 20-30 cm. One photo per groove. Works on mounted wheels.
 *  - Moneda (B, EUR 1): coin edge-first to the groove floor, tipped against the wall on your
 *    side; phone 5-20 deg above the tread, 10-20 cm, coin >= 1/4 of the frame width.
 *    The phone's gravity is written into the JPEG (COM segment) for the lean correction.
 *  - Tarjeta (A1 profile card): card on the crest (rigid 90 deg block), white sheet behind,
 *    phone at the height of the magenta line, crosshair ON the groove. Loose tyres only.
 * Every photo is uploaded with its zone_hint (INNER/CENTER/OUTER); Go assigns zones,
 * calibrates and computes the traffic light. If nothing is measured the result is null +
 * MANUAL_ENTRY_REQUIRED and the manual panel below is the way out (never a made-up number).
 */
type Zone = "INNER" | "CENTER" | "OUTER";
type Method = "stick" | "coin" | "card";
const ZONES: Zone[] = ["INNER", "CENTER", "OUTER"];
const LABEL: Record<Zone, string> = { INNER: "interior", CENTER: "centro", OUTER: "exterior" };
const NAME: Record<Method, string> = { stick: "Pal", coin: "Moneda 1 €", card: "Tarjeta" };

function methodOrder(): Method[] {
  const env = (import.meta.env.VITE_L3_ORDER as string | undefined) ?? "stick,coin,card";
  const all: Method[] = ["stick", "coin", "card"];
  const out = env.split(",").map((s) => s.trim()).filter((s): s is Method => (all as string[]).includes(s));
  return [...out, ...all.filter((m) => !out.includes(m))];
}

interface Guide {
  steps: string[];
  /** acceptable look-down angle of the camera, degrees (0 = level, + = looking down) */
  elev: [number, number];
  passes: number; // 2 = optional second pass (card: against wear bars)
}
const GUIDE: Record<Method, Guide> = {
  stick: {
    steps: [
      "Mete el pal hasta el fondo del surco, cara impresa hacia ti.",
      "Apóyalo en la pared del surco de tu lado. Lejos de las marcas ▲TWI.",
      "Móvil a 20–30 cm, un poco por encima de la banda (barra verde).",
    ],
    elev: [8, 15],
    passes: 1,
  },
  coin: {
    steps: [
      "Moneda de 1 € de canto hasta el fondo del surco. Lejos de las marcas ▲TWI.",
      "Inclínala hacia ti: apoyada en la pared del surco de tu lado.",
      "Móvil a 10–20 cm, la moneda llena el círculo, barra verde.",
    ],
    elev: [5, 20],
    passes: 1,
  },
  card: {
    steps: [
      "Hoja blanca detrás de la rueda. Tarjeta de pie sobre la banda, flecha hacia EXTERIOR (DOT).",
      "Móvil a la altura de la línea magenta, a unos 30 cm, recto (barra verde).",
      "Cruz verde SOBRE el surco que toca. 2ª vuelta opcional: gira la rueda 1/8.",
    ],
    elev: [-3, 3],
    passes: 2,
  },
};

/** Gravity in camera coordinates (x right, y down, z forward) from DeviceMotion, portrait.
 *  Android: accelerationIncludingGravity points UP at rest; iOS reports the opposite sign. */
function useGravity(): [number[] | null, () => Promise<void>] {
  const [g, setG] = useState<number[] | null>(null);
  const [on, setOn] = useState(false);
  useEffect(() => {
    if (!on) return;
    const ios = /iPad|iPhone|iPod/.test(navigator.userAgent);
    const h = (e: DeviceMotionEvent) => {
      const a = e.accelerationIncludingGravity;
      if (!a || a.x == null || a.y == null || a.z == null) return;
      const s = ios ? -1 : 1;
      const v = [-a.x * s, a.y * s, a.z * s];
      const n = Math.hypot(v[0], v[1], v[2]) || 1;
      setG(v.map((c) => c / n));
    };
    window.addEventListener("devicemotion", h);
    return () => window.removeEventListener("devicemotion", h);
  }, [on]);
  async function enable() {
    const DM = DeviceMotionEvent as unknown as { requestPermission?: () => Promise<string> };
    if (typeof DM.requestPermission === "function") await DM.requestPermission().catch(() => "denied");
    setOn(true);
  }
  return [g, enable];
}

/** Camera look-down angle (deg): + when the phone looks down at the tread. */
const lookDown = (g: number[] | null) => (g ? (Math.asin(Math.max(-1, Math.min(1, g[2]))) * 180) / Math.PI : null);

/** Writes {"rodi":1, gravity_cam, tread_plane} into a JPEG COM segment right after SOI. */
async function withCapture(f: CapturedFile, g: number[] | null): Promise<CapturedFile> {
  if (!g || !/jpe?g/i.test(f.mime)) return f;
  const buf = new Uint8Array(await f.blob.arrayBuffer());
  if (buf[0] !== 0xff || buf[1] !== 0xd8) return f;
  const payload = new TextEncoder().encode(JSON.stringify({ rodi: 1, gravity_cam: g, tread_plane: "top" }));
  const len = payload.length + 2;
  const seg = new Uint8Array([0xff, 0xfe, len >> 8, len & 0xff]);
  return { ...f, blob: new Blob([buf.slice(0, 2), seg, payload, buf.slice(2)], { type: f.mime }) };
}

type Shot = { zone: Zone; pass: number; ok: boolean; err?: string };
interface Saved { method: Method; shots: Shot[]; manual: Record<Zone, number> }
/** Per-wheel progress on this device, so the flow arrows never restart a wheel. */
const savedKey = (id: string, pos: string) => `rodi:tread:${id}:${pos}`;
function readSaved(id: string, pos: string): Saved | null {
  try {
    const v = JSON.parse(localStorage.getItem(savedKey(id, pos)) ?? "null") as Saved | null;
    return v && Array.isArray(v.shots) && v.method in NAME ? v : null;
  } catch {
    return null;
  }
}

/** One fresh instance per wheel, so state never leaks from one wheel to the next. */
export function TreadCapture() {
  const { id = "", pos = "FL" } = useParams();
  return <TreadWheel key={`${id}:${pos}`} id={id} pos={pos} />;
}

function TreadWheel({ id, pos }: { id: string; pos: string }) {
  const cap = useCapture();
  const video = useRef<HTMLVideoElement>(null);
  const order = methodOrder();
  const [saved] = useState(() => readSaved(id, pos));
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [method, setMethod] = useState<Method>(saved?.method ?? order[0]);
  // Failed uploads are not restored: they only matter while the alert is on screen.
  const [shots, setShots] = useState<Shot[]>(() => saved?.shots.filter((x) => x.ok) ?? []);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [manual, setManual] = useState<Record<Zone, number>>(saved?.manual ?? { INNER: 5, CENTER: 5, OUTER: 5 });
  const [gravity, enableGravity] = useGravity();
  useEffect(() => {
    try { localStorage.setItem(savedKey(id, pos), JSON.stringify({ method, shots, manual } satisfies Saved)); } catch { /* private mode */ }
  }, [id, pos, method, shots, manual]);

  const guide = GUIDE[method];
  const plan: { zone: Zone; pass: number }[] = [];
  for (let p = 1; p <= guide.passes; p++) ZONES.forEach((z) => plan.push({ zone: z, pass: p }));
  const next = plan[shots.filter((s) => s.ok).length];
  const elev = lookDown(gravity);
  const levelOK = elev != null && elev >= guide.elev[0] && elev <= guide.elev[1];
  const fallback = order.filter((m) => m !== method && !(pos.startsWith("R") && m === "card"))[0];
  // Camera only opens once the receptionist picks it in the source prompt.
  const [camera, setCamera] = useState(false);
  const live = camera && !!next;

  useEffect(() => {
    if (!live || !video.current) return;
    let cancelled = false;
    let h: PreviewHandle | null = null;
    cap.startPreview(video.current).then((p) => {
      // Switched to files or left while the camera was starting: release it at once.
      if (cancelled) return p.stop();
      h = p;
      setPreview(p);
    }, (e: Error) => !cancelled && setErr(e.message));
    return () => {
      cancelled = true;
      h?.stop();
      setPreview(null);
    };
  }, [cap, live]);

  // Bumped on every method change: uploads that finish later belong to the old
  // reference method and must not be counted as shots of the new one.
  const epoch = useRef(0);

  /** Existing photos fill the remaining zones in the order they were picked (interior, centro, exterior). */
  async function uploadFiles() {
    const todo = plan.slice(shots.filter((s) => s.ok).length);
    const files = (await cap.pickFiles("image/*", true)).slice(0, todo.length);
    if (!files.length) return;
    const mine = epoch.current;
    setBusy(true);
    try {
      for (const [k, f] of files.entries()) {
        const step = todo[k];
        f.name = `${pos}_${method}_p${step.pass}_${step.zone.toLowerCase()}_${f.name}`;
        try {
          await api.uploadMedia(id, f, { kind: "TREAD", wheel_pos: pos as WheelPos, zone_hint: step.zone });
          if (epoch.current !== mine) return;
          setShots((s) => [...s, { ...step, ok: true }]);
        } catch (e) {
          if (epoch.current === mine) setShots((s) => [...s, { ...step, ok: false, err: (e as Error).message }]);
          return;
        }
      }
    } finally {
      setBusy(false);
    }
  }

  function pick(m: Method) {
    epoch.current++;
    setMethod(m);
    setShots([]);
    void enableGravity();
  }

  async function shoot() {
    if (!preview || !next) return;
    const mine = epoch.current;
    setBusy(true);
    try {
      let f = await cap.takePhoto(preview);
      f = await withCapture(f, gravity);
      f.name = `${pos}_${method}_p${next.pass}_${next.zone.toLowerCase()}.jpg`;
      await api.uploadMedia(id, f, { kind: "TREAD", wheel_pos: pos as WheelPos, zone_hint: next.zone });
      if (epoch.current === mine) setShots((s) => [...s, { ...next, ok: true }]);
    } catch (e) {
      if (epoch.current === mine) setShots((s) => [...s, { ...next, ok: false, err: (e as Error).message }]);
    } finally {
      setBusy(false);
    }
  }

  async function saveManual() {
    const res = await fetch(`/api/v1/inspections/${id}/tread/${pos}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ inner_mm: manual.INNER, center_mm: manual.CENTER, outer_mm: manual.OUTER, source: "MANUAL" }),
    });
    setErr(res.ok ? null : `manual: HTTP ${res.status}`);
    return res.ok;
  }

  // the elevation bar: -10..30 deg look-down mapped to the bar, green band = this method's window
  const bar = (d: number) => Math.max(0, Math.min(100, ((d + 10) / 40) * 100));
  const WHEEL_ES: Record<string, string> = { FL: "delantera izquierda", FR: "delantera derecha", RL: "trasera izquierda", RR: "trasera derecha" };
  const shotOf = (z: Zone) => [...shots].reverse().find((s) => s.zone === z && s.pass === 1);
  const done = !next;
  useEffect(() => {
    if (done && shots.some((s) => s.ok)) markDone(id, pos as WheelPos, "TREAD");
  }, [done, shots, id, pos]);

  return (
    <section className="tread-capture">
      <div className="page-head">
        <span className="eyebrow">Banda de rodadura · {pos}</span>
        <h2>Rueda {WHEEL_ES[pos] ?? pos}</h2>
      </div>

      <Segmented
        label="Referencia"
        options={order.map((m) => ({ value: m, label: NAME[m] }))}
        value={method}
        onChange={pick}
      />

      <ol className="guide glass card card--sm">
        {guide.steps.map((s) => (
          <li key={s}>{s}</li>
        ))}
      </ol>

      {next && !camera ? (
        <SourcePrompt
          what="las fotos de la banda"
          filesLabel="Subir fotos"
          filesHint="Una por surco, en orden: interior, centro, exterior"
          busy={busy}
          onCamera={() => { setCamera(true); void enableGravity(); }}
          onFiles={uploadFiles}
        />
      ) : (
      <div className="capture-stage">
        <video ref={video} muted autoPlay playsInline />
        <svg className="overlay" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          {method === "card" && (
            <>
              <line x1="50" y1="30" x2="50" y2="90" className="ov-guide" strokeWidth="0.5" />
              <line x1="10" y1="62" x2="90" y2="62" className="ov-line" strokeWidth="0.5" strokeDasharray="2 1" />
              <circle cx="50" cy="62" r="3" className="ov-guide" strokeWidth="0.5" />
            </>
          )}
          {method === "coin" && <ellipse cx="50" cy="50" rx="14" ry="14" className="ov-coin" strokeWidth="0.7" />}
          {method === "stick" && <rect x="42" y="25" width="16" height="50" rx="1.5" className="ov-guide" strokeWidth="0.5" />}
        </svg>
        <div className="levelbar" aria-label="nivel">
          <div className="band" style={{ top: `${bar(guide.elev[0])}%`, height: `${bar(guide.elev[1]) - bar(guide.elev[0])}%` }} />
          {elev != null && <div className={`needle ${levelOK ? "is-ok" : ""}`} style={{ top: `${bar(elev)}%` }} />}
        </div>
        <div className="capture-top">
          {next ? (
            <span className="pill-clear">
              Surco {LABEL[next.zone]}{next.pass === 2 ? " · 2ª vuelta (opcional)" : ""}
            </span>
          ) : (
            <span className="pill-clear"><Icon name="check" /> Fotos completas</span>
          )}
          {elev != null && !levelOK && next && <span className="pill-clear is-warn"><Icon name="warn" /> Ajusta el ángulo</span>}
          {elev == null && (
            <button className="btn btn--clear level-on" onClick={() => void enableGravity()}>Activar nivel</button>
          )}
        </div>
        <div className="capture-controls">
          {next && (
            <button
              className={`shutter ${elev != null && !levelOK ? "shutter--warn" : ""} ${busy ? "is-busy" : ""}`}
              disabled={busy || !preview}
              onClick={shoot}
              aria-label={`Foto surco ${LABEL[next.zone]}`}
            />
          )}
        </div>
      </div>
      )}
      {next && camera && (
        <button className="btn btn--plain btn--sm btn--block" onClick={() => setCamera(false)}>
          <Icon name="upload" /> Subir archivos en su lugar
        </button>
      )}

      <ul className="zone-track">
        {ZONES.map((z) => {
          const s = shotOf(z);
          const isNext = next?.zone === z && next.pass === 1;
          return (
            <li key={z} className={`glass-inset ${isNext ? "is-next" : ""} ${s ? (s.ok ? "is-ok" : "is-err") : ""}`}>
              <b>{LABEL[z]}</b>
              {s ? (s.ok ? "subida" : "error") : isNext ? "siguiente" : "pendiente"}
            </li>
          );
        })}
      </ul>
      {shots.filter((s) => !s.ok).slice(-1).map((s, i) => (
        <Alert key={i} type="danger" title={`Surco ${LABEL[s.zone]}: no se pudo subir`}>{s.err}</Alert>
      ))}

      {done && (
        <Alert type="success" title="Fotos completas">
          Medida en curso. Puedes seguir con la siguiente rueda.{" "}
          <button className="btn btn--plain btn--sm btn--accent" onClick={() => { setShots([]); setCamera(false); }}>Repetir fotos</button>
        </Alert>
      )}
      {fallback && !done && (
        <p className="row small muted mb-0 fallback-hint">
          ¿No detecta la referencia?
          <button className="btn btn--plain btn--accent" disabled={busy} onClick={() => pick(fallback)}>Probar con {NAME[fallback]}</button>
        </p>
      )}
      {err && <Alert type="danger">{err}</Alert>}

      <details className="manual glass card">
        <summary>Introducir a mano (profundímetro)</summary>
        <div className="manual-body">
          {ZONES.map((z) => (
            <div className="manual-row" key={z}>
              <span className="label">{LABEL[z]}</span>
              <Stepper label={LABEL[z]} value={manual[z]} onChange={(v) => setManual((m) => ({ ...m, [z]: v }))} format={(v) => `${v.toFixed(1).replace(".", ",")} mm`} />
            </div>
          ))}
          <button
            className="btn btn--prominent btn--lg btn--block"
            onClick={async () => {
              if (!(await saveManual().catch(() => false))) return;
              markDone(id, pos as WheelPos, "TREAD");
              toast("Medida manual guardada", { type: "success" });
            }}
          >
            Guardar medida manual
          </button>
        </div>
      </details>

      <Link className={`btn btn--lg btn--block ${done ? "btn--filled" : ""}`} to={`/i/${id}/ruedas`}>
        {done ? "Siguiente rueda" : "Volver a ruedas"} <Icon name="chevron" />
      </Link>
    </section>
  );
}
