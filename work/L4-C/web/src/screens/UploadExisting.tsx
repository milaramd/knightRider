import { useState } from "react";
import { useCapture } from "../capture/CaptureProvider";
import { StubScreen } from "../components/StubScreen";

/** Tier 2: replay existing photos/videos (the 5 RODI sample videos, private test photos). */
export function UploadExisting() {
  const capture = useCapture();
  const [names, setNames] = useState<string[]>([]);
  return (
    <StubScreen title="Subir fotos o vídeo" level="platform">
      <button onClick={async () => setNames((await capture.pickFiles("image/*,video/*", true)).map((f) => f.name))}>
        Elegir archivos
      </button>
      <ul>{names.map((n) => <li key={n}>{n}</li>)}</ul>
    </StubScreen>
  );
}
