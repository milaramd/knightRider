import type {
  CaptureCapabilities,
  CaptureProvider,
  CapturedFile,
  PreviewHandle,
  VideoRecording,
} from "./CaptureProvider";
import { assessQuality } from "./quality";

// ImageCapture is not in every TS DOM lib version; declare the bits we use.
interface ImageCaptureLike {
  takePhoto(settings?: Record<string, unknown>): Promise<Blob>;
}
declare global {
  interface Window {
    ImageCapture?: new (track: MediaStreamTrack) => ImageCaptureLike;
  }
}

/** Tier 1 + 2: browser capture. Requires a secure context (HTTPS) for the camera. */
export class WebCapture implements CaptureProvider {
  readonly kind = "web" as const;

  async capabilities(): Promise<CaptureCapabilities> {
    return {
      torch: false, // known only once a track is open (getCapabilities().torch)
      fullResStill: typeof window.ImageCapture === "function",
      video: typeof MediaRecorder !== "undefined",
      orientation: typeof DeviceOrientationEvent !== "undefined",
    };
  }

  async startPreview(video: HTMLVideoElement): Promise<PreviewHandle> {
    if (!window.isSecureContext) throw new Error("La cámara necesita HTTPS (ver deploy/arch-setup.md)");
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: false,
      video: { facingMode: "environment", width: { ideal: 3840 }, height: { ideal: 2160 } },
    });
    video.srcObject = stream;
    video.playsInline = true;
    try {
      await video.play();
    } catch (e) {
      // AbortError: a newer startPreview set another srcObject on this <video> (React StrictMode
      // double mount, quick re-entry). Not a camera failure: return the handle so the caller's
      // cleanup still stops this stream.
      if ((e as DOMException).name !== "AbortError") {
        stream.getTracks().forEach((t) => t.stop());
        throw e;
      }
    }
    const track = stream.getVideoTracks()[0];
    return {
      stream,
      async setTorch(on: boolean) {
        const caps = (track.getCapabilities?.() ?? {}) as { torch?: boolean };
        if (!caps.torch) return false;
        await track.applyConstraints({ advanced: [{ torch: on } as MediaTrackConstraintSet] });
        return true;
      },
      stop() {
        stream.getTracks().forEach((t) => t.stop());
        video.srcObject = null;
      },
    };
  }

  async takePhoto(preview: PreviewHandle): Promise<CapturedFile> {
    const track = preview.stream?.getVideoTracks()[0];
    if (!track) throw new Error("preview not running");
    let blob: Blob;
    if (window.ImageCapture) {
      blob = await new window.ImageCapture(track).takePhoto();
    } else {
      // Fallback (iOS Safari): grab the current video frame at track resolution.
      const s = track.getSettings();
      const canvas = document.createElement("canvas");
      canvas.width = s.width ?? 1920;
      canvas.height = s.height ?? 1080;
      const v = document.createElement("video");
      v.srcObject = new MediaStream([track]);
      await v.play();
      canvas.getContext("2d")!.drawImage(v, 0, 0, canvas.width, canvas.height);
      blob = await new Promise<Blob>((res, rej) =>
        canvas.toBlob((b) => (b ? res(b) : rej(new Error("toBlob failed"))), "image/jpeg", 0.95),
      );
    }
    return { blob, name: `photo-${Date.now()}.jpg`, mime: blob.type || "image/jpeg", quality: await assessQuality(blob) };
  }

  systemCamera(kind: "photo" | "video"): Promise<CapturedFile | null> {
    return this.pick(kind === "photo" ? "image/*" : "video/*", false, "environment").then((f) => f[0] ?? null);
  }

  async startRecording(preview: PreviewHandle): Promise<VideoRecording> {
    if (!preview.stream) throw new Error("preview not running");
    const mime = ["video/mp4", "video/webm;codecs=vp9", "video/webm"].find((m) => MediaRecorder.isTypeSupported(m)) ?? "";
    const rec = new MediaRecorder(preview.stream, { mimeType: mime || undefined, videoBitsPerSecond: 6_000_000 });
    const chunks: Blob[] = [];
    const started = performance.now();
    rec.ondataavailable = (e) => e.data.size && chunks.push(e.data);
    rec.start(1000);
    return {
      stop: () =>
        new Promise<CapturedFile>((resolve) => {
          rec.onstop = () => {
            const type = rec.mimeType || "video/webm";
            const blob = new Blob(chunks, { type });
            const ext = type.includes("mp4") ? "mp4" : "webm";
            resolve({ blob, name: `walkaround-${Date.now()}.${ext}`, mime: type, durationMs: performance.now() - started });
          };
          rec.stop();
        }),
      cancel: () => rec.state !== "inactive" && rec.stop(),
    };
  }

  pickFiles(accept: string, multiple: boolean): Promise<CapturedFile[]> {
    return this.pick(accept, multiple);
  }

  private pick(accept: string, multiple: boolean, capture?: "environment"): Promise<CapturedFile[]> {
    return new Promise((resolve) => {
      const input = document.createElement("input");
      input.type = "file";
      input.accept = accept;
      input.multiple = multiple;
      if (capture) input.setAttribute("capture", capture);
      input.onchange = () =>
        resolve(Array.from(input.files ?? []).map((f) => ({ blob: f, name: f.name, mime: f.type })));
      // Backing out of the camera or file picker fires "cancel" (no "change"); settle with
      // nothing so the promise does not hang. Older browsers never fire it, so callers
      // must still not raise busy flags before the file is returned.
      input.addEventListener("cancel", () => resolve([]));
      input.click();
    });
  }
}
