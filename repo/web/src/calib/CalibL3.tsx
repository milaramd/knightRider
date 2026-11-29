import { useEffect, useRef, useState } from "react";
import type { CapturedFile } from "../capture/CaptureProvider";
import { SourcePrompt } from "../capture/SourcePrompt";
import {
  GUIDE, LABEL, LevelBar, lookDown, methodOrder, NAME, TreadOverlay, useGravity, withCapture, ZONES,
  type Method, type Zone,
} from "../capture/treadGuide";
import { getReceptionist } from "../receptionist";
import { Alert, Icon, Segmented, toast } from "../ui/glass";
import { useHideTabBar } from "../ui/scrollHide";
import { CalibError, calibApi } from "./api";
import {
  boundTo, currentPass, gaugeRequired, getOperator, median, mm, nextZone, parseGauge, photoExt, sessionsOf, setOperator, sizeForTyre,
  slug, targetKey, zonesDone,
  type Bound, type CalibSummary,
} from "./logic";
import { usePreview } from "./usePreview";

const ID_RE = /^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$/;

/**
 * L3 bench capture (staff only). Per tyre, method and operator, one pass = the 3 grooves
 * (interior, centro, exterior), each photographed exactly as in TreadCapture (same guide,
 * overlay, angle window and gravity tag) plus the depth-gauge reading typed for that groove.
 * The first photo of each tyre groove needs a reading; later ones (other methods, more passes)
 * may add one. A pass done in one go is timed (minus the time spent typing) for timing.csv.
 */
