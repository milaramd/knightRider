# Level work packages (L1–L5)

**Process.** Each level has 3 independent agents (options A/B/C). Each designs and scaffolds a *different* solution, then writes `docs/03-levels/L<n>/<option>.md` and code on a branch-like copy. A reviewer merges the best option (or a hybrid) into `repo/` at the paths given below, and writes `docs/03-levels/L<n>/REVIEW.md` with the evaluation numbers.

## Common rules (all levels)

- Read `docs/00-context.md` and `docs/02-unified/ARCHITECTURE.md` first. The rulings there are binding.
- **Contract first:**
  - Output must validate against `repo/schemas/<x>.v1.json`. The Go types are in `repo/internal/schema/schema.go`.
  - Do not rename keys. To add an optional key, change the schema, the Go struct and `web/src/api/types.ts` in the same change.
- **Implement the Go interface** for your level. Replace the stub constructor (`NewDecoder`, `NewSidewallReader`, `NewMeasurer`, `NewEngine`/`NewRenderer`, `NewAnalyzer`/`NewComparer`). Keep the constructor signatures or update `cmd/rodi-grade` and `cmd/rodi-api` accordingly.
- **Python** is only in `repo/worker/rodi_worker/<module>.py`, behind the endpoint shapes in `internal/infer/client.go`.
  - The worker stays stateless: no DB, and no business logic (status, recommendations, L/R naming).
  - Add dependencies under the right extra in `worker/pyproject.toml`.
- **Data:**
  - RODI inputs stay in `/home/claude/rodi/_input` (read-only). Never copy media into the repo.
  - Put your own test captures in `repo/testdata/l<n>/` only if you made them (small, under 5 MB total). Otherwise put them outside the repo.
- **Done** means all of these:
  - `go build ./... && go vet ./... && go test ./...` pass;
  - `rodi-grade l<n>` runs on your sample set;
  - your doc reports **measured** numbers. Clearly label estimates as estimates.
- **Honesty:**
  - Never fabricate measurements.
  - AI-proposed damages are always `PENDING`.
  - Every level output carries `confidence` and `source`.
- Left/right is the vehicle frame (`side_convention: VEHICLE_DRIVER_SEAT`). See ARCHITECTURE §3.

