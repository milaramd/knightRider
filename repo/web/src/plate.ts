/** Plate reading on the new-inspection screen: what to put in the field and which
 *  alternatives to offer, from POST /api/v1/plate/read. */

export interface PlateCandidate {
  plate: string; // "1234 BCD" or "B 1234 XY"
  confidence: number; // 0..1
  format: "current" | "provincial";
}

export interface PlateReading {
  candidates: PlateCandidate[];
  raw_lines: string[];
  elapsed_ms: number;
}

/** Below this the best guess still fills the field, but alternatives are shown. */
const SURE = 0.75;
/** An alternative is worth a chip when it scores at least this share of the best. */
const CLOSE = 0.6;

/** best: what to write in the field (null = nothing read). others: tappable chips,
 *  only when the reading is not clear-cut. */
export function plateChoices(r: PlateReading): { best: string | null; others: string[] } {
  const [top, ...rest] = r.candidates;
  if (!top) return { best: null, others: [] };
  const others = rest
    .filter((c) => top.confidence < SURE || c.confidence >= top.confidence * CLOSE)
    .map((c) => c.plate)
    .slice(0, 3);
  return { best: top.plate, others };
}

/** Phone photos are 3-12 MB; the OCR does not need more than ~2.5k px, and a smaller
 *  upload is what makes the reading feel instant. Falls back to the original. */
export async function shrinkPhoto(blob: Blob, maxSide = 2560): Promise<Blob> {
  try {
    const bmp = await createImageBitmap(blob);
    const scale = maxSide / Math.max(bmp.width, bmp.height);
    if (scale >= 1) return blob;
    const canvas = new OffscreenCanvas(Math.round(bmp.width * scale), Math.round(bmp.height * scale));
    canvas.getContext("2d")!.drawImage(bmp, 0, 0, canvas.width, canvas.height);
    return await canvas.convertToBlob({ type: "image/jpeg", quality: 0.9 });
  } catch {
    return blob;
  }
}
