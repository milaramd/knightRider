import { useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import type { MediaKind, WheelPos } from "../api/types";
import { useCapture, type CapturedFile } from "../capture/CaptureProvider";
import { Alert, Icon } from "../ui/glass";

/** Tier 2: post existing photos/videos (RODI sample videos, private test photos).
 *  /subir?i=<inspection id> attaches to an inspection; otherwise a plate creates one. */
type Slot = `${WheelPos}:SIDEWALL` | `${WheelPos}:TREAD` | "WALKAROUND";
const WHEELS: WheelPos[] = ["FL", "FR", "RR", "RL"];
const WHEEL_ES: Record<WheelPos, string> = { FL: "Del. izq.", FR: "Del. dcha.", RL: "Tras. izq.", RR: "Tras. dcha." };
const SLOTS: { value: Slot; label: string }[] = [
  ...WHEELS.flatMap((w) => [
    { value: `${w}:SIDEWALL` as Slot, label: `${WHEEL_ES[w]} · flanco` },
    { value: `${w}:TREAD` as Slot, label: `${WHEEL_ES[w]} · banda` },
  ]),
  { value: "WALKAROUND", label: "Vuelta 360°" },
];

interface Item {
  file: CapturedFile;
  slot: Slot;
  url: string | null;
  progress: number;
  state: "idle" | "up" | "ok" | "err";
  error?: string;
}

/** Videos → walk-around; photos fill wheel slots in walk order (editable). */
function guess(files: CapturedFile[], taken: Slot[]): Slot[] {
  const free = SLOTS.map((s) => s.value).filter((s) => s !== "WALKAROUND" && !taken.includes(s));
  let i = 0;
  return files.map((f) => (f.mime.startsWith("video/") ? "WALKAROUND" : (free[i++] ?? "WALKAROUND")));
}

export function UploadExisting() {
  const cap = useCapture();
  const nav = useNavigate();
  const [params] = useSearchParams();
  const [inspection, setInspection] = useState<string | null>(params.get("i"));
  const [plate, setPlate] = useState("");
  const [items, setItems] = useState<Item[]>([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => () => items.forEach((it) => it.url && URL.revokeObjectURL(it.url)), []); // eslint-disable-line react-hooks/exhaustive-deps

  async function pick() {
    const files = await cap.pickFiles("image/*,video/*", true);
    const slots = guess(files, items.map((i) => i.slot));
    setItems((cur) => [
      ...cur,
      ...files.map((f, k) => ({
        file: f,
        slot: slots[k],
        url: f.mime.startsWith("image/") ? URL.createObjectURL(f.blob) : null,
        progress: 0,
        state: "idle" as const,
      })),
    ]);
  }

  const patch = (k: number, p: Partial<Item>) => setItems((cur) => cur.map((it, i) => (i === k ? { ...it, ...p } : it)));

  async function uploadAll() {
    setErr(null);
    setBusy(true);
    try {
      let id = inspection;
      if (!id) {
        id = (await api.createInspection(plate.trim())).id;
        setInspection(id);
      }
      for (let k = 0; k < items.length; k++) {
        const it = items[k];
        if (it.state === "ok") continue;
        patch(k, { state: "up", progress: 0, error: undefined });
        const [pos, kind] = it.slot === "WALKAROUND" ? [undefined, "WALKAROUND"] : (it.slot.split(":") as [WheelPos, MediaKind]);
        try {
          await api.uploadMedia(id, it.file, { kind: kind as MediaKind, wheel_pos: pos }, (p) => patch(k, { progress: p }));
          patch(k, { state: "ok", progress: 1 });
        } catch (e) {
          patch(k, { state: "err", error: (e as Error).message });
        }
      }
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const allOk = items.length > 0 && items.every((i) => i.state === "ok");
  const canUpload = items.length > 0 && (inspection || plate.trim().length >= 4) && !busy;
  const counts = useMemo(() => ({ img: items.filter((i) => i.url).length, vid: items.filter((i) => !i.url).length }), [items]);

  return (
    <section className="glass card">
      <div className="page-head">
        <span className="eyebrow">Subir archivos</span>
        <h2>Fotos o vídeo existentes</h2>
        <p>Asigna cada archivo a su rueda o a la vuelta 360°. Lo demás funciona igual que con la cámara.</p>
      </div>

      {!inspection && (
        <div className="field" style={{ marginBottom: "var(--sp-4)" }}>
          <label className="label" htmlFor="up-plate">Matrícula</label>
          <input id="up-plate" className="input input--lg" value={plate} placeholder="6494 MGP"
            onChange={(e) => setPlate(e.target.value.toUpperCase())} autoCapitalize="characters" autoComplete="off" />
        </div>
      )}

      <button type="button" className="dropzone" style={{ width: "100%" }} onClick={pick}>
        <Icon name="upload" size={28} />
        <b style={{ color: "var(--text)" }}>Elegir fotos o vídeos</b>
        <span>{items.length ? `${counts.img} fotos · ${counts.vid} vídeos` : "Galería, archivos o Drive"}</span>
      </button>

      {items.length > 0 && (
        <ul className="list upload-list">
          {items.map((it, k) => (
            <li key={k} className="list-item glass-inset">
              {it.url ? <img className="thumb-sq" src={it.url} alt="" /> : <span className="thumb-sq"><Icon name="video" /></span>}
              <div className="grow">
                <div className="title">{it.file.name}</div>
                {it.state === "up" || it.state === "ok" ? (
                  <div className="progress progress--thin" style={{ marginTop: 6 }}>
                    <span style={{ ["--val" as string]: Math.round(it.progress * 100) }} />
                  </div>
                ) : it.state === "err" ? (
                  <div className="meta" style={{ color: "var(--danger)" }}>{it.error}</div>
                ) : (
                  <div className="meta">{(it.file.blob.size / 1e6).toFixed(1)} MB</div>
                )}
              </div>
              {it.state === "ok" ? (
                <span className="badge badge--success"><Icon name="check" /> Subido</span>
              ) : (
                <select className="select" aria-label={`Destino de ${it.file.name}`} value={it.slot} disabled={busy}
                  onChange={(e) => patch(k, { slot: e.target.value as Slot })}>
                  {SLOTS.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
                </select>
              )}
            </li>
          ))}
        </ul>
      )}

      {err && <div style={{ marginTop: "var(--sp-4)" }}><Alert type="danger" title="No se pudo subir">{err}</Alert></div>}

      <div className="actions-stack">
        {allOk && inspection ? (
          <button className="btn btn--filled btn--xl btn--block" onClick={() => nav(`/i/${inspection}/ruedas`)}>
            Continuar la recepción <Icon name="chevron" />
          </button>
        ) : (
          <button className={`btn btn--filled btn--xl btn--block ${busy ? "is-loading" : ""}`} disabled={!canUpload} onClick={uploadAll}>
            <Icon name="upload" /> Subir {items.length || ""} {items.length === 1 ? "archivo" : "archivos"}
          </button>
        )}
      </div>
    </section>
  );
}