Reviewer merge criteria, in priority order:
1. Score on the level's metric.
2. Robustness on bad photos (the jury's "qualitat tècnica").
3. Receptionist seconds per car.
4. Code size and clarity.
5. Dependencies and setup risk on the Arch laptop.

---

## L1 — Decode transcribed tyre code (100 pts, auto-graded)

**Goal.** Text such as `205/55 R16 91V DOT XXXX XXXX 3423` → `rodi.tyre.v1` with:
- width, aspect, construction (+ZR), rim;
- load index → kg (incl. dual `109/107`);
- speed symbol → km/h (incl. `(Y)`, bare `ZR`);
- flags (XL, RF/RFT, M+S, 3PMSF, C);
- DOT week/year → `manufactured_on` (Monday of the ISO week), `age_years`/`age_months` at `--ref-date`;
- `warnings[]` codes: `DOT_IN_FUTURE`, `DOT_WEEK_INVALID`, `PRE_2000_DOT`, `LOAD_INDEX_UNKNOWN`, `NO_DOT`, `SIZE_UNPARSED`, ….

**Interfaces.** Both are in `internal/tyrecode/tyrecode.go`:
- `Decoder.Decode(ctx, element, raw, ref)`;
- **`Scorer.Score(text, ref) (*TyreResult, float64)`**: L2 uses the L1 grammar to rank OCR candidates. It must handle partial strings (size only, DOT only) and return a plausibility in [0,1]:
  - all fields valid → high score;
  - load index consistent with width → bonus;
  - out-of-set values → penalty.

**Given:**
- `tables.go`: LI 60–126 → kg, speed symbols. Extend them only with values you can cite.
- `dot.go`: ISO week Monday, age, 4-digit DOT. Already tested.
- `testdata/l1/cases.json`: 20 cases with expected fields. `TestL1Cases` runs them automatically once the stub is replaced.

**Scoring.** Auto script; assume exact match per field. Target: 100% of `cases.json` plus your own 30+ adversarial strings, e.g. `205/55R1691V`, `205 55 16`, `DOT3423`, `R16C`, `LT245/75R16 120/116S`, `91 V`, lowercase, `O`/`0` confusion, trailing junk.

**Constraints.**
- Pure Go and deterministic, with no network.
- Never guess a load or speed value that isn't in the table: return null + warning.
- `confidence` = 1.0 for clean parses, lower when repair rules fired.

**Repo paths:**
- `internal/tyrecode/{decoder.go, scorer.go, normalize.go}` + tests;
- `web/src/lib/tyrecode.ts`, a live client-side preview port (optional; it can call `POST /api/v1/decode/tyre` instead).

**Options:**
- **A — Normaliser + one big anchored regex + table lookups.** Fastest to ship. Grammar fixes are regex edits. The scorer re-runs the regex on candidate repairs.
- **B — Hand-written tokenizer + field state machine.** Tokens: NUM, `/`, LETTER, `DOT`, `(`…`)`. Each field is recovered independently, so `Score` gets partial credit naturally. Better on noisy OCR. Include OCR-confusion repair tables by slot type (digit slot: `O→0 I→1 S→5 B→8 Z→2`).
- **C — Formal grammar (PEG via `pigeon`, or a parser-combinator) + candidate enumeration.** Enumerate repairs (≤ k edits) and score each against the grammar. Exposes `Candidates(text) []Scored` for L2. Heavier, but it is the strongest base for L2.

---

## L2 — Read the sidewall from a photo (200 pts, auto-graded)

**Goal.** 1..n photos of one tyre sidewall → `rodi.tyre.v1` (`level: 2`, `source: ocr | ocr+vlm | vlm`) with `candidates[]` and `fields_confidence{size, load_speed, dot}`.

**Interfaces:**
- Go: `tyrecode.SidewallReader.Read(ctx, element, images, ref)` in `internal/tyrecode/sidewall.go`. It calls `infer.Client.OCRSidewall`, then votes with `Scorer`.
- Worker: `POST /ocr/sidewall` → `{lines:[{text, score, variant, image, box}], timings_ms, warnings}` in `worker/rodi_worker/ocr.py`.

**Inputs.**
- Our capture protocol: a close-up of the size string inside the on-screen guide box, plus a close-up of the DOT oval, with the flash raking at 30–45° from 20–30 cm.
- The grader may send uncontrolled whole-wheel photos (Q5 in ARCHITECTURE §10).

**Scoring.** Auto script, probably exact match on the size code and/or DOT. Build `testdata/l2-local` (outside the repo if the photos are of RODI tyres) from **every tyre in the room**: 2 photos × flash/no-flash, with typed ground truth in `labels.csv`. Report:
- exact size-code accuracy;
- DOT week+year accuracy;
- per-field accuracy;
- seconds per image.

**Constraints.**
- Must work offline on CPU. The GPU is optional.
- The hosted VLM is allowed only behind `RODI_USE_CLOUD=1`, and its output must pass the L1 grammar.
- Never output a field the grammar rejects; null it and lower the confidence.
- The UI must show low-confidence fields in amber for a 5 s manual fix (`web/src/screens/SidewallCapture.tsx`).

**Repo paths:**
- `internal/tyrecode/sidewall.go`;
- `worker/rodi_worker/ocr.py` (+ `worker/rodi_worker/preprocess.py`);
- `web/src/screens/SidewallCapture.tsx` (overlay, torch, auto-shutter, decoded preview with ✓/Editar).

**Options:**
- **A — Classical preprocessing ensemble + RapidOCR, local CPU.**
  - Preprocess: gray → divide by Gaussian blur (σ≈25) → CLAHE → {flat, Sobel-magnitude emboss map, inverted, top-hat} × {−4°, 0°, +4°}.
  - RapidOCR (PP-OCR on ONNX) det+rec on each variant. Go votes with `Scorer`.
- **B — Geometry-first: wheel/ellipse fit → polar unwrap of the sidewall annulus → text detection on the straight strip → OCR.** This is robust to framing we don't control: whole-wheel shots and curved text. May use a small YOLO tyre/rim segmenter on the GPU, falling back to Hough/ellipse on CPU.
- **C — VLM-first with local cross-check.**
  - Send the full sidewall plus 2 zoom crops to Claude with a strict JSON schema. Ask it to return `null` instead of a guess.
  - The L1 grammar validates the answer. Local RapidOCR serves as a cross-check, and as the sole path when offline.
  - Measure how often the VLM "invents" a plausible `91V`.

---

## L3 — Tread depth, 3 zones (300 pts + tie-breaker, auto-graded vs depth gauge)

**Goal.** 1–3 photos of one tyre's tread → `rodi.tread.v1`:
- `inner_mm`, `center_mm`, `outer_mm` (0.1 mm);
- `mean_mm`, `min_mm`, `status`;
- `method`, `reference`, `confidence`;
- `zones[]` with `zone_assigned_by`;
- `debug_images[]`, an overlay with the measured edge lines. Always produce it; the jury trusts a visible line.

Scoring is from the brief: **mean error ≤ 0.5 mm earns full score; ≤ 1 mm earns partial. Lowest error breaks ties.**

**Interfaces:**
- Go: `tread.Measurer.Measure(ctx, tread.Request)` in `internal/tread/measure.go`. Use `tread.Finalize` (rounding/min/status), `tread.Calibration.Apply`, and `ZoneFromFilename`/`GroupKey` (already tested).
- Worker: `POST /tread/measure` (multipart images + `meta{method, zones[], debug}`) → `{method, zones:[{image, zone, mm, confidence, reference, debug_png_b64, warnings}]}` (raw, uncalibrated mm) in `worker/rodi_worker/tread.py`.

**Calibration protocol (shared by all options; this is the bottleneck, so start Saturday 09:00):**
- For each room tyre and each zone (inner/centre/outer main grooves), take 3 gauge readings and use the median.
- Capture with your protocol: 2 photos per tyre or per zone, by 2 different people, to test "no training".
- Store the data outside the repo: `calib-data/<tyre>/<zone>.jpg` + `labels.csv`.
- Fit gain/bias with leave-one-tyre-out cross-validation. Report:
  - MAE;
  - % ≤ 0.5 mm and % ≤ 1.0 mm;
  - Bland-Altman bias;
  - MAE for the < 3 mm range separately.
- Write `repo/calib/l3.json` (`[]tread.Calibration`).

**Zone semantics.**
- *Inner* = shoulder groove nearest the vehicle when mounted; *outer* = the sidewall side facing out.
- On a loose tyre, use RODI's answer (Q2). Otherwise default to "outer = the side with the DOT / size text facing the camera".
- Record how each zone was assigned in `zone_assigned_by`.

**Constraints.**
- A receptionist must be able to do it in ≤ 20 s per tyre with an object that costs ≤ €5 and can be printed or bought.
- If no reference is detected, fall through to the next method and lower the confidence. Never output a number from nothing; use null + a warning instead.
- The worker returns raw mm; Go applies calibration.

**Repo paths:**
- `internal/tread/measure.go` (+ `calib.go`);
- `worker/rodi_worker/tread.py` (+ `worker/rodi_worker/aruco.py`, etc.);
- printable assets in `repo/assets/l3/` (SVG/PDF of the card or stick);
- `web/src/screens/TreadCapture.tsx` (protocol overlay, in-browser marker detection optional);
- `calib/l3.json`.

**Options:**
- **A — Printed ArUco reference.**
  - **A1, tangent-profile card (default).**
    - Card: A6 card, 300 g/m², with 4 ArUco 4×4 markers (known 20 mm) and a magenta edge band. A white sheet behind the tread gives the backlight.
    - Capture: view along the tangent to the tread circle. The rib and groove silhouette lies in one plane with the card, so depth = rib-top line − groove-bottom, measured locally per groove with sub-pixel edges.
    - Zones: all grooves appear in one shot. Take 2 tangents per tyre and keep the max per groove; this avoids wear bars (TWI).
  - **A2, ArUco depth stick (variant).**
    - A laminated strip with its zero at the tip. Push it into each groove until it bottoms, photograph from the side, and read where the rib edge occludes it.
    - One photo per zone. Works on mounted rear wheels, where A1 is awkward.
  - Implement A1 first. Add A2 if A1 fails on mounted wheels.
- **B — €1 coin in the groove (nothing to print; uses the brief's hint).**
  - Push the coin edge-first into each groove and shoot face-on. The ellipse fit to the rim (Ø 23.25 mm) gives scale and tilt.
  - Depth = coin diameter − visible height above the occluding rib edge (chord/sagitta geometry), with a tilt correction from the ellipse aspect plus `DeviceOrientationEvent` pitch.
  - Also a binary gate: if the gold ring (~3.5 mm, per the brief) is visible, depth is below ~3.5 mm.
  - Expect ±0.5–1 mm. Prove or disprove that on the bench.
- **C — No reference object (the scenario where RODI shoots its own photos).**
  - Wear-bar-calibrated relative depth: detect TWI bars (1.6 mm) in a groove under raking light; monocular relative depth (Depth Anything V2/V3 on the GPU), or a shading/edge-width model, gives rib − bottom relative to bar − bottom.
  - Plus a VLM estimate as a voter.
  - Expect ±1–2 mm. Output `confidence ≤ 0.3`.
  - The value is having *a* number for uncontrolled photos, plus the illegal/OK flag.

**Acceptance.** The reviewer picks the method with the lowest cross-validated MAE on the bench set. It ships the second-best as the automatic fallback (`method` field says which ran). Option C stays as the last resort.

---

## L4 — Customer report (200 pts, jury)

**Goal.**
- `report.Engine.Build` turns per-wheel tread and tyre data into `rodi.report.v1`, and `report.Renderer` renders the customer page (`/r/{token}`) and a PDF.
- The brief's example (FL 4.8, FR 4.5, RL 2.7, RR 2.9) must yield "Cambiar el eje trasero".

**Rules (pure Go, table-tested, stable codes):**
- Per-wheel status comes from `min_mm` (traffic light in ARCHITECTURE §9).
- Axles:
  - any ILLEGAL → `AXLE_*_REPLACE_NOW` (URGENT, "no circular");
  - any CHANGE → `AXLE_*_REPLACE` (pairs);
  - any PLAN → `AXLE_*_PLAN` ("estimación" flag if months are given);
  - |left − right| > 2 mm on an axle → ADVICE.
- Wear pattern:
  - |inner − outer| > 1.5 mm → `ALIGNMENT_CHECK`;
  - centre < both shoulders by > 1 mm → `OVERINFLATION`;
  - shoulders < centre by > 1 mm → `UNDERINFLATION`.
- Age:
  - DOT ≥ 6 years → `TYRE_AGE_WARN`;
  - ≥ 10 years → `TYRE_AGE_REPLACE`.
- Mismatched size/load/speed on one axle → `AXLE_MISMATCH`.
- Two new tyres only → `NEW_TYRES_TO_REAR`.
- Every number shows its source badge ("medido por IA · confianza media" / "medido con profundímetro").

**Inputs:**
- in the app, the DB aggregate;
- in grading, `rodi-grade l4` with `rodi.report-input.v1` files (`internal/grade.LoadReportInput` already parses depths).

Add 6+ example inputs in `repo/testdata/l4/` (invented values, not RODI data) with expected recommendation codes.

**Scoring.** Jury: clarity for the customer, honesty, usefulness, how fast the receptionist can hand it over (QR / WhatsApp / print).

**Repo paths:**
- `internal/report/{rules.go, rules_test.go, render.go, templates/*.html}`;
- `web/src/screens/{CustomerReport,Deliver}.tsx`;
- Gotenberg client in `internal/report/pdf.go`.

**Options:**
- **A — "RODI document clone".**
  - Server-side `html/template` with print CSS, mirroring the header, tables and signature block of RODI's sample PDFs, plus a top-view car with 4 coloured tyre chips.
  - PDF via Gotenberg; the same HTML serves `/r/{token}`.
  - Maximises "the jury recognises their own format".
- **B — "Mobile-first customer page".**
  - React page at `/r/{token}` fed by `GET /api/v1/public/{token}`.
  - Content: an interactive car SVG, tap a tyre to see its 3-zone bars, a plain-language explanation of the traffic light, and "qué significa para mí".
  - PDF via print CSS (Gotenberg optional). QR on the Deliver screen.
- **C — "Explainer with constrained language".**
  - Same rules, plus bilingual es/ca sentences. An optional LLM rephrases the rule sentences, but every number and claim is templated and checked by a post-filter: any number not present in the input → reject the rephrase.
  - Adds the wear-pattern diagram and a labelled months-to-change estimate.
  - Must work with the LLM disabled.

---

## L5 — 360° video → shop intake sheet (400 pts, jury) + extra: check-in vs check-out

**Goal.** A walk-around video → `rodi.intake.v1`:
- damages with `part`, `side`, `position`, `zone_label_es`, `type`, `confidence`, `status=PENDING`, `t_start_s`/`t_end_s`;
- evidence (overview frame + crop + bbox) and a diagram point;
- `no_damage_parts`.

From that, the receptionist review UI (Confirmar / Pendiente / Descartar / Añadir / merge into `group_id`) and the RODI-style intake sheet. RODI's PDFs lack a diagram; ours has a top-view car with numbered pins.

**Interfaces:**
- `intake.Analyzer.Analyze(ctx, video, opts)`;
- `intake.Comparer.Compare(checkin, checkout)`;
- `intake.SheetRenderer`;
- `intake.Evaluate(gt, pred) Metrics`, implemented in `internal/intake/eval.go`;
- worker `POST /damage/detect` (frames + `meta`) → `{detections[], views[]}`.

Shared tools:
- `schema.Zones()`: `Label()` builds Spanish zone labels and `Anchor()` gives diagram points.
- Ground truth: `testdata/l5/*.gt.json` (sides corrected), loaded by `intake.LoadGT`.

**Evaluation rule.**
- A prediction matches a GT item if:
  - its side equals the GT side; for BOTH, either side counts;
  - its part ∈ {part} ∪ alt_parts;
  - its time interval overlaps a GT range ±2 s.
- `type` is ignored for matching, because the GT itself is often "picotazos o rayadas".
- Report per video: recall (overall, and on `pdf_status=CONFIRMED` items), precision, side accuracy, false positives per minute, and receptionist seconds to finalise.
- Expect modest numbers. Present them honestly.

**Constraints:**
- Side comes from the vehicle-frame rule (ARCHITECTURE §3), never from dataset L/R labels.
- Walk direction is free.
- Videos are 464–1280 px wide, wet or reflective, with parking lighting.
- Every AI item is PENDING.
- The whole review must fit within the < 3 min receptionist budget, together with the tyres.
- `RODI_USE_CLOUD=1` is required for any hosted model. Provide `RODI_REPLAY=1`, which serves cached worker/VLM outputs for the demo.
- `make demo-seed` must pre-process the 5 sample videos from `../_input` into the DB.

**Repo paths:**
- `internal/intake/{analyze.go, frames.go, views.go, dedup.go, eval.go, compare.go, sheet.go, templates/*.html}`;
- `worker/rodi_worker/damage.py` (+ `frames.py` if decoding is done there; PyAV/ffmpeg are acceptable);
- `web/src/screens/{Walkaround,Review,Compare}.tsx` and `web/src/components/CarDiagram.tsx` (SVG from `schemas/zones.json`);
- Makefile `demo-seed`.

**Options:**
- **A — VLM-first.**
  - Sample keyframes: sharpness + flow + pHash dedup → 24–60 frames.
  - Group them into view sectors. Viewpoint classification by the VLM itself ("which end of the car is on screen-left?"), cross-checked with a simple plate/wheel heuristic.
  - Per sector, send 3–6 frames to Claude with a strict JSON schema: `{part, side_hint, position, type, bbox, confidence, rationale}`.
  - Go then maps to the vehicle frame, deduplicates by (side, part) plus time proximity, and crops evidence.
  - Best recall on "obvious" GT items (jordi roof/hubcap/headlights, elisenda rear impact). Measure precision.
- **B — Local GPU models.**
  - YOLO11-seg trained on Carparts-seg gives part masks and viewpoint (part types only), with HMM/Viterbi smoothing of views over time.
  - YOLO11s-seg fine-tuned on CarDD (~1–2 h on the RTX 5070) gives damage candidates, with ByteTrack persistence over ≥ 2 frames.
  - Damage bbox ∩ part mask → part. A DINOv2 crop embedding does dedup and feeds the check-in/out matching.
  - Fully offline. Measure the recall drop on low-resolution, wet frames honestly.
- **C — Assisted and classical (the safety net, always partly merged).**
  - Keyframes + deterministic sectoring: plate detection marks front/rear, wheel ellipses mark the sides, the screen side of the front decides L/R, and signed optical flow gives the walk direction.
  - A sector strip UI where the receptionist taps a spot and picks one of 6 type chips; part, side and evidence crop fill themselves. Target ≤ 90 s per car.
  - Classical anomaly hints (reflection-line distortion for dents, top-hat blobs for chips) as low-confidence PENDING suggestions.
  - Check-in vs check-out: match keyframes per sector (ORB + RANSAC homography, ECC refine), then an SSIM-diff "possible new damage".

**Acceptance.** The reviewer always merges C's keyframe/sector/confirm UI and the intake sheet: it is the guaranteed demo. It then plugs in A or B (or both, behind a flag) as the proposal source, whichever has the better recall at ≥ 0.3 precision on the 5 GT videos. The extra (compare) ships if it works on a self-recorded check-in/check-out pair.
