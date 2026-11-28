/**
 * Capture abstraction. Screens only talk to `useCapture()`; they never touch
 * getUserMedia, <input capture> or Capacitor directly. Tier ranking (owner):
 *   1. mobile web capture (WebCapture: getUserMedia + ImageCapture, MediaRecorder)
 *   2. upload of existing files (pickFiles — same provider, both tiers)
 *   3. Android APK via Capacitor (NativeCapture) — same TS app, chosen at runtime.
 */
import { createContext, useContext, useMemo, type ReactNode } from "react";
import { WebCapture } from "./web";
import { NativeCapture, isNativePlatform } from "./native";

export type CaptureKind = "SIDEWALL" | "TREAD" | "WALKAROUND" | "PLATE";

export interface CapturedFile {
  blob: Blob;
  name: string;
  mime: string;
  width?: number;
  height?: number;
  durationMs?: number;
  /** Client-side quality gate result, sent as media.quality. */
  quality?: QualityReport;
}

export interface QualityReport {
  blurVar?: number; // Laplacian variance on a 320 px downscale
  clippedLow?: number; // fraction of pixels <= 5
  clippedHigh?: number; // fraction of pixels >= 250
  forced?: boolean; // receptionist pressed "Usar igualmente"
}

export interface CaptureCapabilities {
  torch: boolean;
  fullResStill: boolean; // ImageCapture.takePhoto or native plugin
  video: boolean;
  orientation: boolean; // DeviceOrientationEvent for the 360° coverage ring
}

export interface PreviewHandle {
  stream?: MediaStream;
  setTorch(on: boolean): Promise<boolean>;
  stop(): void;
}

export interface VideoRecording {
  stop(): Promise<CapturedFile>;
  cancel(): void;
}

export interface CaptureProvider {
  readonly kind: "web" | "native";
  capabilities(): Promise<CaptureCapabilities>;
  /** Live viewfinder into a <video> element (overlays are drawn by the screen). */
  startPreview(video: HTMLVideoElement): Promise<PreviewHandle>;
  /** Full-resolution still from the running preview. */
  takePhoto(preview: PreviewHandle): Promise<CapturedFile>;
  /** System camera app (<input capture>): best raw quality, no live overlay. */
  systemCamera(kind: "photo" | "video"): Promise<CapturedFile | null>;
  startRecording(preview: PreviewHandle): Promise<VideoRecording>;
  /** Tier 2: pick existing photos/videos from the device. */
  pickFiles(accept: string, multiple: boolean): Promise<CapturedFile[]>;
}

const CaptureContext = createContext<CaptureProvider | null>(null);

export function CaptureProviderRoot({ children }: { children: ReactNode }) {
  const provider = useMemo<CaptureProvider>(
    () => (isNativePlatform() ? new NativeCapture(new WebCapture()) : new WebCapture()),
    [],
  );
  return <CaptureContext.Provider value={provider}>{children}</CaptureContext.Provider>;
}

export function useCapture(): CaptureProvider {
  const c = useContext(CaptureContext);
  if (!c) throw new Error("useCapture outside CaptureProviderRoot");
  return c;
}