export function CalibL3({ summary, onSummary }: { summary: CalibSummary | null; onSummary: (s: CalibSummary) => void }) {
  const order = methodOrder();
  const [tyre, setTyre] = useState("");
  const [size, setSize] = useState("");
  const [operator, setOp] = useState(() => getOperator(getReceptionist()));
  const [method, setMethod] = useState<Method>(order[0]);
  const [pass, setPass] = useState(1);
  const [retake, setRetake] = useState<Zone | null>(null);
  // The typed reading and a photo waiting for it are bound to the groove they were meant for
  // (`target` below): they only count while that is still the target.
  const [typed, setTyped] = useState<Bound<string> | null>(null);
  const [pendingB, setPendingB] = useState<Bound<{ file: CapturedFile; url: string }> | null>(null);
  const [camera, setCamera] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [gravity, enableGravity] = useGravity();
  const video = useRef<HTMLVideoElement>(null);
  const gaugeInput = useRef<HTMLInputElement>(null);

  // No tyre is pre-filled: a new tyre gets its id reserved by the server ("Neumático nuevo"),
  // so two phones never shoot different tyres under the same id; an existing one is chosen.
  const l3 = summary?.l3;
  const tyreObj = l3?.tyres.find((t) => t.id === tyre);
  const op = slug(operator);
  const ready = ID_RE.test(tyre) && op !== "";
  const done = zonesDone(tyreObj, method, operator, pass);
  const zone = retake ?? nextZone(done);
  const complete = zone == null;
  const required = zone ? gaugeRequired(tyreObj, zone) : false;
  const target = targetKey({ tyre, method, operator, pass, zone, retake: retake != null });
  const gauge = boundTo(typed, target) ?? "";
  const pending = boundTo(pendingB, target);
  const g = parseGauge(gauge);
  const setGauge = (value: string) => setTyped({ key: target, value });

  // Any change of target other than a save (retake tap, method, operator, pass, tyre, another
  // phone's progress) drops what was typed or shot for the old one; boundTo already hides it.
  useEffect(() => {
    setTyped((t) => (t && t.key !== target ? null : t));
    setPendingB((p) => {
      if (!p || p.key === target) return p;
      URL.revokeObjectURL(p.value.url);
      return null;
    });
  }, [target]);

  // Another tyre / method / operator: resume its last pass. A photo still waiting for its
  // reading was shot for the old selection: drop it, never save it under the new one.
  const selKey = `${tyre}|${method}|${op}`;
  useEffect(() => {
    setPass(currentPass(tyreObj, method, operator));
    setRetake(null);
    clearPending();
  }, [selKey, !!summary]); // only when the selection changes, not on every upload
  // Another tyre: its own size (or none).
  useEffect(() => {
    setSize(sizeForTyre(tyreObj));
  }, [tyre]);
  // A tyre getting its first photo (maybe on another phone) brings the size saved with it.
  useEffect(() => {
    if (tyreObj?.tyre_size) setSize(tyreObj.tyre_size);
  }, [!!tyreObj]);

  // Stopwatch of one pass: from the camera being ready on an empty pass to its 3rd photo,
  // minus the time the gauge field had the focus (the receptionist doesn't type readings).
  const timer = useRef({ key: "", t0: 0, typing: 0, focusAt: 0, retakes: 0 });
  const passKey = `${selKey}|${pass}`;
  if (timer.current.key !== passKey) {
    timer.current = { key: passKey, t0: camera && done.length === 0 ? Date.now() : 0, typing: 0, focusAt: 0, retakes: 0 };
  }

  const live = camera && !complete && ready;
  useHideTabBar(live);
  const { cap, preview, error: camErr } = usePreview(video, live);
  const elev = lookDown(gravity);
  const guide = GUIDE[method];
  const levelOK = elev != null && elev >= guide.elev[0] && elev <= guide.elev[1];

  function clearPending() {
    setPendingB((p) => {
      if (p) URL.revokeObjectURL(p.value.url);
      return null;
    });
  }

  /** Drop the reading typed for `key` (one meanwhile typed for another target is left alone). */
  function clearGauge(key: string) {
    setTyped((t) => (t && t.key === key ? null : t));
  }

  async function save(file: CapturedFile, reading: number | null) {
    if (!zone) return;
    const key = target;
    setBusy(true);
    setErr(null);
    file.name = `p${pass}_${zone.toLowerCase()}.${photoExt(file)}`;
    try {
      const res = await calibApi.l3Photo(
        { tyre, method, operator, pass, zone, gauge_mm: reading, tyre_size: size.trim(), retake: retake != null }, file);
      setOperator(operator);
      onSummary(res.summary);
      clearPending();
      clearGauge(key);
      setRetake(null);
      const t = res.summary.l3.tyres.find((x) => x.id === tyre);
      const now = zonesDone(t, method, operator, pass);
      const tm = timer.current;
      if (nextZone(now) == null && retake == null && tm.t0 > 0) {
        const seconds = Math.max(1, (Date.now() - tm.t0 - tm.typing) / 1000);
        tm.t0 = 0;
        calibApi.l3Timing({ tyre, method, operator, pass, seconds, retakes: tm.retakes }).catch(() => {});
      }
      if (nextZone(now) == null) toast(`${tyre}: pasada ${pass} completa`, { type: "success" });
    } catch (e) {
      setErr((e as Error).message);
      if (e instanceof CalibError && e.status === 409) {
        // That groove already has a photo (another phone under the same name, or a lost
        // answer): drop this one and reload the progress so the pass shows it as done.
        clearPending();
        clearGauge(key);
        calibApi.summary().then(onSummary, () => {});
      }
    } finally {
      setBusy(false);
    }
  }

  /** A photo is saved at once when the reading is typed (or not needed); otherwise it waits for it. */
  async function handle(file: CapturedFile) {
    if (g != null) return save(file, g);
    if (!required && gauge.trim() === "") return save(file, null);
    const url = URL.createObjectURL(file.blob);
    setPendingB((p) => {
      if (p) URL.revokeObjectURL(p.value.url);
      return { key: target, value: { file, url } };
    });
    gaugeInput.current?.focus();
  }

  async function shoot() {
    if (!preview || !zone) return;
    try {
      const f = await withCapture(await cap.takePhoto(preview), gravity);
      await handle(f);
    } catch (e) {
      setErr((e as Error).message);
    }
  }

  async function pickFile() {
    const [f] = await cap.pickFiles("image/*", false);
    if (f) await handle(f);
  }

  function startCamera() {
    setCamera(true);
    void enableGravity();
    if (!timer.current.t0 && done.length === 0) timer.current.t0 = Date.now();
  }

  function newPass(p: number) {
    setPass(p);
    setRetake(null);
    setTyped(null);
    clearPending();
  }

  async function newTyre() {
    setBusy(true);
    setErr(null);
    try {
      const id = await calibApi.newL3Tyre();
      setTyre(id);
      setSize("");
      newPass(1);
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const passes = sessionsOf(tyreObj, method, operator);
  const lastPass = passes.length ? passes[passes.length - 1].pass : 0;
  const readings = (z: Zone) => tyreObj?.gauge[z] ?? [];

  return (
    <div className="calib-l3 stack">
      <section className="glass card card--sm calib-setup">
        <div className="calib-fields">
          <div className="field">
            <label className="label" htmlFor="cl3-tyre">Neumático</label>
            <input id="cl3-tyre" className="input input--lg" value={tyre} autoComplete="off" autoCapitalize="none" spellCheck={false}
              list="cl3-tyres" onChange={(e) => setTyre(e.target.value.trim())} placeholder="Elige o crea uno" />
            <datalist id="cl3-tyres">
              {[...(l3?.tyres ?? [])].reverse().map((t) => <option key={t.id} value={t.id}>{t.tyre_size ?? ""}</option>)}
            </datalist>
          </div>
          <div className="field">
            <label className="label" htmlFor="cl3-size">Medida (opcional)</label>
            <input id="cl3-size" className="input input--lg" value={size} autoComplete="off" autoCapitalize="characters" spellCheck={false}
              onChange={(e) => setSize(e.target.value.toUpperCase())} placeholder="205/55 R16" />
          </div>
        </div>
        <button type="button" className="btn btn--lg btn--block" disabled={busy} onClick={() => void newTyre()}>
          <Icon name="plus" /> Neumático nuevo
        </button>
        <span className="hint">
          {tyreObj
            ? `${tyre} ya tiene fotos: sigues con ese neumático.`
            : tyre
              ? `${tyre}: sin fotos todavía.`
              : "Pulsa «Neumático nuevo» (el servidor le da un número libre) o elige uno de la lista para seguir con él."}
        </span>
        <div className="field">
          <label className="label" htmlFor="cl3-op">Operador</label>
          <input id="cl3-op" className="input input--lg" value={operator} autoComplete="name"
            onChange={(e) => setOp(e.target.value)} onBlur={() => setOperator(operator)} placeholder="Tu nombre" />
          <span className="hint">Se recuerda en este móvil. Carpeta: {op || "—"}</span>
        </div>
        <Segmented
          label="Referencia"
          options={order.map((m) => ({ value: m, label: NAME[m] }))}
          value={method}
          onChange={(m) => { setMethod(m); clearPending(); void enableGravity(); }}
        />
        {!ready && <Alert type="warning">Elige un neumático (o crea uno nuevo) y escribe tu nombre.</Alert>}
      </section>

      <div className="calib-pass row">
        <b>{tyre || "—"} · {NAME[method]} · pasada {pass}</b>
        {lastPass > 1 && <span className="badge">{lastPass} pasadas</span>}
      </div>

      <ul className="zone-track calib-zones">
        {ZONES.map((z) => {
          const ok = done.includes(z);
          const cur = z === zone;
          const med = median(readings(z));
          return (
            <li key={z} className={`glass-inset ${cur ? "is-next" : ""} ${ok ? "is-ok" : ""}`}>
              <button type="button" className="zone-btn" disabled={!ok || busy}
                onClick={() => { timer.current.retakes++; setRetake(z); clearPending(); }}
                aria-label={ok ? `Repetir foto del surco ${LABEL[z]}` : `Surco ${LABEL[z]}`}>
                <b>{LABEL[z]}</b>
                <span>{ok ? (cur ? "repetir" : "hecha") : cur ? "siguiente" : "pendiente"}</span>
                <span className="num">{med != null ? `${mm(med)} mm` : "sin lectura"}</span>
              </button>
            </li>
          );
        })}
      </ul>

      {complete ? (
        <>
          <Alert type="success" title={`Pasada ${pass} completa`}>
            {tyre}: 3 surcos con {NAME[method]}. Toca un surco para repetir su foto.
          </Alert>
          <button className="btn btn--filled btn--xl btn--block" disabled={busy} onClick={() => void newTyre()}>
            Siguiente neumático <Icon name="chevron" />
          </button>
          <button className="btn btn--lg btn--block" onClick={() => newPass(lastPass + 1)}>
            <Icon name="plus" /> Otra pasada de {tyre} con {NAME[method]}
          </button>
        </>
      ) : (
        <>
          <ol className="guide glass card card--sm">
            {guide.steps.map((s) => <li key={s}>{s}</li>)}
          </ol>
          {!camera ? (
            <SourcePrompt
              what={`la foto del surco ${LABEL[zone]}`}
              filesLabel="Subir foto"
              filesHint="Una foto ya hecha de este surco"
              busy={busy || !ready}
              onCamera={startCamera}
              onFiles={pickFile}
            />
          ) : (
            <div className="capture-stage">
              <video ref={video} muted autoPlay playsInline />
              {pending && <img className="calib-pending" src={pending.url} alt={`Foto del surco ${LABEL[zone]}`} />}
              {!pending && <TreadOverlay method={method} />}
              {!pending && <LevelBar range={guide.elev} elev={elev} />}
              <div className="capture-top">
                <span className="pill-clear">Surco {LABEL[zone]}</span>
                {pending && <span className="pill-clear is-warn"><Icon name="warn" /> Falta la lectura</span>}
                {!pending && elev != null && !levelOK && <span className="pill-clear is-warn"><Icon name="warn" /> Ajusta el ángulo</span>}
                {!pending && elev == null && (
                  <button className="btn btn--clear level-on" onClick={() => void enableGravity()}>Activar nivel</button>
                )}
              </div>
              <div className="capture-controls">
                {pending ? (
                  <button className="btn btn--clear btn--lg" disabled={busy}
                    onClick={() => { timer.current.retakes++; clearPending(); }}>
                    Repetir foto
                  </button>
                ) : (
                  <button
                    className={`shutter ${elev != null && !levelOK ? "shutter--warn" : ""} ${busy ? "is-busy" : ""}`}
                    disabled={busy || !preview || !ready || (gauge.trim() !== "" && g == null)}
                    onClick={shoot}
                    aria-label={`Foto surco ${LABEL[zone]}`}
                  />
                )}
              </div>
            </div>
          )}

          <form
            className="glass card card--sm field calib-gauge"
            onSubmit={(e) => {
              e.preventDefault();
              if (pending && g != null) void save(pending.file, g);
              else gaugeInput.current?.blur();
            }}
          >
            <label className="label" htmlFor="cl3-gauge">
              Lectura para surco {LABEL[zone]}{retake ? " (repetición)" : ""} · mm{required && <span className="req">*</span>}
            </label>
            <div className="sidewall-manual">
              <input
                ref={gaugeInput}
                id="cl3-gauge"
                className="input input--lg num"
                value={gauge}
                onChange={(e) => setGauge(e.target.value.replace(/[^\d.,]/g, ""))}
                onFocus={() => (timer.current.focusAt = Date.now())}
                onBlur={() => {
                  const tm = timer.current;
                  if (tm.focusAt) tm.typing += Date.now() - tm.focusAt;
                  tm.focusAt = 0;
                }}
                inputMode="decimal"
                enterKeyHint="done"
                autoComplete="off"
                placeholder="4,2"
                aria-invalid={gauge.trim() !== "" && g == null}
              />
              {pending && (
                <button className="btn btn--filled btn--lg" type="submit" disabled={busy || g == null}>
                  <Icon name="check" /> Guardar
                </button>
              )}
            </div>
            <span className={`hint ${gauge.trim() !== "" && g == null ? "hint--error" : ""}`}>
              {gauge.trim() !== "" && g == null
                ? "Escribe los mm con un decimal, por ejemplo 4,2."
                : required
                  ? "Obligatoria: primera lectura de este surco. Escríbela antes o después de la foto."
                  : retake
                    ? "Repetición: la foto nueva conserva la lectura ya guardada. Escribe otra solo para corregirla."
                    : `Lecturas guardadas: ${readings(zone).map(mm).join(" · ")} mm. Otra es opcional.`}
            </span>
          </form>
          {camera && (
            <button className="btn btn--plain btn--block" disabled={busy || !ready} onClick={pickFile}>
              <Icon name="upload" /> Subir archivo en su lugar
            </button>
          )}
        </>
      )}
      {camErr && <Alert type="danger" title="Cámara">{camErr}</Alert>}
      {err && <Alert type="danger" title="No se pudo guardar">{err}</Alert>}
      {busy && <p className="small muted center mb-0">Subiendo…</p>}
    </div>
  );
}
