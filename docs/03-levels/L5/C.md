# L5 · Option C: assisted review with a classical safety net

Code: `/home/claude/rodi/work/L5-C/`, a copy of `repo/`. Status: `go build`, `go vet` and `go test ./...` pass; `npx tsc --noEmit`, `vite build` and the worker's `pytest` (5 tests) pass.

## 1. Approach

Option C makes **no attempt to detect damage**. It does four things deterministically and leaves the judgement to the receptionist:

1. **Keyframes.** For every sector, the sharpest one or two frames (Laplacian variance, at least 1 s apart), written as JPEGs by `ffmpeg`.
2. **Eight-sector mapping in the vehicle frame**, using classical cues only: licence plate, tail-light red, and optical flow. The walk direction is not forced.
3. **Tap to add.** The receptionist taps the damaged spot on a keyframe. Part, side and position fill themselves, and the evidence frame and bbox come from the tap. One more tap on a type chip adds the item. Every item can be set to Confirmado, Pendiente or Descartar, and can be merged into one incident (`group_id`).
4. **RODI-style intake sheet** (HTML, with PDF through Gotenberg), plus **check-in vs check-out compare**.

Options A and B plug in later through `intake.ProposalSource`. Their proposals are always forced to `PENDING`/`AI`, then deduplicated and shown in the same review UI.

## 2. Capture protocol (receptionist)

1. Record one walk-around in **either direction**. Suggest starting at the front. Keep the whole car in frame where possible, about 1–2 m away, for 30–75 s. Plates should be visible when passing the front and the rear, because they anchor which end is which.
2. Upload. The analysis runs: the worker computes cues (~1× video length on CPU), then Go maps sectors and extracts keyframes.
3. **Review**, with a target under 90 s:
   - Swipe the sector strip. Its labels are colour-coded (blue = IZQ, red = DER, grey = front or rear).
   - Tap the damage, then tap a type chip (Rayada / Rozadura / Golpe / Picotazo / Grieta / Otro). The side and part buttons are pre-filled and can be changed in the same sheet.
   - Tap **Confirmado** on the items checked on the car. Use **Unir…** to mark several items as "mismo golpe".
   - Tap **Hoja de entrada** to get the sheet, ready to print and sign.
4. A tap on the diagram also works, for damage not visible in any keyframe. Its part and side come from the nearest anchor.

## 3. Algorithm

### Worker cues
`worker/rodi_worker/frames.py`, `POST /video/cues`, sampled at 4 fps on an upright 240 px frame. OpenCV applies the rotation side-data; this was checked on bea and sergi, which are stored 1280×720 with −90°. Per sample, the worker returns:

- **`flow_dx`**: Farnebäck flow in the lower 60% of the frame, as the median over textured pixels only (gradient in the top 20%). Plain concrete and dark paint would otherwise pull the median to 0; this broke jordi and bea in the first version.
- **`flow_bg_dx`**: the same measure on the top 25% (background).
- **`plate`**: a tilt-tolerant glyph-grouping detector on a 480 px frame. The pipeline is black-hat → glyph-shaped components → union of aligned, similar-height neighbours → at least 4 in a row → bright background (relative to the frame median, so dark garages work) → plain margins above and below. The margin check removed the car-wash grating false positives in angel.
- **`red_frac`**: saturated, lit tail-light red (S ≥ 170, V ≥ 150).
- **`plate_red`**: the same red, measured in a full-width band from 4 plate-heights above the plate to 2 below. **Front plates score ≈ 0 and rear plates ≥ 3e-4 on all 5 videos.** This holds for bea too, where the parking's red lamp lights the flank rather than this band.
- Sharpness and brightness.

The worker names no sides and no views.

### Go view mapping
`internal/intake/views.go`, a "one-lap model":

```
F(t) = ∫ (flow_dx − flow_bg_dx) dt          signed: walking clockwise (seen from above) ⇒ positive
θ(t) = θ0 + k·F(t)                          0° = FRONT, clockwise, 45° per sector
k ∈ k_nom·[0.6, 1.5],  k_nom = 330° / |F(end)|,  log-prior on ln(k/k_nom)²
(θ0, k) = argmax Σ_t emission(view(θ(t)), cues(t))
```

