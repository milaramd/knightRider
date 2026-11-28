import type {
  CaptureCapabilities,
  CaptureProvider,
  CapturedFile,
  PreviewHandle,
  VideoRecording,
} from "./CaptureProvider";

/**
 * Tier 3 (optional): Android APK via Capacitor wrapping this same app.
 * Capacitor packages are NOT dependencies of the web build; this file only
 * detects the runtime bridge. When the APK work starts (Saturday evening at
 * the earliest), add @capacitor/core + a camera plugin and implement the
 * methods below; until then every call delegates to the web provider, which
 * works inside the Android WebView too.
 */
interface CapacitorGlobal {
  isNativePlatform?: () => boolean;
}

export function isNativePlatform(): boolean {
  const cap = (globalThis as { Capacitor?: CapacitorGlobal }).Capacitor;
  return !!cap?.isNativePlatform?.();
}

export class NativeCapture implements CaptureProvider {
  readonly kind = "native" as const;
  constructor(private readonly fallback: CaptureProvider) {}

  async capabilities(): Promise<CaptureCapabilities> {
    // TODO(APK): native camera preview gives torch + full-res stills everywhere.
    return this.fallback.capabilities();
  }
  startPreview(video: HTMLVideoElement): Promise<PreviewHandle> {
    return this.fallback.startPreview(video);
  }
  takePhoto(preview: PreviewHandle): Promise<CapturedFile> {
    return this.fallback.takePhoto(preview);
  }
  systemCamera(kind: "photo" | "video"): Promise<CapturedFile | null> {
    return this.fallback.systemCamera(kind);
  }
  startRecording(preview: PreviewHandle): Promise<VideoRecording> {
    return this.fallback.startRecording(preview);
  }
  pickFiles(accept: string, multiple: boolean): Promise<CapturedFile[]> {
    return this.fallback.pickFiles(accept, multiple);
  }
}
