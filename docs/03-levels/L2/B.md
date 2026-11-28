# L2 — Option B: geometry first (wheel ellipse → polar unwrap → OCR on a straight strip)

Code: `/home/claude/rodi/work/L2-B/`, a private copy of `repo/`. Build state: `go build ./... && go vet ./... && go test ./...` passes, and `pytest` in `worker/` passes (4 tests).

## TL;DR (measured here)

| What | Result | Data |
|---|---|---|
| Wheel ellipse on **synthetic** tilted wheels | 18/18 with IoU ≥ 0.8. Median IoU 0.98, centre error ≤ 1.7 % R, tyre-edge scale error ≤ 0.02 | 18 renders: 3 tilts × 2 emboss levels × 3 resolutions |
| Wheel ellipse on **real RODI video frames** | Visual check: 10 of 14 frames on the right wheel. Hand-labelled IoU: 0.76 / 0.76 / 0.71 / 0.68 / 0.00 (median 0.71) | 14 frames (elisenda 0:44–0:52, bea 0:22, sergi 0:06, jordi 0:20/0:40, angel 0:05). 5 of them have hand-picked rim points (±10 px) |
| **Size code exact**, synthetic curved text, full pipeline (unwrap + direct, Go vote) | **16/18**. Load+speed 15/18. DOT week+year 14/18. All three fields 12/18 | same 18 renders |
| Same set, **direct OCR only** (no unwrap; the ablation baseline) | **2/18** size, 1/18 load+speed, 2/18 DOT | same |
| Same set, unwrap using **ground-truth geometry** (oracle) | 13/18 size, 15/18 load+speed, 14/18 DOT | same |
| **Real video frames, OCR** | **0/8 read.** All return `ok:false` with nulls, and nothing invented. Even with a hand-placed rim ellipse, RapidOCR detects no text | 8 frames |
| Time per image (CPU) | 14.6 s median for the full pipeline. Direct only: 4.8 s. Geometry alone: 0.4–1.7 s | **The box was shared with other agents (load average ≈ 23 on 2 CPUs), so all timings are inflated, probably 5–10×. This is an estimate, not measured on a quiet machine.** |

**The videos cannot be read, and that is a resolution limit, not a code bug.** In elisenda's close-up at 0:46, the clearest wheel frame in the dataset, the sidewall glyphs are about 5 px tall (464×832 video). The detector/recogniser needs roughly ≥ 20–25 px per glyph. The "LOW_RESOLUTION" warning fires on every video frame. The videos are only good for testing the **geometry**. OCR was measured on synthetic curved-text wheels. **No real tyre photo with typed ground truth exists on this box, so the real L2 accuracy is still unmeasured.**

## Approach

Option A (the preprocessing ensemble) assumes the text is roughly straight in the frame. That is only true for a close-up we framed ourselves. The grader may send uncontrolled whole-wheel photos (ARCHITECTURE §10 Q5). In those, the size code is curved along an arc and often upside down at the bottom of the wheel. PP-OCR's detector and recogniser are trained on straight text and fail on curved text. The synthetic ablation shows this: direct OCR reads 2/18, unwrap reads 16/18.

Option B therefore removes the curvature with geometry before OCR:

1. **Find the rim/tyre boundary ellipse** (CPU, OpenCV only, `preprocess.find_wheel`):
   - Downscale to ≤ 800 px, apply CLAHE, run Canny.
   - Split the contours into smooth arcs with consistent curvature sign. Spoke junctions break them.
   - `fitEllipse` on every long arc **and on every pair of arcs**. Pairs handle occlusion by spokes or the frame edge.
   - Score each candidate by **polarity support**: the fraction of the visible perimeter where the gradient is normal to the ellipse (cos ≥ 0.8) **and** intensity drops outward, i.e. bright metal inside and dark rubber outside. This rejects spoke edges and the tyre/background edge.
   - Refine with a polarity-aware edge re-fit.
   - Soft factors in the score: dark-ring contrast, visible fraction, size, and the spoke-texture variance inside the ellipse.
   - Find the tyre outer edge as the strongest dark→bright step on the median radial profile, between 1.15× and 1.85× the rim.
2. **Affine-rectified polar unwrap** (`preprocess.unwrap_annulus`). Under weak perspective, the sidewall's concentric circles map to concentric ellipses of the same shape: p(s,t) = c + R(φ)·[a·s·cos t, b·s·sin t].
   - One `cv2.remap` produces a strip: rows run from the tyre edge (top) down to the rim (bottom), and columns go clockwise from the screen-top of the wheel. Text written tops-outward therefore comes out upright, reading left to right.
   - A 15 % wrap margin keeps text that crosses the seam whole.
   - Columns that fall outside the photo are masked.