- **Emissions.** A plate frame scores FRONT if `plate_red` ≈ 0, otherwise REAR. A corner is chosen by the plate's x position, following the screen rule. Global red is a weak rear cue. Frames with no plate and no red carry a small bonus for the flank views.
- **Why it works.** Measured on the 5 samples, the integrated signed flow is almost linear in the angle walked: 40–55°/unit on angel, jordi and sergi, and the first half of bea; about 140°/unit on the close-range elisenda video. Pooling all plate and red evidence into **one** decision per video (θ0) means a flank's side follows from which end came before it and in which direction the walk went. That is exactly the screen rule of ARCHITECTURE §3.
- **Earlier version.** A per-frame Viterbi with local-flow transitions was tried first and gave 34% side accuracy. The emissions dominated and the chain got stuck on a red-lit end.

**Tap → zone** (`zonemap.go`, mirrored in `web/src/l5/zonemap.ts`, cases in `testdata/l5/tapzone_cases.json`):

- **Flank views.** Position along the car comes from x: the front is at screen-left on LEFT views and at screen-right on RIGHT views. Height comes from y, which picks between roof edge / window / door / sill / rim.
- **FRONT/REAR views.** x decides the side. Facing the FRONT, the vehicle's RIGHT is on screen-left.
- **Corners.** The frame is split into the end-face part and the flank part.
- A test asserts that **a tap on a sided view can never produce the opposite flank**.

### Review logic
`dedup.go`:

- `SetStatus`, `Merge`/`Unmerge` (incident groups), and `Renumber`, which gives RODI's ordering: groups kept together, time order, rejected items last.
- `ManualDamage` builds a tapped item, with the evidence bbox taken from the tap.
- `DedupProposals` merges items with the same part and side within 3 s, for proposal sources.
- `Finalize` produces:
  - the summary in RODI's wording ("Los puntos 1 a 4 corresponden a un mismo golpe en la zona trasera derecha…");
  - `no_damage_parts`, listing only areas the walk covered for at least 1.5 s;
  - the note "Zonas no cubiertas por el vídeo: …".

### Sheet
`sheet.go` + `templates/intake.html`. It mirrors RODI's PDFs, which were rasterised and compared:

- header line "RODI MOTOR SERVICES / Informe de inspección de entrada · plate";
- the Matrícula / Fecha / Vehículo / Nº de orden / Color / Kilómetros / Cliente / Centro block;
- Resumen and the Nº / Zona / Estado table (Confirmado in red, Pendiente de verificar in amber);
- "Sin daños apreciables en: …";
- detail cards, three per page, each with an overview, a zoom and a numbered red circle;
- the "Conformidad del cliente" page with checkboxes, observaciones and two signature boxes;
- a "Página N" footer.

**Added over RODI:** a top-view diagram with numbered pins and the printed side convention ("IZQ = lado conductor"). The PDF is rendered by Gotenberg (`RODI_GOTENBERG_URL`); without it the call fails loudly, and browser print works.

### Compare
`compare.go`, `GeoComparer`:

- Damages are matched greedily one-to-one by side, then by the same part or diagram distance < 0.15.
- Unmatched check-out items become "Posible daño nuevo" (`PENDING`). Unmatched check-in items become `not_seen`, meaning occlusion, not a repair.
- Each item carries the check-in and check-out frames of the same area. The UI also shows the sharpest keyframe per sector side by side.

## 4. Files changed

