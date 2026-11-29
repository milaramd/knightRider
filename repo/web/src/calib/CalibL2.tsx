import { useEffect, useRef, useState } from "react";
import type { CapturedFile } from "../capture/CaptureProvider";
import { SourcePrompt } from "../capture/SourcePrompt";
import { SIDEWALL_SHOTS, SidewallOverlay } from "../capture/sidewallGuide";
import { Alert, Icon, toast } from "../ui/glass";
import { useHideTabBar } from "../ui/scrollHide";
import { calibApi } from "./api";
import type { CalibSummary } from "./logic";
import { usePreview } from "./usePreview";

const ID_RE = /^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$/;
const MAX_PHOTOS = 8;
type Photo = { shot: string; file: CapturedFile; url: string };

/**
 * L2 bench capture (staff only): the sidewall photos of ONE tyre, taken like SidewallCapture
 * (MEDIDA close-up, then DOT; torch on, same guide box), and the code a person reads from them.
 * Saved as one rodi-l2bench element: l2-photos/<id>/ + a labels.csv row (element,size,load_speed,dot,notes).
 */
export function CalibL2({ summary, onSummary }: { summary: CalibSummary | null; onSummary: (s: CalibSummary) => void }) {
  const [element, setElement] = useState("");
  const [photos, setPhotos] = useState<Photo[]>([]);
  const [shotsDone, setShotsDone] = useState(false);
  const [camera, setCamera] = useState(false);
  const [size, setSize] = useState("");
  const [ls, setLs] = useState("");
  const [dot, setDot] = useState("");
  const [notes, setNotes] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const video = useRef<HTMLVideoElement>(null);

  useEffect(() => {
    if (summary && !element) setElement(summary.l2.next_element);
  }, [summary, element]);

  const idx = photos.length;
  const shot = SIDEWALL_SHOTS[idx];
  const shooting = !!shot && !shotsDone;
  const live = camera && shooting;
  useHideTabBar(live);
  const { cap, preview, error: camErr, torchOn, toggleTorch } = usePreview(video, live, true);

  function add(files: CapturedFile[]) {
    setPhotos((ps) => {
      const out = [...ps];
      for (const f of files) {
        if (out.length >= MAX_PHOTOS) break;
        const i = out.length;
        out.push({ shot: SIDEWALL_SHOTS[i]?.key ?? `extra${i + 1}`, file: f, url: URL.createObjectURL(f.blob) });
      }
      return out;
    });
  }

  function remove(i: number) {
    setPhotos((ps) => {
      URL.revokeObjectURL(ps[i].url);
      // Re-name the shots by position, so the first photo stays "size" and the second "dot".
      return ps.filter((_, k) => k !== i).map((p, k) => ({ ...p, shot: SIDEWALL_SHOTS[k]?.key ?? `extra${k + 1}` }));
    });
    setShotsDone(false);
  }

  async function take() {
    if (!preview) return;
    try {
      add([await cap.takePhoto(preview)]);
    } catch (e) {
      setErr((e as Error).message);
    }
  }

  async function pick() {
    add(await cap.pickFiles("image/*", true));
  }

  function reset(next: string) {
    photos.forEach((p) => URL.revokeObjectURL(p.url));
    setPhotos([]);
    setShotsDone(false);
    setSize("");
    setLs("");
    setDot("");
    setNotes("");
    setElement(next);
  }

  async function save() {
    setBusy(true);
    setErr(null);
    try {
      const res = await calibApi.l2(
        { element, size, load_speed: ls, dot, notes },
        photos.map((p) => ({ shot: p.shot, file: p.file })),
      );
      onSummary(res.summary);
      toast(`Flanco ${element} guardado`, { type: "success" });
      reset(res.summary.l2.next_element);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const exists = summary?.l2.items.some((i) => i.element === element);
  const canSave = ID_RE.test(element) && photos.length > 0 && !busy;

  return (
    <div className="calib-l2 stack">
      <section className="glass card card--sm calib-setup">
        <div className="field">
          <label className="label" htmlFor="cl2-id">Flanco (id)</label>
          <input id="cl2-id" className="input input--lg" value={element} autoComplete="off" autoCapitalize="none" spellCheck={false}
            onChange={(e) => setElement(e.target.value.trim())} placeholder="s01" />
          {exists && <span className="hint hint--error">Ya existe: guardar lo sustituye (fotos y código).</span>}
        </div>
      </section>

      {shooting && !camera && (
        <SourcePrompt
          what={idx === 0 ? "las fotos del flanco" : "la foto DOT"}
          filesLabel={idx === 0 ? "Subir fotos" : "Añadir foto DOT"}
          filesHint={idx === 0 ? "Primero la medida (o la rueda entera); el DOT después" : "El código DOT (4 cifras en el óvalo)"}
          busy={busy}
          onCamera={() => setCamera(true)}
          onFiles={pick}
        />
      )}
      {live && shot && (
        <>
          <ol className="guide glass card card--sm">
            <li><b>{shot.label}</b>: {shot.hint}.</li>
            <li>Linterna encendida, móvil inclinado 30–45°.</li>
          </ol>
          <div className="capture-stage">
            <video ref={video} playsInline muted autoPlay />
            <SidewallOverlay />
            <div className="capture-top">
              <span className="pill-clear">Foto {idx + 1} de {SIDEWALL_SHOTS.length} · {shot.label}</span>
              <button className="btn btn--clear" aria-pressed={torchOn} onClick={() => void toggleTorch()}>
                <Icon name="flash" /> Linterna {torchOn ? "ON" : "OFF"}
              </button>
            </div>
            <div className="capture-controls">
              <button className="shutter" disabled={!preview} onClick={take} aria-label={`Foto ${shot.label}`} />
            </div>
          </div>
          <button className="btn btn--plain btn--block" onClick={() => setCamera(false)}>
            <Icon name="upload" /> Subir archivos en su lugar
          </button>
        </>
      )}
      {shooting && idx > 0 && (
        <button className="btn btn--plain btn--block" onClick={() => setShotsDone(true)}>
          Listo: la foto muestra la rueda entera
        </button>
      )}

      {photos.length > 0 && (
        <ul className="calib-thumbs" aria-label="Fotos de este flanco">
          {photos.map((p, i) => (
            <li key={p.url} className="glass-inset">
              <img src={p.url} alt={`Foto ${i + 1} (${p.shot})`} />
              <span className="small">{p.shot === "size" ? "Medida" : p.shot === "dot" ? "DOT" : `Foto ${i + 1}`}</span>
              <button type="button" className="btn btn--plain btn--icon" aria-label={`Quitar foto ${i + 1}`} onClick={() => remove(i)}>
                <Icon name="close" />
              </button>
            </li>
          ))}
        </ul>
      )}
      {!shooting && photos.length < MAX_PHOTOS && (
        <button className="btn btn--plain btn--block" onClick={() => { setShotsDone(false); void pick(); }}>
          <Icon name="plus" /> Añadir otra foto
        </button>
      )}

      <form
        className="glass card card--sm stack calib-code"
        onSubmit={(e) => {
          e.preventDefault();
          if (canSave) void save();
        }}
      >
        <p className="small muted mb-0">
          Escribe lo que se lee <b>en estas fotos</b>. Vacío = no puntuar; «-» = no aparece en la foto; «?» = aparece pero no se lee.
        </p>
        <div className="calib-fields">
          <div className="field">
            <label className="label" htmlFor="cl2-size">Medida</label>
            <input id="cl2-size" className="input input--lg" value={size} onChange={(e) => setSize(e.target.value.toUpperCase())}
              placeholder="205/55 R16" autoCapitalize="characters" autoComplete="off" spellCheck={false} />
          </div>
          <div className="field">
            <label className="label" htmlFor="cl2-ls">Carga/velocidad</label>
            <input id="cl2-ls" className="input input--lg" value={ls} onChange={(e) => setLs(e.target.value.toUpperCase())}
              placeholder="91V" autoCapitalize="characters" autoComplete="off" spellCheck={false} />
          </div>
          <div className="field">
            <label className="label" htmlFor="cl2-dot">DOT (4 cifras)</label>
            <input id="cl2-dot" className="input input--lg num" value={dot} onChange={(e) => setDot(e.target.value.toUpperCase())}
              placeholder="3423" inputMode="text" autoComplete="off" spellCheck={false} />
          </div>
        </div>
        <div className="field">
          <label className="label" htmlFor="cl2-notes">Notas (opcional)</label>
          <input id="cl2-notes" className="input input--lg" value={notes} onChange={(e) => setNotes(e.target.value)}
            placeholder="p. ej. DOT gastado, foto con reflejo" autoComplete="off" />
        </div>
        <button className={`btn btn--filled btn--xl btn--block ${busy ? "is-loading" : ""}`} type="submit" disabled={!canSave}>
          <Icon name="check" /> Guardar flanco {element}
        </button>
      </form>
      {camErr && <Alert type="danger" title="Cámara">{camErr}</Alert>}
      {err && <Alert type="danger" title="No se pudo guardar">{err}</Alert>}
    </div>
  );
}
