import { useEffect, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, subscribe } from "../api/client";
import type { TyreResult, WheelPos } from "../api/types";
import { useCapture, type CapturedFile, type PreviewHandle } from "../capture/CaptureProvider";
import { assessQuality } from "../capture/quality";
import { getDraft, patchWheel } from "../drafts";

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
  const [manual, setManual] = useState(() => getDraft(id)?.wheels[pos as WheelPos]?.tyreCode ?? "");

  useEffect(() => {
    let h: PreviewHandle | null = null;
    if (video.current) {
      cap.startPreview(video.current).then(async (p) => {
        h = p;
        setPreview(p);
        setTorch(await p.setTorch(true)); // raking light is the whole trick
      }).catch((e) => setWarn(String(e)));
    }
    return () => h?.stop();
  }, [cap]);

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

  useEffect(
    () =>
      subscribe(id, {
        "tyre.decoded": (d) => {
          const r = d as TyreResult & { wheel_pos?: WheelPos };
          if (r.wheel_pos === pos) setResult(r);
        },
      }),
    [id, pos],
  );

  async function upload(f: CapturedFile) {
    setBusy(true);
    try {
      await api.uploadMedia(id, f, { kind: "SIDEWALL", wheel_pos: pos as WheelPos });
      setPending(null);
      setWarn(null);
      setShot((s) => s + 1);
    } catch (e) {
      setWarn((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function take() {
    if (!preview) return;
    const f = await cap.takePhoto(preview);
    f.name = `${pos}-${SHOTS[shot].key}.jpg`;
    f.quality = await assessQuality(f.blob);
    if ((f.quality.blurVar ?? 999) < BLUR_MIN) {
      setPending(f);
      setWarn("Foto movida o desenfocada. Repite, o usa igualmente.");
      return;
    }
    await upload(f);
  }

  async function saveManual() {
    const r = await api.decodeTyre(manual);
    setResult({ ...r, source: "manual" });
    // PUT /inspections/{id}/tyres/{pos} persists it (source CORRECTED/MANUAL) once implemented.
    await fetch(`/api/v1/inspections/${id}/tyres/${pos}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: manual, source: "MANUAL" }),
    }).catch(() => undefined);
  }

  const fc = result?.fields_confidence ?? {};
  const amber = (k: string) => (fc[k] ?? 0) < LOW ? { background: "#ffbf00", color: "#000" } : undefined;
  const size = result?.width_mm ? `${result.width_mm}/${result.aspect_pct} ${result.construction ?? "R"}${result.rim_in}` : "—";
  const ls = result?.load_index ? `${result.load_index}${result.speed_symbol ?? ""}` : "—";
  const dot = result?.dot_week ? `${String(result.dot_week).padStart(2, "0")}/${result.dot_year}` : "—";

  return (
    <section>
      <h2>Flanco {pos}</h2>
      {shot < SHOTS.length ? (
        <>
          <p>{SHOTS[shot].label}: {SHOTS[shot].hint}. Linterna encendida, móvil inclinado 30–45°.</p>
          <div style={{ position: "relative" }}>
            <video ref={video} playsInline muted autoPlay style={{ width: "100%" }} />
            <div style={{ position: "absolute", left: "8%", right: "8%", top: "38%", height: "24%", border: "3px dashed #fff", borderRadius: 8 }} />
          </div>
          <p>
            <button className="primary" disabled={busy || !preview} onClick={take}>Foto {SHOTS[shot].label}</button>{" "}
            <button onClick={async () => setTorch(preview ? await preview.setTorch(!torch) : false)}>Linterna {torch ? "ON" : "OFF"}</button>{" "}
            <button onClick={() => setShot(SHOTS.length)}>Saltar</button>
          </p>
          {pending && <button onClick={() => upload({ ...pending, quality: { ...pending.quality, forced: true } })}>Usar igualmente</button>}
        </>
      ) : (
        <>
          {!result && <p>Leyendo el flanco…</p>}
          {result && (
            <table>
              <tbody>
                <tr><th>Medida</th><td style={amber("size")}>{size}</td></tr>
                <tr><th>Carga/velocidad</th><td style={amber("load_speed")}>{ls} {result.load_kg ? `(${result.load_kg} kg, ${result.speed_kmh} km/h)` : ""}</td></tr>
                <tr><th>DOT</th><td style={amber("dot")}>{dot} {result.age_years != null ? `(${result.age_years} años)` : ""}</td></tr>
              </tbody>
            </table>
          )}
          {result?.source?.includes("vlm") && <p><small>Lectura asistida por IA (Claude): revisa los campos en ámbar.</small></p>}
          <p>
            <input value={manual} onChange={(e) => setManual(e.target.value.toUpperCase())} placeholder="205/55 R16 91V DOT 3423" style={{ width: "100%" }} />
            <button onClick={saveManual} disabled={!manual}>Editar</button>{" "}
            <button className="primary" onClick={() => nav(`/i/${id}/rueda/${pos}/banda`)}>✓ Correcto</button>{" "}
            <button onClick={() => { setResult(null); setShot(0); }}>Repetir fotos</button>
          </p>
        </>
      )}
      {warn && <p role="alert">{warn}</p>}
    </section>
  );
}
