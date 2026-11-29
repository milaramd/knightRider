import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api, subscribe } from "../api/client";
import { useCapture, type CapturedFile, type PreviewHandle, type VideoRecording } from "../capture/CaptureProvider";
import { Alert, Icon } from "../ui/glass";
import { rememberKind, useLeaveGuard } from "../flow";
import { SourcePrompt } from "../capture/SourcePrompt";
import { useHideTabBar } from "../ui/scrollHide";
import { useServerWait } from "../waits";

/**
 * Step 4: one 360° walk-around video (L5).
 * Coverage ring = compass heading (DeviceOrientationEvent.alpha) bins visited while recording:
 * pointing the phone at the car while walking around it turns the phone ~360°.
 * Target 720p, ~30–60 s (RODI samples: 464×832…1280×720, 27–75 s).
 */
const BINS = 36;
/** Server analysis stages (job.progress "stage", see intake.AnalyzeOptions.Progress), in order. */
export const ANALYSIS_STEPS: Array<[string, string]> = [
  ["cues", "Recorriendo el vídeo"],
  ["keyframes", "Eligiendo fotogramas de cada lado"],
  ["proposals", "Buscando daños"],
  ["saving", "Guardando propuestas"],
];
/** Index of the current step; before any event the first one is running. */
export const stageIndex = (stage: string | null) => Math.max(0, ANALYSIS_STEPS.findIndex(([k]) => k === stage));
type Phase = "ready" | "recording" | "uploading" | "processing" | "error";

function useCoverage(active: boolean) {
  const [bins, setBins] = useState<Set<number>>(new Set());
  const [supported, setSupported] = useState<boolean | null>(null);
  useEffect(() => {
    if (!active) return;
    let seen = false;
    const h = (e: DeviceOrientationEvent) => {
      const a = (e as DeviceOrientationEvent & { webkitCompassHeading?: number }).webkitCompassHeading ?? e.alpha;
      if (a == null) return;
      seen = true;
      setSupported(true);
      const b = Math.floor((((a % 360) + 360) % 360) / (360 / BINS));
      setBins((s) => (s.has(b) ? s : new Set(s).add(b)));
    };
    window.addEventListener("deviceorientation", h);
    const t = setTimeout(() => !seen && setSupported(false), 2500);
    return () => {
      window.removeEventListener("deviceorientation", h);
      clearTimeout(t);
    };
  }, [active]);
  const reset = () => setBins(new Set());
  return { pct: Math.round((bins.size / BINS) * 100), supported, reset };
}

async function askOrientationPermission() {
  const DO = DeviceOrientationEvent as unknown as { requestPermission?: () => Promise<string> };
  if (typeof DO.requestPermission === "function") await DO.requestPermission().catch(() => "denied");
}

