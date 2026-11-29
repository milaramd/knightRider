import { useEffect, useState } from "react";
import type { CapturedFile } from "./CaptureProvider";

/**
 * L3 tread capture guides shared by the receptionist screen (screens/TreadCapture.tsx) and the
 * staff calibration bench (calib/CalibL3.tsx), so bench photos are taken exactly like production
 * ones: same steps, same overlay, same camera-angle window and the same gravity COM segment.
 */
export type Zone = "INNER" | "CENTER" | "OUTER";
export type Method = "stick" | "coin" | "card";
export const ZONES: Zone[] = ["INNER", "CENTER", "OUTER"];
export const LABEL: Record<Zone, string> = { INNER: "interior", CENTER: "centro", OUTER: "exterior" };
export const NAME: Record<Method, string> = { stick: "Pal", coin: "Moneda 1 €", card: "Tarjeta" };

export function methodOrder(): Method[] {
  const env = (import.meta.env.VITE_L3_ORDER as string | undefined) ?? "stick,coin,card";
  const all: Method[] = ["stick", "coin", "card"];
  const out = env.split(",").map((s) => s.trim()).filter((s): s is Method => (all as string[]).includes(s));
  return [...out, ...all.filter((m) => !out.includes(m))];
}

export interface Guide {
  steps: string[];
  /** acceptable look-down angle of the camera, degrees (0 = level, + = looking down) */
  elev: [number, number];
  passes: number; // 2 = optional second pass (card: against wear bars)
}
export const GUIDE: Record<Method, Guide> = {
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
export function useGravity(): [number[] | null, () => Promise<void>] {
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
export const lookDown = (g: number[] | null) => (g ? (Math.asin(Math.max(-1, Math.min(1, g[2]))) * 180) / Math.PI : null);

/** Writes {"rodi":1, gravity_cam, tread_plane} into a JPEG COM segment right after SOI. */
export async function withCapture(f: CapturedFile, g: number[] | null): Promise<CapturedFile> {
  if (!g || !/jpe?g/i.test(f.mime)) return f;
  const buf = new Uint8Array(await f.blob.arrayBuffer());
  if (buf[0] !== 0xff || buf[1] !== 0xd8) return f;
  const payload = new TextEncoder().encode(JSON.stringify({ rodi: 1, gravity_cam: g, tread_plane: "top" }));
  const len = payload.length + 2;
  const seg = new Uint8Array([0xff, 0xfe, len >> 8, len & 0xff]);
  return { ...f, blob: new Blob([buf.slice(0, 2), seg, payload, buf.slice(2)], { type: f.mime }) };
}

/** Viewfinder guide drawn over the live preview for each reference object. */
export function TreadOverlay({ method }: { method: Method }) {
  return (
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
  );
}

/** The elevation bar: -10..30 deg look-down mapped to the bar, green band = the method's window. */
export function LevelBar({ range, elev }: { range: [number, number]; elev: number | null }) {
  const bar = (d: number) => Math.max(0, Math.min(100, ((d + 10) / 40) * 100));
  const ok = elev != null && elev >= range[0] && elev <= range[1];
  return (
    <div className="levelbar" aria-label="nivel">
      <div className="band" style={{ top: `${bar(range[0])}%`, height: `${bar(range[1]) - bar(range[0])}%` }} />
      {elev != null && <div className={`needle ${ok ? "is-ok" : ""}`} style={{ top: `${bar(elev)}%` }} />}
    </div>
  );
}