**New (L5-owned):**
- `internal/intake/{analyze,frames,views,eval,dedup,zonemap,compare,sheet}.go`
- `internal/intake/templates/intake.html`
- tests: `internal/intake/{views,zonemap,dedup}_test.go` and `views_debug_test.go` (sweep and dump, skipped unless `SWEEP=1` or `DUMP=<video>`)
- `cmd/rodi-l5/main.go`, with subcommands `eval | sheet | compare | views | simulate`
- `internal/api/l5.go` + `l5_test.go`
- `worker/rodi_worker/frames.py`, `worker/tests/test_frames.py`
- `testdata/l5/{angel,bea,elisenda,jordi,sergi}.views.json`: 1 Hz hand labels, checked frame by frame against contact sheets
- `testdata/l5/cues/*.cues.json`: replay cache, 160 KB
- `testdata/l5/tapzone_cases.json`
- `web/src/l5/{types,zonemap,api,review}.ts`, `web/src/l5/{DamageReview,L5Index}.tsx`, `web/src/l5/l5.css`
- `web/src/components/{CarDiagram,SectorStrip}.tsx`

**Shared-file changes (kept minimal):**

| File | Change |
|---|---|
| `internal/intake/intake.go` | Removed the stub Analyzer/Comparer/Evaluate (now real, in the files above). Interfaces unchanged. |
| `internal/schema/schema.go` + `schemas/intake.v1.json` | `Walk` gains optional `method` and `keyframes[] {t_s, view, path, sharpness}`. New Go type `schema.Keyframe`. |
| `internal/infer/client.go` | `VideoCues(ctx, video, fps)` → raw JSON, plus the contract comment. |
| `worker/rodi_worker/main.py` | `POST /video/cues`; `frames` added to the `/health` models list. |
| `internal/api/server.go` | One line: `s.registerL5(mux)`. The stateless routes live in `l5.go`: `GET /api/v1/l5/files/{path...}`, `GET /api/v1/l5/videos`, `POST /api/v1/l5/{finalize,sheet,compare}`. No DB and no struct changes; the directory comes from `RODI_L5_OUT` (default `out/l5`). |
| `web/src/routes.tsx` | Routes `/l5`, `/l5/comparar`, `/l5/:element`. |
| `web/src/screens/Review.tsx` | Thin wrapper around `l5/DamageReview` with a `TODO(L4)` slot for the wheels table. |
| `web/src/screens/Compare.tsx` | Implemented. |
| `Makefile` | `demo-seed` (`REPLAY=1` works without the worker) and `l5-eval`. |

`cmd/rodi-grade` is unchanged: `intake.NewAnalyzer` now returns the classical analyzer. `RODI_REPLAY=1` makes it read `testdata/l5/cues`.

## 5. How to run

```bash
make worker                                   # or skip it and use REPLAY=1
make demo-seed INPUT=../_input/videos-360     # out/l5/<v>.json, keyframes, cues, _eval.json, GT-simulated sheets
make demo-seed REPLAY=1                       # same, without the worker (cached cues)
make l5-eval                                  # side/view accuracy vs hand labels
RODI_NO_DB=1 go run ./cmd/rodi-api & make web-dev   # browse /l5 → review, /l5/comparar
go run ./cmd/rodi-l5 sheet out/l5/elisenda.json > s.html      # sheet of any intake (finalizes first)
go run ./cmd/rodi-l5 compare out/l5/a.reviewed.json out/l5/b.reviewed.json
SWEEP=1 go test ./internal/intake -run Sweep -v               # parameter sensitivity
```

## 6. Measured results (5 RODI videos, this build box)

### View and side mapping vs 1 Hz hand labels

There are 225 labelled seconds in total. Bea's t = 8 s is excluded because a pillar fills the frame. "Side accuracy" counts the seconds whose ground-truth view is a flank or corner (179 s), and scores whether the predicted side matches. A FRONT or REAR prediction counts as wrong.

