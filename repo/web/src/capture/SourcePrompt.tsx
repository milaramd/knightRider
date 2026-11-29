import { Icon } from "../ui/glass";

/**
 * Asked before any capture screen opens the camera: shoot live, or upload files
 * already taken (another phone, a camera, RODI sample videos). Replaces the old
 * standalone "Subir fotos o vídeo" entry on Home, so every flow offers both.
 */
export function SourcePrompt({
  what,
  hint,
  cameraLabel = "Usar la cámara",
  cameraHint = "Con guía en pantalla",
  filesLabel,
  filesHint = "Galería, archivos o Drive",
  busy = false,
  onCamera,
  onFiles,
}: {
  /** What is about to be captured, e.g. "las 2 fotos del flanco". */
  what: string;
  /** Short instructions shown under the question, e.g. how to walk around the car. */
  hint?: string;
  cameraLabel?: string;
  cameraHint?: string;
  filesLabel: string;
  filesHint?: string;
  busy?: boolean;
  onCamera: () => void;
  onFiles: () => void;
}) {
  return (
    <div className="glass card card--sm source-prompt">
      <p className="mb-0"><b>¿Cómo quieres añadir {what}?</b></p>
      {hint && <p className="small muted mb-0">{hint}</p>}
      <ul className="list">
        <li>
          <button type="button" className="list-item glass-inset" onClick={onCamera} disabled={busy} autoFocus>
            <span className="icon-tile"><Icon name="camera" /></span>
            <span className="grow">
              <b>{cameraLabel}</b>
              <span className="meta">{cameraHint}</span>
            </span>
            <Icon name="chevron" />
          </button>
        </li>
        <li>
          <button type="button" className={`list-item glass-inset ${busy ? "is-loading" : ""}`} onClick={onFiles} disabled={busy}>
            <span className="icon-tile"><Icon name="upload" /></span>
            <span className="grow">
              <b>{filesLabel}</b>
              <span className="meta">{busy ? "Subiendo…" : filesHint}</span>
            </span>
            <Icon name="chevron" />
          </button>
        </li>
      </ul>
    </div>
  );
}
