import { useEffect, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { api } from "../api/client";
import type { WheelPos } from "../api/types";
import { useCapture, type CapturedFile, type PreviewHandle } from "../capture/CaptureProvider";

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

export function TreadCapture() {
  const { id = "", pos = "FL" } = useParams();
  const cap = useCapture();
  const video = useRef<HTMLVideoElement>(null);
  const order = methodOrder();
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [method, setMethod] = useState<Method>(order[0]);
  const [shots, setShots] = useState<{ zone: Zone; pass: number; ok: boolean; err?: string }[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [manual, setManual] = useState<Record<Zone, number>>({ INNER: 5, CENTER: 5, OUTER: 5 });
  const [gravity, enableGravity] = useGravity();

  const guide = GUIDE[method];
  const plan: { zone: Zone; pass: number }[] = [];
  for (let p = 1; p <= guide.passes; p++) ZONES.forEach((z) => plan.push({ zone: z, pass: p }));
  const next = plan[shots.filter((s) => s.ok).length];
  const elev = lookDown(gravity);
  const levelOK = elev != null && elev >= guide.elev[0] && elev <= guide.elev[1];
  const fallback = order.filter((m) => m !== method && !(pos.startsWith("R") && m === "card"))[0];

  useEffect(() => {
    let h: PreviewHandle | null = null;
    if (video.current)
      cap.startPreview(video.current).then((p) => {
        h = p;
        setPreview(p);
      }, (e: Error) => setErr(e.message));
    return () => h?.stop();
  }, [cap]);

  function pick(m: Method) {
    setMethod(m);
    setShots([]);
    void enableGravity();
  }

  async function shoot() {
    if (!preview || !next) return;
    setBusy(true);
    try {
      let f = await cap.takePhoto(preview);
      f = await withCapture(f, gravity);
      f.name = `${pos}_${method}_p${next.pass}_${next.zone.toLowerCase()}.jpg`;
      await api.uploadMedia(id, f, { kind: "TREAD", wheel_pos: pos as WheelPos, zone_hint: next.zone });
      setShots((s) => [...s, { ...next, ok: true }]);
    } catch (e) {
      setShots((s) => [...s, { ...next, ok: false, err: (e as Error).message }]);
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
  }

  // the elevation bar: -10..30 deg look-down mapped to the bar, green band = this method's window
  const bar = (d: number) => Math.max(0, Math.min(100, ((d + 10) / 40) * 100));

  return (
    <section className="tread-capture">
      <h2>Banda {pos}</h2>
      <div role="group">
        {order.map((m) => (
          <button key={m} onClick={() => pick(m)} aria-pressed={method === m}>
            {NAME[m]}
          </button>
        ))}
      </div>
      <ol className="guide">
        {guide.steps.map((s) => (
          <li key={s}>{s}</li>
        ))}
      </ol>
      <div style={{ position: "relative" }}>
        <video ref={video} muted autoPlay playsInline style={{ width: "100%" }} />
        <svg viewBox="0 0 100 100" preserveAspectRatio="none"
          style={{ position: "absolute", inset: 0, width: "100%", height: "100%", pointerEvents: "none" }}>
          {method === "card" && (
            <>
              <line x1="50" y1="30" x2="50" y2="90" stroke="#0f0" strokeWidth="0.4" />
              <line x1="10" y1="62" x2="90" y2="62" stroke="#f0f" strokeWidth="0.4" strokeDasharray="2 1" />
              <circle cx="50" cy="62" r="3" fill="none" stroke="#0f0" strokeWidth="0.4" />
            </>
          )}
          {method === "coin" && <ellipse cx="50" cy="50" rx="14" ry="14" fill="none" stroke="#fc0" strokeWidth="0.6" />}
          {method === "stick" && <rect x="42" y="25" width="16" height="50" fill="none" stroke="#0f0" strokeWidth="0.4" />}
        </svg>
        <div aria-label="nivel" style={{ position: "absolute", right: 4, top: "10%", height: "80%", width: 10, background: "#0006" }}>
          <div style={{ position: "absolute", left: 0, right: 0, background: "#0c06",
            top: `${bar(guide.elev[0])}%`, height: `${bar(guide.elev[1]) - bar(guide.elev[0])}%` }} />
          {elev != null && (
            <div style={{ position: "absolute", left: -2, right: -2, height: 3, top: `${bar(elev)}%`, background: levelOK ? "#0f0" : "#f40" }} />
          )}
        </div>
      </div>
      {elev == null && <button onClick={() => void enableGravity()}>Activar nivel</button>}
      {next ? (
        <button disabled={busy || !preview} onClick={shoot} className={levelOK ? "ok" : "warn"}>
          Foto surco {LABEL[next.zone]}
          {next.pass === 2 ? " (2ª vuelta, opcional)" : ""}
          {elev != null && !levelOK ? " · ajusta el ángulo" : ""}
        </button>
      ) : (
        <p>Fotos completas. Medida en curso…</p>
      )}
      <ol>
        {shots.map((s, i) => (
          <li key={i}>
            {LABEL[s.zone]} p{s.pass}: {s.ok ? "subida" : `error: ${s.err}`}
          </li>
        ))}
      </ol>
      {fallback && (
        <p className="hint">
          ¿No detecta la referencia? Prueba con <button onClick={() => pick(fallback)}>{NAME[fallback]}</button>, o entra la medida a mano.
        </p>
      )}
      {err && <p role="alert">{err}</p>}
      <details>
        <summary>Entrada manual (profundímetro)</summary>
        {ZONES.map((z) => (
          <div key={z}>
            {LABEL[z]}{" "}
            <button onClick={() => setManual((m) => ({ ...m, [z]: Math.max(0, +(m[z] - 0.1).toFixed(1)) }))}>−</button>
            <output> {manual[z].toFixed(1)} mm </output>
            <button onClick={() => setManual((m) => ({ ...m, [z]: +(m[z] + 0.1).toFixed(1) }))}>+</button>
          </div>
        ))}
        <button onClick={saveManual}>Guardar manual</button>
      </details>
    </section>
  );
}