| Video | Walk (pred/GT) | Labelled s | Exact view | ±1 sector | Side acc. (flank+corner s) | Opposite-flank s | FRONT/REAR end ±1 | GT L/R items: auto-side OK / tap decides / wrong |
|---|---|---|---|---|---|---|---|---|
| angel | CW/CW | 31 | 0.81 | 1.00 | 0.958 (24) | 0 | 1.00 (7) | 1 / 1 / 0 (n=2) |
| bea | CW/CW | 26 | 0.39 | 0.77 | 0.619 (21) | 0 | 1.00 (5) | 1 / 2 / 0 (n=3) |
| elisenda | CCW/CCW | 60 | 0.48 | 0.78 | 0.660 (53) | 0 | 1.00 (7) | 1 / 3 / 0 (n=4) |
| jordi | CCW/CCW | 75 | 0.60 | 1.00 | 0.982 (57) | 0 | 1.00 (18) | 5 / 0 / 0 (n=5) |
| sergi | CW/CW | 33 | 0.79 | 1.00 | 0.917 (24) | 0 | 1.00 (9) | 6 / 1 / 0 (n=7) |
| **All** | **5/5** | 225 | — | — | **0.832 (149/179)** | **0** | — | **14 / 7 / 0 (n=21)** |

- **Walk direction:** 5/5 correct, covering 3 clockwise and 2 counter-clockwise walks.
- **No second wrongly labelled as the opposite flank**, which is the dangerous error. The errors are flank seconds predicted as FRONT or REAR (one sector off at the ends).
- **The GT items** cover the 21 LEFT/RIGHT items located in time. Jordi's whole-video roof item is excluded. For 14 items the tap flow auto-fills the correct side. For 7, the sector at that moment is FRONT or REAR, so the tap's x position decides (correct by construction if the receptionist taps the right corner). 0 get the wrong flank.
- **Sensitivity:**
  - Over 14 one-at-a-time parameter variations (`views_debug_test.go`), side accuracy stays in 0.79–0.91, with 0 flips in 13 of them. The defaults were set *before* the sweep and were not re-tuned on these 5 videos.
  - Setting `WKPrior=0.2` would give 0.905, but tuning on the test set is not something I will claim.
- **With the earlier cue versions** the result was 0.341 for a per-frame Viterbi, 0.872 for the lap model with lenient plate/red cues, and 0.793 for strict cues without `plate_red`. These are kept as evidence that the plate/red design matters.

### Damage detection with the matching rule of LEVEL-BRIEFS
- **Recall 0, precision n/a**, because option C proposes nothing by design.
- **Simulated assisted review** (`rodi-l5 simulate`): a "receptionist" taps every GT item at its time and picks the GT part and type. All 29/29 GT items are then matched with the right side. **This is not a detection result.** It shows that the tap flow plus sector side never puts an item on the wrong flank on these videos. The 7 FRONT/REAR cases assume a correct tap.

### Exercised end to end
- **The worker HTTP path** (`uvicorn` + `rodi-grade l5 --worker`) on bea produces sectors identical to the replay cache.
- **Determinism:** re-running the extractor gives byte-identical cues for 3 of 5 videos. The other 2 differ in the 4th decimal of 3 flow values, from OpenCV thread scheduling, and the views do not change.
- **Headless Chrome drives the review UI** (puppeteer-core against the built SPA served by `rodi-api` with `RODI_NO_DB=1`):
  - Tapping the lower-left of elisenda's rear-right keyframe auto-fills **"Paragolpes trasero, esquina derecha"**, which is RODI's own label for elisenda #1. The dot lands on the dent.
  - A diagram tap gives "Aleta trasera derecha".
  - Confirm, merge, sheet and compare all work with 0 JS errors.
- **Sheets:** the sheets for all 5 videos were rendered to PDF with Chrome and inspected: 4 pages for elisenda and 6 for jordi, against 4 and 6 in RODI's PDFs.

### Timing on this box (2 vCPU, no GPU)
- **Worker cue extraction:** angel (30 s video) 38.5 s, bea (27 s) 31.5 s, elisenda (60 s) 51.1 s, jordi (75 s) 62.7 s, sergi (33 s) 28.1 s. Decoding every frame dominates.
- **Go mapping:** < 10 ms per video.
- **Keyframe extraction with `ffmpeg`:** about 9 s per video for 13–26 frames.

