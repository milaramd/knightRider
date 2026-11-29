import { useEffect, useState, type RefObject } from "react";
import { useCapture, type PreviewHandle } from "../capture/CaptureProvider";

/** Live camera into `video` while `live`; released when it turns off or the screen unmounts
 *  (same lifecycle as the capture screens). `torch` asks for the torch once it starts. */
export function usePreview(video: RefObject<HTMLVideoElement | null>, live: boolean, torch = false) {
  const cap = useCapture();
  const [preview, setPreview] = useState<PreviewHandle | null>(null);
  const [torchOn, setTorchOn] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    if (!live || !video.current) return;
    let cancelled = false;
    let h: PreviewHandle | null = null;
    setError(null);
    cap.startPreview(video.current).then(async (p) => {
      if (cancelled) return p.stop();
      h = p;
      setPreview(p);
      if (torch) {
        const on = await p.setTorch(true);
        if (!cancelled) setTorchOn(on);
      }
    }, (e: Error) => !cancelled && setError(e.message));
    return () => {
      cancelled = true;
      h?.stop();
      setPreview(null);
      setTorchOn(false);
    };
  }, [cap, live, video, torch]);
  async function toggleTorch() {
    if (preview) setTorchOn(await preview.setTorch(!torchOn));
  }
  return { cap, preview, error, torchOn, toggleTorch };
}
