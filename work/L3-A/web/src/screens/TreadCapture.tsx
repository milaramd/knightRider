import { useEffect, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { api } from "../api/client";
import type { WheelPos } from "../api/types";
import { useCapture, type PreviewHandle } from "../capture/CaptureProvider";

/**
 * Step 3 (x4): L3 option A capture (docs/03-levels/L3/A.md).
 *  - Tarjeta (A1, default): card folded on the tread crest, white sheet behind,
 *    phone at the height of the magenta line, ~30 cm. One photo per groove with the
 *    crosshair ON the groove (the worker can only see the depth of grooves near the
 *    camera axis). Optional 2nd pass after turning the tyre ~1/8 (wear bars).
 *  - Pal (A2): strip standing on the groove floor, leaning on the wall nearest the
 *    phone; phone almost level with the tread (< 10 deg). One photo per groove.
 * Every photo is uploaded with its zone_hint; Go assigns zones and calibrates.
 * Manual fallback: three +-0.1 mm steppers (source MANUAL) or one gauge value.
 */
type Zone = "INNER" | "CENTER" | "OUTER";
type Method = "card" | "stick";
const ZONES: Zone[] = ["INNER", "CENTER", "OUTER"];
const LABEL: Record<Zone, string> = { INNER: "interior", CENTER: "centro", OUTER: "exterior" };
const HELP: Record<Method, string> = {
  card: "Tarjeta de pie sobre el cim, flecha hacia EXTERIOR. Móvil a la altura de la línea magenta. Cruz sobre el surco.",
  stick: "Pal hasta el fondo del surco, apoyado en la pared de tu lado. Móvil casi a ras de la banda.",
};

export function TreadCapture() {
  const { id = "", pos = "FL" } = useParams();
  const cap = useCapture();
  const video = useRef<HTMLVideoElement>(null);
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [method, setMethod] = useState<Method>("card");
  const [shots, setShots] = useState<{ zone: Zone; pass: number; ok: boolean; err?: string }[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [manual, setManual] = useState<Record<Zone, number>>({ INNER: 5, CENTER: 5, OUTER: 5 });

  const plan: { zone: Zone; pass: number }[] =
    method === "card"
      ? [...ZONES.map((z) => ({ zone: z, pass: 1 })), ...ZONES.map((z) => ({ zone: z, pass: 2 }))]
      : ZONES.map((z) => ({ zone: z, pass: 1 }));
  const next = plan[shots.filter((s) => s.ok).length];

  useEffect(() => {
    let h: PreviewHandle | null = null;
    if (video.current)
      cap.startPreview(video.current).then((p) => {
        h = p;
        setPreview(p);
      }, (e: Error) => setErr(e.message));
    return () => h?.stop();
  }, [cap]);

  async function shoot() {
    if (!preview || !next) return;
    setBusy(true);
    try {
      const f = await cap.takePhoto(preview);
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

  return (
    <section className="tread-capture">
      <h2>Banda {pos}</h2>
      <div role="group">
        <button onClick={() => { setMethod("card"); setShots([]); }} aria-pressed={method === "card"}>Tarjeta</button>
        <button onClick={() => { setMethod("stick"); setShots([]); }} aria-pressed={method === "stick"}>Pal</button>
      </div>
      <p>{HELP[method]}</p>
      <div style={{ position: "relative" }}>
        <video ref={video} muted autoPlay playsInline style={{ width: "100%" }} />
        {/* crosshair on the groove + horizontal guide for the fold line / tread surface */}
        <svg viewBox="0 0 100 100" preserveAspectRatio="none"
          style={{ position: "absolute", inset: 0, width: "100%", height: "100%", pointerEvents: "none" }}>
          <line x1="50" y1="30" x2="50" y2="90" stroke="#0f0" strokeWidth="0.4" />
          <line x1="10" y1="62" x2="90" y2="62" stroke="#f0f" strokeWidth="0.4" strokeDasharray="2 1" />
          <circle cx="50" cy="62" r="3" fill="none" stroke="#0f0" strokeWidth="0.4" />
        </svg>
      </div>
      {next ? (
        <button disabled={busy || !preview} onClick={shoot}>
          Foto surco {LABEL[next.zone]}{method === "card" && next.pass === 2 ? " (2ª vuelta, opcional)" : ""}
        </button>
      ) : (
        <p>Fotos completas. Medida en curso…</p>
      )}
      <ol>
        {shots.map((s, i) => (
          <li key={i}>{LABEL[s.zone]} p{s.pass}: {s.ok ? "subida" : `error: ${s.err}`}</li>
        ))}
      </ol>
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