### Not measured here
- **Receptionist seconds per car.** There is no human and no phone. The scripted flow takes 2 taps per damage plus 1 per confirmation. The 90 s target is an *estimate*: 5–10 items at about 6–8 s each, including looking. **It must be timed on the laptop with a real person.**
- **Compare on a real check-in/check-out pair.** RODI's 5 videos are 5 different cars. The comparer is unit-tested, and its UI was exercised with a synthetic modification of sergi.
- **Gotenberg PDF output.** There is no Docker here. The HTML print path was checked with Chrome.
- **Private test videos.** These numbers come from 5 videos, so treat them as indicative.

## 7. Failure modes

- **Non-constant flow-to-angle rate.** In bea, the last third is walked with little flow, so the lap model runs ahead (RIGHT predicted as REAR at 11–14 s). In elisenda, the close-range wheel detail at 42–52 s is predicted as FRONT rather than RIGHT. Both errors are "one sector toward an end", never the opposite flank. A local refinement around the lap path is the next step (§8).
- **No plate seen at either end** (heavy blur, plate missing). θ0 then rests on global red only, and red lamps or pillars can mislead it; bea's parking light is the example. Mitigation: the UI shows the sector label colours, so a flipped walk is obvious at a glance. TODO: a one-tap "invertir lados" button.
- **Partial walk, or several laps.** `LapDeg = 330°` assumes about one lap. The k search (0.6–1.5×) absorbs ±40%.
- **Plate detector.** It is tuned for precision; recall at the ends is 15–100% depending on the video. A false plate on a flank would pull toward an end. The margin check made these ≈ 0 on the samples (angel flanks 0–7%).
- **Taps on a corner keyframe near the split line.** These can choose the end face instead of the flank part (side unaffected). The part can be changed in the same sheet.
- **Diagram taps carry no evidence frame.** TODO: attach the sharpest keyframe of a view that shows that part (`viewsShowing` exists in Go).

## 8. Effort remaining (hours, estimates)

| Item | h |
|---|---|
| DB wiring: `store.AddDamage`/`PatchDamage`, the real `POST/PATCH /inspections/{id}/damages`, an `l5.frames` job on WALKAROUND upload, `demo-seed` → DB | 5 |
| View refinement: piecewise-k or a local HMM around the lap path (bea, elisenda) and an "invertir lados" button | 3 |
| Diagram tap → attach the matching keyframe; edit-part on existing items | 1 |
| Compare: ORB + RANSAC + ECC registration per sector, then SSIM diff in the worker (needs a recorded pair) | 4–5 |
| Classical anomaly hints (top-hat chips, reflection-line dents) as a `ProposalSource`, then measure precision | 3–4 (low value on wet/reflective cars) |
| Gotenberg PDF verification and page-break polish | 1 |
| Real receptionist timing and UX fixes on the phone | 1–2 |
| **Total** | **≈ 18–21** |

## 9. What the owner must do on the laptop

1. Run `cd worker && uv sync`. OpenCV ≥ 4.5 is required for auto-rotation; 5.1 was used here. Then run `make worker` and `make demo-seed`. The video folder is `../_input/videos-360` from `repo/`.
2. Run `make l5-eval` and check side accuracy ≈ 0.83 with 0 flips. The worker's numbers should equal the cached cues; this was verified here for bea.
3. Open `/l5` on the phone over `tailscale serve`. **Time a real review** of 2–3 videos with a stopwatch; the UI shows a timer, which is also printed in the sheet notes. Report the seconds.
4. **Record a check-in/check-out pair of the same car** (add a removable sticker as a "new damage"). Run both through `demo-seed`, then `/l5/comparar`.
5. Start Gotenberg (`docker compose --profile pdf up`), set `RODI_GOTENBERG_URL=http://127.0.0.1:3000`, and check `rodi-l5 sheet --pdf`.
6. Ask RODI (ARCHITECTURE §10, Q6) which sheet the jury uses for left/right. Our labels follow the PDFs (vehicle frame).
7. Decide with the L5 reviewer whether A or B becomes the `ProposalSource`. Option C stays as the review UI, sheet and fallback.
