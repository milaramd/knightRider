import type { QualityReport } from "./CaptureProvider";

/** Gray-level Laplacian variance + clipping on a ~320 px downscale (~5 ms). Thresholds are calibrated Saturday. */
export function qualityFromImageData(img: ImageData): QualityReport {
  const { width: w, height: h, data } = img;
  const g = new Float32Array(w * h);
  let low = 0;
  let high = 0;
  for (let i = 0; i < w * h; i++) {
    const y = 0.299 * data[i * 4] + 0.587 * data[i * 4 + 1] + 0.114 * data[i * 4 + 2];
    g[i] = y;
    if (y <= 5) low++;
    else if (y >= 250) high++;
  }
  let sum = 0;
  let sum2 = 0;
  let n = 0;
  for (let y = 1; y < h - 1; y++) {
    for (let x = 1; x < w - 1; x++) {
      const i = y * w + x;
      const lap = g[i - w] + g[i + w] + g[i - 1] + g[i + 1] - 4 * g[i];
      sum += lap;
      sum2 += lap * lap;
      n++;
    }
  }
  const mean = n ? sum / n : 0;
  return { blurVar: n ? sum2 / n - mean * mean : 0, clippedLow: low / (w * h), clippedHigh: high / (w * h) };
}

export async function assessQuality(blob: Blob, target = 320): Promise<QualityReport> {
  try {
    const bmp = await createImageBitmap(blob);
    const scale = target / Math.max(bmp.width, bmp.height);
    const w = Math.max(1, Math.round(bmp.width * scale));
    const h = Math.max(1, Math.round(bmp.height * scale));
    const canvas = new OffscreenCanvas(w, h);
    const ctx = canvas.getContext("2d")!;
    ctx.drawImage(bmp, 0, 0, w, h);
    return qualityFromImageData(ctx.getImageData(0, 0, w, h));
  } catch {
    return {};
  }
}