export function Walkaround() {
  const { id = "" } = useParams();
  const nav = useNavigate();
  const cap = useCapture();
  const video = useRef<HTMLVideoElement>(null);
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [rec, setRec] = useState<VideoRecording | null>(null);
  const [phase, setPhase] = useState<Phase>("ready");
  const [progress, setProgress] = useState(0);
  const [stage, setStage] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [camErr, setCamErr] = useState<string | null>(null);
  const [t0, setT0] = useState(0);
  const [now, setNow] = useState(0);
  const cov = useCoverage(phase === "recording");
  // Uploading and analysing the video is server time: it does not count toward the < 3 min goal.
  useServerWait(id, phase === "uploading" || phase === "processing");
  // Coming back with the arrows: a walk-around already uploaded is kept, not asked for again.
  const [hasVideo, setHasVideo] = useState(false);
  // A check-out records only this walk-around: once analysed it goes to the comparison with its check-in.
  const [checkout, setCheckout] = useState(false);
  const after = checkout ? `/i/${id}/comparar` : `/i/${id}/revision`;
  // The SSE stream replays the inspection's whole history (older videos, tyre jobs):
  // only events of the job this upload queued count.
  const jobId = useRef<number | null>(null);
  useEffect(() => {
    let live = true;
    api.getInspection(id).then((a) => {
      if (!live) return;
      setHasVideo(a.media.some((m) => m.kind === "WALKAROUND"));
      setCheckout(a.kind === "CHECKOUT");
      rememberKind(id, a.kind);
    }, () => {});
    return () => { live = false; };
  }, [id]);
  useLeaveGuard(
    phase === "recording" ? "Se está grabando la vuelta. Si sales ahora se pierde el vídeo. ¿Salir?" :
    phase === "uploading" ? "El vídeo se está subiendo. Si sales ahora puede que no se guarde. ¿Salir?" : null,
  );

  // Camera only opens once the receptionist picks it in the source prompt.
  const [camera, setCamera] = useState(false);
  // The capture stage (and its record/stop shutter) is on screen whenever camera is on.
  useHideTabBar(camera);
  useEffect(() => {
    if (!camera || !video.current) return;
    let cancelled = false;
    let h: PreviewHandle | null = null;
    cap.startPreview(video.current).then(
      (p) => {
        // Switched to upload or left while the camera was starting: release it at once.
        if (cancelled) return p.stop();
        h = p;
        setPreview(p);
      },
      (e: Error) => !cancelled && setCamErr(e.message),
    );
    return () => {
      cancelled = true;
      h?.stop();
      setPreview(null);
    };
  }, [cap, camera]);

  useEffect(() => {
    if (phase !== "recording") return;
    const t = setInterval(() => setNow(performance.now()), 250);
    return () => clearInterval(t);
  }, [phase]);

  // After upload: follow the job until the intake (damage proposals) is ready.
  useEffect(() => {
    if (phase !== "processing") return;
    const mine = (d: unknown) => jobId.current != null && (d as { job_id?: number }).job_id === jobId.current;
    return subscribe(id, {
      "job.progress": (d) => {
        if (!mine(d)) return;
        const st = (d as { stage?: string }).stage;
        if (st) setStage(st);
      },
      "intake.ready": (d) => mine(d) && nav(after),
      "job.failed": (d) => {
        if (!mine(d)) return;
        setErr((d as { error?: string }).error ?? "El análisis del vídeo ha fallado.");
        setPhase("error");
      },
    });
  }, [phase, id, nav, after]);

  async function start() {
    if (!preview) return;
    setErr(null);
    await askOrientationPermission();
    cov.reset();
    try {
      setRec(await cap.startRecording(preview));
      setT0(performance.now());
      setNow(performance.now());
      setPhase("recording");
    } catch (e) {
      setErr((e as Error).message);
    }
  }

  async function stop() {
    if (!rec) return;
    const f = await rec.stop();
    setRec(null);
    await upload(f);
  }

  async function upload(f: CapturedFile | null) {
    if (!f) return;
    setPhase("uploading");
    setProgress(0);
    try {
      jobId.current = (await api.uploadMedia(id, f, { kind: "WALKAROUND" }, setProgress)).job_id;
      setStage(null);
      setPhase("processing");
    } catch (e) {
      setErr((e as Error).message);
      setPhase("error");
    }
  }

  const secs = phase === "recording" ? Math.floor((now - t0) / 1000) : 0;
  const full = cov.pct >= 90;

  return (
    <section className="stack" style={{ ["--gap" as string]: "var(--sp-4)" }}>
      {!camera ? (
        (phase === "ready" || phase === "error") && (
          <SourcePrompt
            what="la vuelta 360°"
            hint="Camine despacio alrededor del coche, a 1–1,5 m, apuntando siempre a la carrocería."
            cameraLabel="Grabar con la cámara"
            cameraHint="Con anillo de cobertura"
            filesLabel="Subir un vídeo"
            filesHint="Vídeo ya grabado con otro móvil o cámara"
            onCamera={() => setCamera(true)}
            onFiles={async () => upload((await cap.pickFiles("video/*", false))[0] ?? null)}
          />
        )
      ) : (
      <div className="capture-stage">
        <video ref={video} muted autoPlay playsInline />
        <div className="capture-top">
          {phase === "recording" ? (
            <span className="pill-clear"><span className="rec-dot" /> REC {Math.floor(secs / 60)}:{String(secs % 60).padStart(2, "0")}</span>
          ) : (
            <span className="pill-clear">720p · 30–60 s</span>
          )}
        </div>
        {phase === "recording" && cov.supported !== false && (
          <div className="coverage ring-wrap" aria-label={`Vuelta cubierta: ${cov.pct} %`}>
            <div className="ring" style={{ ["--val" as string]: cov.pct, ["--ring-color" as string]: full ? "var(--success)" : "var(--accent)" }} />
            <span className="ring-label">{cov.pct}%</span>
          </div>
        )}
        <div className="capture-controls">
          {phase === "recording" ? (
            <button className="shutter shutter--rec is-recording" onClick={stop} aria-label="Detener grabación" />
          ) : (
            <button className="shutter shutter--rec" onClick={start} disabled={!preview || phase === "uploading" || phase === "processing"} aria-label="Empezar a grabar" />
          )}
        </div>
      </div>
      )}

      {phase === "recording" && (full ? (
        <Alert type="success" title="Vuelta completa">Detén la grabación cuando vuelvas al punto de partida.</Alert>
      ) : cov.supported === false ? (
        <Alert type="info" title="Sin brújula en este navegador">Da la vuelta completa y detén la grabación al volver al inicio.</Alert>
      ) : null)}

      {phase === "uploading" && (
        <div className="glass card card--sm stack" style={{ ["--gap" as string]: "var(--sp-2)" }}>
          <div className="row between"><b>Subiendo vídeo</b><span className="num muted">{Math.round(progress * 100)} %</span></div>
          <div className="progress"><span style={{ ["--val" as string]: progress * 100 }} /></div>
        </div>
      )}
      {phase === "processing" && (
        <div className="glass card card--sm stack" style={{ ["--gap" as string]: "var(--sp-2)" }}>
          <b>Analizando el vídeo…</b>
          {/* The analysis has a few long steps with no finer progress: name the step, never a frozen %. */}
          <div className="progress progress--indeterminate"><span /></div>
          <ol className="analysis-steps small" aria-label="Pasos del análisis">
            {ANALYSIS_STEPS.map(([k, label], i) => {
              const at = stageIndex(stage);
              return (
                <li key={k} className={i < at ? "is-done" : i === at ? "is-current" : ""} aria-current={i === at ? "step" : undefined}>
                  {i < at ? <Icon name="check" /> : <span className="step-dot" />} {label}
                </li>
              );
            })}
          </ol>
          <p className="small muted mb-0">Suele tardar 1–2 minutos. La IA solo propone: tú confirmas cada daño en la revisión.</p>
        </div>
      )}

      {hasVideo && phase === "ready" && (
        <Alert type="success" title="Vuelta ya grabada">El vídeo está guardado. Puedes ir a la revisión o grabar otra vuelta.</Alert>
      )}
      {camErr && <Alert type="warning" title="Cámara no disponible">{camErr}. Usa la cámara del sistema o sube un vídeo.</Alert>}
      {err && <Alert type="danger" title="Algo ha fallado">{err}</Alert>}

      <div className="actions-stack" style={{ marginTop: 0 }}>
        {(phase === "processing" || phase === "error" || (phase === "ready" && hasVideo)) && (
          <Link className="btn btn--filled btn--lg btn--block" to={after}>
            {checkout ? "Ver comparación con la entrada" : "Ir a la revisión"} <Icon name="chevron" />
          </Link>
        )}
        {camera && (phase === "ready" || phase === "error") && (
          <div className="grid grid-2" style={{ gap: "var(--sp-3)" }}>
            <button className="btn btn--lg" onClick={async () => upload(await cap.systemCamera("video"))}>
              <Icon name="camera" /> Cámara del sistema
            </button>
            <button className="btn btn--lg" onClick={async () => upload((await cap.pickFiles("video/*", false))[0] ?? null)}>
              <Icon name="upload" /> Subir desde galería
            </button>
          </div>
        )}
        {phase === "ready" && !hasVideo && !checkout && (
          <Link className="btn btn--plain btn--block" to={`/i/${id}/revision`}>Saltar (sin vídeo)</Link>
        )}
      </div>
    </section>
  );
}