3. **Enhance + tile.**
   - Contrast: divide by a Gaussian blur (σ ≈ H/3), then CLAHE. An inverted variant is available behind `RODI_L2_VARIANTS=flat,inv`.
   - Both orientations are processed: `out` (tops outward) and `in` (the strip rotated 180°, for text written with tops toward the hub).
   - The very wide strip is cut into tiles 8 strip-heights wide with 50 % overlap. The overlap is larger than the longest string, about 1.7 H. The tiles are stacked into **one mosaic → one RapidOCR call** per variant.
   - Detections touching a tile border are dropped, because the neighbouring tile holds the whole string. Duplicates from overlapping tiles are merged, and lines are emitted in strip order.
4. **Direct path, always run**: the same OCR on the unwarped, flattened image. This covers our own close-up capture protocol, where no ellipse is visible. Go votes across both paths, so B never does worse than "plain OCR".
5. **Go voting** (`internal/tyrecode/sidewall.go`, ARCHITECTURE ruling #4):
   - Candidates are every line, plus windows of up to 3 consecutive lines from the same (image, variant). This joins `205/55R16` with `91V`, and `DOT … 3423`.
   - The grammar `Scorer` scores each candidate.
   - Votes are cast **per field** (size, load+speed, DOT), with **one vote per (image, variant) group**, so joined windows can't stuff the ballot.
   - `fields_confidence` = winner's vote share × best single OCR×grammar score. This is a heuristic and is not calibrated.
   - A field the grammar rejects stays `null`. If no size is found, the result is `ok:false` with "no tyre size code read".
6. **Optional GPU segmenter** (`preprocess.segment_wheel`): if `RODI_WHEEL_SEG_MODEL` points to a YOLO-seg model with a `rim` class and ultralytics is installed, the rim mask goes to `fitEllipse` and the CPU path is skipped. **It is stubbed: no model exists, and none could be trained here (no GPU, no labelled data).**

## Capture protocol (receptionist)

B is built to cope with poor framing, but the protocol still decides the score:

1. Stand **about 1 m in front of the wheel**, phone roughly parallel to the wheel. Fill about 60–80 % of the frame with the whole tyre. With a 12 MP still (4000 px wide), that gives about 25–35 px glyphs on a 16" tyre. Video frames, even at 1080p, are not enough.
2. **Turn the torch on.** It gives raking light on black-on-black embossing. If the lot is sunny, step around so the sun rakes across the sidewall.
3. Take a second close-up of the **DOT oval**. The DOT is often on the inner side only; if so, the app says so and the receptionist types it (manual fallback).
4. Check the decoded preview. Amber fields (confidence < 0.5) get a 5-second edit.

About 20–30 s per wheel. Option A's guide box can be shown as an alternative overlay. B also accepts that shot, through the direct path.

## Files changed (all in `work/L2-B/`)

Level-owned:
- `worker/rodi_worker/preprocess.py` (**new**): wheel ellipse detection, tyre-edge search, unwrap, enhance, tiling, the seg stub, the debug overlay.
- `worker/rodi_worker/ocr.py` (replaced the stub): the unwrap + direct pipeline and RapidOCR, plus env knobs: `RODI_L2_MODE=both|unwrap|direct`, `RODI_L2_VARIANTS`, `RODI_L2_MIN_WHEEL_SCORE` (default 0.6), `RODI_L2_DEBUG_DIR`, and the eval-only `RODI_L2_ORACLE_GEOMETRY`.
- `internal/tyrecode/sidewall.go` (**new**): `SidewallReader`: candidate joining, per-field group voting, `rodi.tyre.v1` with `candidates[]` and `fields_confidence`.
- `internal/tyrecode/grammar_shim.go` (**new, temporary**): a minimal size/load-speed/DOT grammar with OCR-confusion repair. It is used **only while the L1 Decoder doesn't implement `Scorer`**; `NewSidewallReader` switches to L1's Scorer automatically. Delete it when L1 merges.
- `internal/tyrecode/sidewall_test.go` (**new**): shim cases, joining/voting with a fake worker, the nothing-read → nulls case, and the DOT-vs-load-speed regression.
- `worker/tests/synth_sidewall.py`, `worker/tests/eval_l2b.py`, `worker/tests/test_l2b_geometry.py` (**new**).
- `worker/tests/data/l2b_rim_points.json` (**new**, 1 KB): hand-picked rim points for 5 RODI frames. It holds coordinates only, no media.

Shared-file changes (minimal):
- `internal/tyrecode/tyrecode.go`: removed the L2 stub (`stubSidewall`, the stub `NewSidewallReader`). The constructor signature is unchanged and now lives in `sidewall.go`.
- `internal/infer/client.go`: added an optional `OCRResponse.Geometry []OCRGeometry` (`json:"geometry,omitempty"`), which gives the wheel ellipse per image for a UI overlay and debugging. It is backward compatible.
- No schema change. `tyre.v1` already has `candidates`/`fields_confidence`. No change to `pyproject.toml`: the `ocr` extra (rapidocr + onnxruntime) was already declared, and the PP-OCR ONNX models ship inside the wheel, so nothing is downloaded at runtime.

Not done: `web/src/screens/SidewallCapture.tsx` is still the scaffold stub. TODO: overlay `geometry[].wheel` (ellipse) on the preview, and show "acércate / más luz" when `LOW_RESOLUTION` or `NO_WHEEL_GEOMETRY` is returned.

## How to run

```bash
cd work/L2-B/worker && uv sync --extra ocr --extra dev
uv run uvicorn rodi_worker.main:app --port 8090            # RODI_L2_DEBUG_DIR=/tmp/dbg to dump strips + overlays
cd .. && go run ./cmd/rodi-grade l2 --in PHOTOS/ --out out/l2 --ref-date 2026-11-28 --worker http://127.0.0.1:8090

# evaluation
uv run python tests/synth_sidewall.py --out /tmp/l2b/synth --n 18 --seed 7
uv run python tests/eval_l2b.py geom --synth /tmp/l2b/synth --real-gt tests/data/l2b_rim_points.json --frames <frames dir>
uv run python tests/eval_l2b.py score --labels /tmp/l2b/synth/labels.csv --out out/l2 -v
uv run pytest -q tests
```

Frames for the geometry test: `ffmpeg -ss 46 -i _input/videos-360/elisenda.mp4 -frames:v 1 eli_46.png` (likewise 44–52, `bea` 22, `sergi` 6, `jordi` 20/40, `angel` 5).

## Measured results in detail

**Synthetic set.** Built by `synth_sidewall.py`, seed 7, n=18:
- Each render is a frontal wheel: bright 5-spoke rim, dark rubber, and text tops-outward around the tyre (size + load/speed, `DOT xxxx WWYY`, a brand).
- The text is an **embossed height map** lit from one side, i.e. black-on-black, with albedo +3…8 and two emboss strengths.
- Then: squash 1.0/0.8/0.6 (tilt), rotation ±15°, blur, noise, JPEG, and scale 1.0/0.6/0.35 (output 1600×1200 / 960×720 / 560×420).
- Glyph height is about 0.085 R, which is 26 / 15 / 9 px.

**These renders are cleaner than real rubber** (no dirt, wear, tread or sun glare). Treat the numbers as "the pipeline works", not as expected real accuracy.

| Mode | size | load+speed | DOT | all 3 | median s/img (contended CPU) |
|---|---|---|---|---|---|
| B default (auto geometry + direct, vote) | **16/18** | 15/18 | 14/18 | 12/18 | 14.6 |
| direct OCR only | 2/18 | 1/18 | 2/18 | 0/18 | 4.8 |
| unwrap with GT geometry, no direct | 13/18 | 15/18 | 14/18 | 12/18 | 6.4 |

- Size accuracy by factor (default mode): emboss strong 9/9, weak 7/9; scale 1.0 6/6, 0.6 6/6, **0.35 4/6**; squash 1.0 6/6, 0.8 5/6, 0.6 5/6. The misses are OCR digit errors (`215/50` for `215/60`) and the smallest renders (9 px glyphs).
- The automatic geometry beat the oracle, 16 vs 13. With n=18 that difference is noise, partly from the extra direct path and partly from the tyre band chosen. **Geometry is not the bottleneck on synthetic data; OCR at small glyph sizes is.**
- Two bugs were found and fixed by this evaluation:
  - Overlapping tiles produced fragments such as `235/35R19 /35R19 82Y`. Fixed with border-drop + merge: all-field accuracy went from 9/18 to 12/18.
  - The DOT parser took `1007` (a misread `100T`) as the DOT date. The DOT date is now limited to the 4 tokens after `DOT`, and votes are one per group.

**Real frames, geometry.** 14 frames, judged visually from the overlays in `RODI_L2_DEBUG_DIR`:
- **Accepted** (score ≥ 0.6): 11 frames. **10** of them are on the right wheel: angel_5, bea_22, sergi_6, and elisenda 45/46/47/49/50/51/52. elisenda_48 is wrong.
- **Rejected** (score < 0.6): 3 frames. Two are true rejects: jordi_20 (hubcap in a dark garage, 0.57) and jordi_40 (black steel wheel, 0.43); both are false ellipses that the threshold discards. The third, elisenda_44 (0.56), is roughly on the wheel but rejected.

Against hand-labelled rims (5 frames, points accurate to about ±10 px, so IoU ≈ 0.85 is the realistic ceiling):

| frame | IoU | centre err / R |
|---|---|---|
| bea_22 | 0.76 | 0.02 |
| sergi_6 | 0.76 | 0.01 |
| eli_52 | 0.71 | 0.27 |
| eli_46 | 0.68 | 0.37 |
| jordi_20 | 0.00 | — |

The elisenda errors share one cause: in low sun, the **lit tread shoulder** also reads as "bright inside, dark outside". It is a better-supported ellipse about 1.2× the rim, and it wins. A nesting rule ("prefer a concentric smaller ellipse") fixed elisenda but pushed sergi onto a spoke circle, so it was reverted. See TODOs.

**Real frames, OCR.** `rodi-grade l2` on 8 frames gave 0 ok, 8 `ok:false`, with every field `null` and `confidence` 0. For eli_46 the unwrap was re-run with a hand-placed rim ellipse: RapidOCR found no text box. The 4× crop shows "text-like" texture at about 5 px glyph height, which cannot be read.

**Not measurable here:**
- Real sidewall accuracy: no tyre photos with typed labels.
- The VLM fallback: no API key, and it is not in B's scope.
- The GPU segmenter: no GPU, no model.
- Real CPU timing: the box was shared at load ≈ 23.
- True perspective error at close range.

## Failure modes

1. **Low resolution.** Glyphs under about 15 px fail. Every video frame is in this class. The worker emits `LOW_RESOLUTION`; the UI must ask for a still photo, closer.
2. **Tread shoulder taken for the rim** in sunny, oblique close-ups. The strip then samples the tread or road instead of the sidewall, OCR returns nothing, and the direct path still runs. Detectable: `s_tyre` null, or a large ellipse touching the frame.
3. **Dark rims, hubcaps, black steel wheels** (jordi). There is no bright→dark rim edge, so the score falls below the threshold and only the direct path runs.
4. **Strong perspective** (phone < 50 cm from the tyre). The affine model is then wrong by several px at the far side, and the text in the strip curves. TODO: rectify with a homography from the rim and tyre conics.
5. **Text tops-inward or mirrored.** The 180° orientation covers tops-inward. Mirrored text doesn't exist on tyres.
6. **OCR digit confusions** (`5↔6`, `0↔8`, `T↔7`). The grammar repairs letters in digit slots but cannot repair a valid wrong digit (`215/50` vs `215/60`). This needs ≥ 2 photos or variants that disagree, and the amber UI.
7. **DOT on the hidden side.** The result is `NO_DOT` → manual entry.

## Effort remaining (estimate)

| Item | h |
|---|---|
| Tread-shoulder vs rim disambiguation: joint two-ellipse model (rim + tyre outer at ratio 1.25–1.8, opposite polarities), test on the 14 frames | 3 |
| Collect real sidewall set (every tyre in the room, 2 photos × flash/no-flash, `labels.csv`) and tune thresholds / variants on it | 2 (Saturday) |
| Swap shim → L1 `Scorer` after L1 merge, re-run tests | 0.5 |
| SidewallCapture.tsx: ellipse overlay from `geometry`, resolution/lighting hints, amber fields | 3 |
| Optional: YOLOv8n-seg rim/tyre model (label ~150 frames + public wheel sets, train on the RTX 5070) | 4–6 |
| Homography rectification for close shots | 2 |

## What the owner must do on the laptop

1. `cd worker && uv sync --extra ocr`. The PP-OCR ONNX models ship in the rapidocr wheel, so no download is needed. Run `pytest` and `go test ./...`.
2. Time one 12 MP photo on an idle CPU. Expect a few seconds, but it was not measured here. Set `RODI_L2_VARIANTS=flat,inv` if time allows.
3. On Saturday, **shoot the labelled sidewall set** and run `rodi-grade l2` + `eval_l2b.py score`. That is the first real accuracy number for B, and the one to compare against options A and C.
4. Ask RODI Q5: are the L2 photos close-ups or whole wheels? If close-ups only, B's geometry adds little over A, and the direct path carries the score. If whole wheels, B's unwrap is the main advantage (16/18 vs 2/18 on curved synthetic text).
5. Optional: train the seg model and export it to `RODI_WHEEL_SEG_MODEL`.
