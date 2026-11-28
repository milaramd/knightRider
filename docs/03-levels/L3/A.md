# L3 — Option A: printed ArUco reference (A1 tangent-profile card, A2 depth stick)

Code: `/home/claude/rodi/work/L3-A/` (a copy of `repo/`). `go build ./... && go vet ./... && go test ./...` pass, `npx tsc --noEmit` passes, and the worker's `pytest` passes 5/5.

**All numbers below are SYNTHETIC.** They come from a ray-traced renderer with known 3D geometry. There are no real tyre photos with gauge readings on this box, so no real-world accuracy has been measured. The synthetic numbers bound the geometric and optical error of the method under an assumed receptionist error model. They do not include rubber texture, dirt, stones, worn groove shapes or the RODI gauge's own behaviour.

## TL;DR (for the reviewer)

| What | A1 card (paper fold) | A1 card (rigid 90° block, tighter aim) | A2 stick |
|---|---|---|---|
| Per-photo MC vs exact depth, raw (n) | MAE 0.366 (36), 0.285 without wear-bar shots, 81 % ≤ 0.5 | MAE 0.117 (24), 0.071 without wear-bar shots, 96 % ≤ 0.5 | MAE 0.166 (30), 97 % ≤ 0.5 |
| Synthetic bench, 10 tyres × 3 zones × 2 operators, gauge-labelled, **LOTO-CV** | **0.271 mm**, 85 % ≤ 0.5, 92 % ≤ 1.0, BA bias −0.20, LoA ±0.86 | not run (time) | **0.157 mm**, 100 % ≤ 0.5, BA LoA ±0.38 |
| `rodi-grade l3` end to end (Go → worker → zones → calib → JSON), scored vs gauge (calibration is in-sample) | 0.271 (59 zones) | — | 0.158 (60 zones) |
| Photos per tyre | 3 (one per groove) + 3 optional (2nd pass) | same | 3 |
| Receptionist time per tyre (**estimate**) | ~15 s one pass, ~30 s two passes | same | ~20 s |
| Works on mounted wheels | no (crest is under the arch) | no | yes |

Key findings, all derived and then reproduced in the renderer:

1. **The brief's "all grooves in one shot" (A1) is physically false at phone distance.** A groove that is *u* mm off the camera axis, seen from *D* mm away, can show at most d_vis = w²·D² / (8·R·u²) of depth (w = groove width, R = tyre radius). Past that, the viewing ray drifts sideways into the rib wall before it reaches the groove floor. For w = 8, R = 315 and D = 300, a groove 50 mm off-axis shows 0.9 mm. The renderer confirms this: a 7.4 mm groove 43 mm off-axis read 1.1–1.4 mm, and an aim error of 35 mm gave a MAE of 2.97 mm. **A1 therefore takes one photo per groove, aimed at that groove.** The worker computes d_vis for every groove and flags `occlusion_limited`. Go only accepts a groove that is near the axis or clearly visible.
2. **The silhouette is not in the card plane.** The groove floor's tangent point lies behind the card by about √(2Rd) and moves with camera height. Measuring in the card plane is wrong by percent-level amounts: +0.8 mm at 5° and +1.1 mm at 8° camera elevation. The worker fixes this with side-view tangent geometry from the marker pose (the distance from the tyre axis to each viewing ray). Over 0–3° of elevation, TWI-free MAE falls from 0.06–0.34 mm to 0.035–0.044 mm. An analytic unit test checks the correction exactly.
3. **A1's dominant real risks are receptionist geometry, not pixels.** These are: the fold angle of the card (±5° ⇒ 0.5–0.8 mm), yaw (4° ⇒ 0.4 mm), aim (20 mm ⇒ 0.25 mm) and wear bars under the tangent (−1.3 to −1.7 mm, about 1 photo in 8 at random positions). Resolution, blur, ±20 % focal error and distance cost only 0.05–0.15 mm.
4. **A2's dominant risk is the wall gap.** That is the distance from the strip to the occluding rib edge. It costs about 0.1 mm per mm of gap error at 10° elevation (gap 3 mm vs assumed 1.2 ⇒ −0.29 mm). Second, a view lower than about 5° from the outer side lets the crown ribs occlude the strip. An early bench run at 2–4° read 12.7 mm on a 3.1 mm groove. The fix is a protocol of 8–15° above the tread, plus a `low_view` warning.
5. **On this synthetic evidence A2 is the safer default and A1-rigid is the most accurate when the aim is good.** The Saturday bake-off on real tyres decides; the protocol, CSVs and the scoring/calibration CLI are ready.

## 1. Approach

Both variants put a printed target with 4×4 ArUco markers (20 mm) **in the measurement plane**. They use the marker homography and pose for scale and geometry, and measure the depth as an edge-to-edge distance with sub-pixel edges. Python is a stateless worker: pixels in, raw mm out. Go does zone assignment, combination of repeat photos, calibration, rounding and the traffic light.

- **A1, tangent-profile card.** An A6 card is folded 90° (better: glued on a rigid 90° block). Its magenta fold line stands on the tread crest, with a white sheet behind the tyre. The phone looks along the tread tangent, so ribs are black and grooves show as bright notches against the card and sheet. Depth = rib-top silhouette − notch-floor silhouette, corrected with the tangent geometry.
- **A2, depth stick.** A 30 × 90 mm laminated strip stands on the groove floor with its face along the groove, leaning on the groove wall nearest the phone. The near rib hides the lower part of the strip. Depth = height of the occlusion line above the strip's cut bottom edge (the zero), plus a parallax correction for the wall gap from the pose.

## 2. Printed targets (`assets/l3/`, generator `tools/l3/make_assets.py`)

- `profile_card_a4.pdf/.svg`: two cards per A4.
  - Face 148 × 75 mm. Flap 30 mm with the instructions in Catalan.
  - IDs 0–3, `DICT_4X4_50`, 20 mm, centres at (±52, 18) and (±52, 54) mm. Magenta band 2.5 mm on the fold.
  - Arrow `EXTERIOR (DOT / mida) ----->`: +X = outer side.
  - Print check: an 80.0 mm ruler; distance between the outer edges of ID0 and ID1 = 124.0 mm.
- `depth_stick_a4.pdf/.svg`: five sticks per A4.
  - IDs 10–11, 20 mm. The measuring zone |x| ≤ 10 mm, y 0–20 mm stays white. Side scales sit outside it.
  - "tallar aquí (0)" line: laminate first, then cut on the line.
- The PDF is written by hand (vector rectangles, Helvetica, no cairo). **Verified:** rasterised at 254 dpi and re-detected, the markers measure 19.988 mm with exact centres (pixel quantisation only).
- Geometry has one source of truth: `worker/rodi_worker/l3_targets.py`. The generator, the renderer, the tests and the measurement all import it.
- Cost (**estimate**): cardstock + laminating + a 90° block (foam board or wood offcut) is under €3.

## 3. Capture protocol (receptionist)

**A1, card (loose tyre, upright):**
1. Put a white A3/A4 sheet behind the tyre.
2. Stand the card on the top of the tread with the magenta line touching the ribs and the arrow toward the DOT side. The flap lies on the tread behind the card. Use the rigid 90° block version (§7, fold error).
3. Hold the phone ~30 cm away, at the height of the magenta line or up to ~1 cm below it. Never above it: from above, the card hides the silhouette and the worker warns `camera_above_tread_line`.
4. Put the green crosshair on the **inner** groove and shoot, then the **centre** groove, then the **outer** groove. Each photo goes up with `zone_hint`.
5. Optional, recommended: turn the tyre about 1/8 turn and repeat 4. This is the second pass against wear bars.

The app re-asks for a photo when Go reports "aimed groove is occlusion-limited" or "no groove near the crosshair". **Estimate:** about 15 s per tyre for one pass, about 30 s for two.

**A2, stick (loose or mounted):** for each groove (inner, centre, outer):
1. Push the stick to the floor, printed face out, leaning on the groove wall on the phone's side.
2. Shoot from 20–30 cm, **8–15° above the tread**. Lower views let farther ribs occlude the strip; the worker warns `low_view`.

Stay away from the ▲TWI marks. **Estimate:** about 20 s per tyre.

The screen (`web/src/screens/TreadCapture.tsx`) has:
- a method toggle;
- a crosshair and a dashed guide line over the live preview;
- the shot plan (inner, centre, outer, then the 2nd pass) with an upload per shot and its `zone_hint`;
- manual fallback: three ±0.1 mm steppers that PUT `/tread/{pos}` with `source: MANUAL`.

## 4. Algorithm

**Worker, `worker/rodi_worker/aruco.py` + `tread.py`, `POST /tread/measure`:**

1. ArUco detection. Corner refinement uses **line fits to the four outer marker edges**: sub-pixel 50 % crossings, total-least-squares lines, then intersections. OpenCV's `CORNER_REFINE_SUBPIX` was 0.33 px RMS on blurred corners and biased the camera height by 3.4 mm. Edge fits give 0.074 px RMS and 0.7 mm.
2. Homography (all 16 or 8 corners) and pose: IPPE, then LM refinement.
   - Focal length comes from EXIF `FocalLengthIn35mmFormat`, else `RODI_L3_FOCAL_PX` (measured once per phone with `tools/l3/focal.py`), else 0.75 × the long side.
   - Browser frames carry no EXIF, hence the tool. It was verified on renders: f = 1049.0 estimated vs 1049.6 true.
3. **A1:**
   - Rectify the card plane, X ∈ [−115, 115] mm, Y ∈ [−18, 6] mm, at about 1.25× native px/mm.
   - Per column, the sub-pixel bright-to-dark crossing in the red channel. Card, magenta band and sheet are all bright in R. Two passes: a permissive global threshold, then a 50 % crossing between local plateaus 0.5–1.5 mm either side, which is unbiased for symmetric blur.
   - Each card-plane silhouette point P becomes a height **h = dist(tyre axis, ray C→P) − R** in the side view. C is the camera from the pose; the axis is assumed at (−R, 0) below the fold, with R = 315 mm or `tyre_radius_mm` from the L1/L2 size. Using a wrong R by ±40 mm costs < 0.3 %.
   - Rib envelope by grey closing (22 mm). Grooves are dips > 0.45 mm, 2–25 mm wide, **with ribs on both sides**; one-sided dips are the shoulder.
   - Per groove: rib = a line through the median heights of the two shoulder bands, evaluated at the groove centre. Floor = 25th percentile over the central 50 % of the groove. Depth = rib − floor.
   - Also returned per groove: `ray_slope = (x − Cx)/Cz`, `visible_limit_mm = w²/(8 R slope²)`, `occlusion_limited` when depth > 0.7 × the limit, and a confidence.
   - A debug overlay is always produced: silhouette in green, rib and floor lines, values.
4. **A2:**
   - Rectify the stick plane |x| ≤ 10, y ∈ [−2, 21] mm; take the occlusion edge per column.
   - The rib top is an arc concentric with the floor the strip touches, so take the **apex** of a quadratic fit. This handles the strip being rotated in its plane.
   - Parallax: depth = apex + (Cy − apex)·gap/(Cz − gap), with gap = 1.2 mm by default.
   - Warnings: `low_view` below 5°, `steep_view` above 20°, `ragged_edge`.
5. No marker ⇒ `mm: null` with `no_aruco_target: fall back to coin/no-reference method`. It never invents a number.

**Go, `internal/tread/measure.go`:**

- **Primary groove per card photo.**
  - With a zone hint, the choice must agree with the lateral order in the photo: INNER = lowest x, OUTER = highest x, CENTER = the non-extreme groove nearest the axis. An aiming error therefore never relabels a neighbour.
  - It must have |slope| ≤ 0.08, otherwise "no groove near the crosshair".
  - Other grooves in the frame are used only if depth ≤ 0.35 × the visible limit, at 0.7 confidence.
- **Clusters** by x (7 mm tolerance) across photos.
  - Hinted zones win.
  - Otherwise geometry: lowest x = INNER, highest x = OUTER, middle = CENTER. On 4 grooves, CENTER is the mean of the two middle grooves; this applies only to un-hinted whole-width photos (§7).
- **Repeats:** occlusion-limited readings are dropped when a clean one exists. Readings more than 0.8 mm apart ⇒ keep the **max**, because a wear bar only ever reads shallow. Otherwise the confidence-weighted mean.
- **Stick:** zone from the hint, else photo order (inner, centre, outer, repeating).
- **Calibration** per method (`calib/l3.json`, `[]tread.Calibration`), clamped ≥ 0, then rounded to 0.1 mm, then `Finalize`. The status is computed from the rounded `min_mm`: 1.59 → 1.6 = CHANGE. A unit test pins this.
- No zone at all ⇒ `ok: false` + error + warnings. Fewer than 3 zones ⇒ confidence × n/3 + warning.

**Go, `internal/tread/calib.go` + `cmd/rodi-l3-calib`:**

- Fits `identity`, `bias` (≥ 3 tyres) and `gain_bias` (≥ 4 tyres and ≥ 10 pairs).
- **Model choice by leave-one-tyre-out CV**: the simpler model wins unless the richer one is better by more than 0.02 mm. On 10 synthetic tyres, gain+bias overfitted the stick (LOTO 0.715 vs identity 0.367) before the protocol fix. This rule is what protects the real bench from that.
- Reports, per model, for in-sample and LOTO: MAE, % ≤ 0.5, % ≤ 1.0, Bland-Altman bias/LoA, MAE below 3 mm, and traffic-light agreement.
- Warnings: gain outside [0.8, 1.25] (check the print scale), and fewer than 10 tyres.
- Writes `calib/l3.json` and `calib/l3.report.json`.
- `rodi-grade` loads `--calib calib/l3.json` (the default) and warns when it is missing.

## 5. Synthetic evaluation (what was measured here)

**Renderer, `tools/l3/sim/render.py` (numba):** a pinhole camera in OpenCV convention ray-marches a tyre and the printed targets. Ray marching uses 0.25 mm steps with bisection to 1e-4 mm; edge pixels get adaptive 4×4 supersampling. Then Gaussian PSF, sensor noise and JPEG.

| Element | Modelled as |
|---|---|
| Tyre | Surface of revolution: crown drop 0.6–2 mm, rounded shoulders |
| Main grooves | 3 or 4 trapezoidal grooves, 7–11 mm wide, independent wear per groove, depths 0.8–9 mm |
| Wear bars | 6 TWI bars per groove, 1.6 mm high, 10 mm long, random phase per photo |
| Shoulder blocks | Lateral grooves on the shoulder blocks |
| Targets | The real ArUco texture |
| Background | Backlight sheet (A1) or grey room (A2) |
| Tyre radius R | 290–360 mm. The worker always assumes 315. |

Ground truth is the scene itself. `tools/l3/sim/eval.py` runs paired sweeps (same tyres and noise across levels) and Monte Carlo draws of the receptionist model.

**Baseline:** 1280×960 px, f = 0.75 × long side, 300 mm, camera 1.5° below the crest, aim 0, yaw 0, fold error 0, blur σ 0.9 px, noise 2.5 DN, JPEG 90.

TWI = number of photos whose groove had a wear bar inside the tangent window; they read about 1.6 mm shallow. "w/o TWI" excludes those photos. Full table: `work/L3-A/out/l3sim/summary.txt`; raw rows: `rows.jsonl`.

**A1 sensitivity, worker raw output vs exact depth, n = 6–8 per level:**

| Factor | Level | MAE all | MAE w/o TWI (corrected) | same, no tangent correction |
|---|---|---|---|---|
| Camera elevation (+ = below crest) | −3° (above) | 0.364 | 0.173 | 0.496 |
| | 0° | 0.249 | 0.040 | 0.062 |
| | 1.5° | 0.218 | 0.035 | 0.143 |
| | 3° | 0.169 | 0.044 | 0.342 |
| | 5° | 0.107 | 0.122 | 0.801 |
| | 8° | 0.211 (1 miss) | 0.111 | 1.075 |
| Aim error | 0 / 10 mm | 0.280 / 0.272 | 0.084 / 0.069 | 0.107 / 0.108 |
| | 20 mm | 0.495 | 0.248 | 0.181 |
| | 35 mm | 2.768 | **2.970** (occlusion) | 2.899 |
| Yaw | 2° / 4° | 0.362 / 0.625 | 0.093 / **0.406** | 0.085 / 0.366 |
| Card fold error | −5° / +5° | 0.657 / 1.042 | **0.533 / 0.839** | 0.739 / 0.708 |
| Resolution (px/mm at 300 mm) | 960 px (2.4) | 0.388 | 0.132 | 0.079 |
| | 1280 px (3.2) | 0.280 | 0.084 | 0.107 |
| | 2880 px (7.2) | 0.308 | 0.050 | 0.117 |
| True f vs assumed 0.75 | 0.62 / 0.90 | 0.407 / 0.332 | 0.145 / 0.070 | 0.077 / 0.091 |
| Blur σ | 2 px | 0.410 | 0.141 | 0.065 |
| Distance | 450 mm | 0.409 | 0.134 | 0.043 |

Two more observations:

- After the correction there is a small **negative residual bias** of −0.03 to −0.14 mm that grows as px/mm falls (blur, 960 px, 450 mm). Its source was not isolated: the supersampling quantisation is ≤ 1/8 px, and the floor percentile is a candidate. The bench `bias` term absorbs it.
- In those lower-px/mm rows the uncorrected reading happens to be closer, because its opposite-sign elevation error cancels this bias. It does not generalise across elevations (see the elevation rows).

**A2 sensitivity (n = 6 per level):**

| Factor | Levels | TWI-free MAE |
|---|---|---|
| Elevation | 2 / 6 / 10 / 15 / 20° | 0.078 / 0.093 / 0.085 / 0.088 / 0.078 |
| Wall gap (assumed 1.2 mm) | 1.2 / 2.0 / 3.0 mm | 0.085 / 0.113 / **0.286** |

These sweeps aim at random grooves. The crown-occlusion failure at low views shows up only for grooves seen across the whole tread; it is reproduced in the bench.

**Monte Carlo receptionist models** (`eval.py`, CARD_MC / CARD_MC_RIGID / STICK_MC):

- **Card, paper fold:**
  - elevation N(1.5°, 2°), yaw N(0, 1.5°), roll N(0, 4°), fold N(0, 2°), aim N(0, 6 mm);
  - distance U(250, 380) mm, true f U(0.68, 0.85) × long side;
  - blur U(0.7, 1.8) px, noise U(1.5, 4).
- **Card, rigid block:** fold N(0, 0.5°), yaw N(0, 1°), aim N(0, 4 mm).
- **Stick:** elevation N(10°, 3°) (protocol), yaw N(0, 10°), tilt N(0, 4°), wall gap U(0.9, 2.2) mm, distance U(180, 320) mm.

Results are in the TL;DR. Per photo, the rigid card is the most accurate (0.071 TWI-free). The paper card loses to the stick mainly through fold error and aim.

**Synthetic bench and the full pipeline** (`tools/l3/sim/make_bench.py` → `out/calib-data-sim/` in the real bench layout):

- 10 tyres × 3 zones × 2 operators.
- Card: 2 passes. Stick: 1.
- Gauge = truth + N(0, 0.08) rounded to 0.1, ×3, median.
- Then `rodi-l3-calib` called the worker over HTTP for every session and ran the LOTO fit.
- Then `rodi-grade l3` on `out/grade-in-sim/`: 40 elements, 40 ok, 1 null zone, debug PNG per photo. Scored with `tools/l3/score_l3.py`.

| Method | n | Raw MAE | Chosen model | LOTO MAE | ≤ 0.5 | ≤ 1.0 | BA bias / LoA | MAE < 3 mm (n) |
|---|---|---|---|---|---|---|---|---|
| profile_card | 59 | 0.271 | identity | **0.271** | 85 % | 92 % | −0.20 / ±0.86 | 0.10 (6) |
| aruco_stick | 60 | 0.178 | bias +0.10 | **0.157** | 100 % | 100 % | 0.00 / ±0.38 | 0.18 (6) |

The card's 9 bad zones (|e| > 0.5) were:
- a single surviving reading with a wear bar under it;
- the same operator's photos with a large fold error;
- one 4-groove CENTER ambiguity.

## 6. What could NOT be measured here, and why

- **Real accuracy against RODI's depth gauge.** There are no real tyre photos with gauge readings on this box. All the MAE numbers above are synthetic.
- **Real rubber in the image:**
  - specular sheen at grazing angles;
  - stones and dirt in the groove;
  - siped or worn-rounded groove floors where the stick doesn't bottom;
  - wet tyres;
  - a non-white background behind the tyre.
- **The A2 strip resting physically on a wear bar.** The renderer does not model this: the strip is a plane at floor level. In reality it reads 1.6 mm shallow on a bar, so the TWI column for stick rows means nothing.
- **The real browser pipeline:** getUserMedia/ImageCapture resolution, ISP sharpening and lens distortion. The renderer is an ideal pinhole.
- **Receptionist time and the "no training" claim.** All times are estimates.
- **Phone LiDAR / ARCore depth.** Not reachable from a mobile browser (ARCHITECTURE ruling), not evaluated.
- **Larger n.** The box has 2 CPUs and was shared with other agents (load 18–23); a render takes 4–9 s. Per-level n is 6–8 and bench n is 10 tyres. The confidence intervals are wide: ±0.05–0.1 mm on the MAEs is plausible.

## 7. Failure modes (and what the code does)

| Failure | Effect | Detection / mitigation |
|---|---|---|
| Groove off the camera axis or yaw > 3° (A1) | Reads shallow, up to −3 mm | `occlusion_limited` per groove; Go asks for a re-take; hint-consistent primary; `AimMaxSlope` 0.08 |
| Wear bar under the tangent (A1) or under the strip (A2) | −1.3 … −1.7 mm | 2nd pass + "max if spread > 0.8 mm" (A1); "avoid ▲" (A2). **A single surviving reading cannot be protected.** |
| Card fold ≠ 90° | ~0.1–0.2 mm per degree; crest hidden behind the card for one sign | **Glue the card on a rigid 90° block.** No image-side detection (not identifiable from the silhouette) |
| Camera above the fold line (A1) | The card hides the silhouette | `camera_above_tread_line` warning |
| No white backlight behind the tyre (A1) | Notches read as tyre ⇒ no grooves | `no_grooves_found` / `no_silhouette` |
| Low view across the crown (A2, inner groove of a mounted wheel) | Large over-read (12.7 on 3.1 mm seen) | Protocol 8–15°; `low_view` warning and confidence × 0.5 |
| Strip not against the near wall (A2) | ~0.1 mm per mm of gap at 10° | Protocol; parallax correction with gap 1.2 mm |
| Wrong print scale | Same % error on every depth | 80/100 mm check bars; calibration gain warning outside [0.8, 1.25] |
| No EXIF and unknown phone focal (A1) | ~0.07 mm extra | `tools/l3/focal.py` once per phone ⇒ `RODI_L3_FOCAL_PX` (+ `RODI_L3_FOCAL_REF_W`) |
| 4-groove CENTER convention | Up to the difference between the middle grooves | Bench rule = 2nd from inner. **Ask RODI (Q2).** Un-hinted whole-width photos use the mean of the two middle grooves. |
| Stick bottom edge cut off the line | Constant offset per stick | Use the same stick on the bench and in the test (calibration bias absorbs it) |
| No marker | `mm: null` + `no_aruco_target` | Go result `ok: false`. Fallback to option B (coin) / C belongs to the other options. |

## 8. Venue bake-off protocol (Saturday; shared with options B/C)

**Goal:** at least 30 gauge-labelled grooves by 15:00, the same grooves for every method, two operators, then the LOTO fit and the decision.

1. **Tyres.**
   - Aim for ≥ 10 loose tyres; ask RODI for take-offs from the scrap pile.
   - Spread: ≥ 4 with a groove < 3 mm, ≥ 3 near-new (> 6 mm), the rest in between. Note `tyre_size` (it gives R).
   - Mounted only? Then run A2 alone, plus B/C.
2. **Marking.**
   - Chalk the id (t01…) and an arrow on the OUTER (DOT) sidewall.
   - Chalk mark **S1** across the tread, and **S2** about 1/8 turn later.
   - Gauge and photos are taken **at S1**: the card stands on S1, the stick goes into S1. Circumferential wear varies by ±0.2–0.3 mm (**estimate**), so measure the same spot.
3. **Gauge.**
   - Use RODI's own depth gauge if they lend it, because it is the grader's reference. If we use ours, cross-check 3 grooves against theirs and record the offset.
   - Per zone: **3 readings**, re-seating the gauge each time, probe perpendicular, never on a wear bar (≥ 2 cm away). Take the **median of 3**.
   - If max − min > 0.3 mm, re-measure.
   - Zones: INNER = groove nearest the non-DOT side; OUTER = nearest the DOT side; CENTER = the middle groove, on 4 grooves the 2nd from INNER (until RODI answers Q2).
4. **Photos.**
   - Two operators: the owner, plus one person who only reads the 3 lines on the screen ("no training").
   - Per tyre and operator:
     - A1: 3 photos at S1 (p1) + 3 at S2 (p2), card on the rigid block.
     - A2: 3 photos at S1.
     - B/C as their docs say.
   - Use the app (`TreadCapture`) or the camera app; keep the originals (EXIF focal).
5. **Files** (outside the repo):

   ```
   calib-data/labels.csv                  tools/l3/labels.template.csv
   calib-data/timing.csv                  tools/l3/timing.template.csv  (seconds per tyre, retakes)
   calib-data/<tyre>/<method>/<operator>/p<pass>_<zone>.jpg   e.g. t07/card/anna/p2_outer.jpg, t07/stick/anna/inner.jpg
   ```

   `labels.csv`: `tyre_id,zone,gauge1_mm,gauge2_mm,gauge3_mm,tyre_size,notes`. Zone is INNER|CENTER|OUTER; a decimal comma is accepted; the median is computed by the tool.
   `raw.csv` (written by the tool, or hand-made for another method): `tyre_id,zone,method,operator,raw_mm,confidence,n_readings,images`.
6. **Run:**

   ```
   make worker                                # :8090
   go run ./cmd/rodi-l3-calib --data calib-data --out calib/l3.json
   ```

   The tool prints per method: raw / identity / bias / gain_bias with LOTO MAE, % ≤ 0.5, % ≤ 1.0, BA bias/LoA, MAE < 3 mm, and the chosen model. It writes `calib/l3.json` and `calib/l3.report.json`.
7. **Decision at 15:00:**
   - The lowest LOTO MAE wins.
   - If two methods are within 0.05 mm, pick the one with fewer retakes and fewer seconds (`timing.csv`), then prefer A2 for mounted wheels.
   - Ship the second-best as the automatic fallback (`method` field).
   - Commit `calib/l3.json` and paste the table into the README.
   - Re-fit on Sunday 06:00 with the extra tyres.
8. **Scoring check:** `rodi-grade l3 --in <folder of tyres> --out out/l3`, then `python3 tools/l3/score_l3.py --pred out/l3 --labels calib-data/labels.csv`.

## 9. Files

**New (level-owned paths):**
- `worker/rodi_worker/l3_targets.py`: target geometry + texture rasteriser.
- `worker/rodi_worker/aruco.py`: detection, edge-fit corners, homography, pose, rectification.
- `worker/rodi_worker/tread.py`: was a stub; now A1/A2 measurement + `/tread/measure` response.
- `worker/tests/test_tread.py`: drawn card/stick images + analytic tangent-correction test.
- `internal/tread/measure.go`: worker measurer, `Assemble`, zones, combination, calibration, result.
- `internal/tread/calib.go`: labels/raw CSV, LOTO model selection, statistics, `LoadCalibration`.
- `internal/tread/measure_test.go`: 8 tests: hinted/geometry zones, wear-bar rule, aim rule, stick order + calibration + rounding-before-status, null result, LOTO fit, label parsing.
- `cmd/rodi-l3-calib/main.go`: bake-off/calibration CLI.
- `assets/l3/profile_card_a4.{pdf,svg}`, `assets/l3/depth_stick_a4.{pdf,svg}`.
- `tools/l3/make_assets.py`, `tools/l3/focal.py`, `tools/l3/score_l3.py`, `tools/l3/labels.template.csv`, `tools/l3/timing.template.csv`.
- `tools/l3/sim/render.py`, `tools/l3/sim/scenarios.py`, `tools/l3/sim/eval.py`, `tools/l3/sim/make_bench.py`.
- `web/src/screens/TreadCapture.tsx`: was a stub; now the capture screen.

**Modified (level-owned):** `internal/tread/tread.go`. The stub was removed, and `Request` gained `TyreRadiusMM` and `DebugDir`.

**Shared-file changes (minimal):**
- `internal/infer/client.go`:
  - optional `TreadZone` fields (`groove`, `x_mm`, `width_mm`, `ray_slope`, `visible_limit_mm`, `elevation_deg`);
  - `TreadImageInfo` + `TreadResponse.Images`;
  - `TreadMeta.TyreRadiusMM`.
  - All optional and additive.
- `cmd/rodi-grade/main.go`: `--calib` flag (default `calib/l3.json`) and calibration loading; replaces the TODO.
- `internal/grade/grade.go`: L3 request gets `DebugDir: <out>/debug`.
- `worker/pyproject.toml` + `worker/uv.lock`: new optional extra `sim = ["numba>=0.60"]`, not needed at runtime.
- `worker/tests/test_health.py`: `/tread/measure` no longer returns 501.
- `Makefile`: `l3-assets`, `l3-calib`, `l3-sim` targets; `rodi-l3-calib` in `build`; help regex accepts digits.
- **No change** to `schemas/tread.v1.json`, `internal/schema` or `web/src/api/types.ts`.
- `calib/l3.json` is deliberately **not** written: there is no real data. `rodi-grade` warns when it is missing and outputs raw values.

## 10. How to run

```
cd work/L3-A
go build ./... && go vet ./... && go test ./...
cd worker && uv sync --extra dev && uv run pytest -q && cd ..
make l3-assets                                            # regenerate the printables
make worker &                                             # worker on :8090
go run ./cmd/rodi-grade l3 --in tyres/ --out out/l3       # one sub-folder per tyre, files *_inner|_center|_outer.jpg (p1_/p2_ prefixes ok)
go run ./cmd/rodi-l3-calib --data calib-data --out calib/l3.json
# synthetic evaluation (slow): make l3-sim ; cd worker && uv run --extra sim python ../tools/l3/sim/make_bench.py --out ../out/calib-data-sim
```

Synthetic artefacts from this run live in `work/L3-A/out/` (gitignored):
- `l3sim/summary.txt`, `l3sim/rows.jsonl`;
- `calib-data-sim/`, with `raw.csv`, `labels.csv` and `truth.csv`;
- `calib-sim/l3.json` + `l3.report.json`;
- `l3-grade-sim/`, with JSON + debug PNGs.

## 11. Effort remaining (estimates) and what the owner must do on the laptop

| Task | Hours |
|---|---|
| Print at 100 % and check the 80/100 mm bars; glue 3 cards on rigid 90° blocks (foam board); laminate and cut 4 sticks; buy a digital depth gauge as backup | 1.0 (Fri) |
| `tools/l3/focal.py` with the demo phone at the app's capture resolution (8 tilted photos of the card); set `RODI_L3_FOCAL_PX` and `RODI_L3_FOCAL_REF_W` | 0.3 |
| First real photos: tune the silhouette detector on real rubber (sheen, background, dirt). Check the debug PNGs; adjust the `_edge_down` thresholds and the groove filter. | 2–4 |
| Bench data (≥ 10 tyres, 2 operators, A1 + A2) and the LOTO decision (§8) | 2.5 (Sat 09:00–15:00) |
| API job handler `l3.tread`: gather the wheel's TREAD media, call `tread.Measurer`, write `tread_readings`, emit SSE `tread.measured`. This is platform code; the measurer is ready. | 1 |
| UI: show the worker's re-take reasons on the capture screen (Go warnings), the traffic light, and the debug overlay | 1–2 |
| Optional: estimate the fold angle from a second marker row on the flap, to remove the largest A1 error source in software | 2 |

**Before Saturday:** read §8. **On Saturday at 09:00:** ask RODI Q1/Q2 (who shoots the test photos; the CENTER groove on 4-groove tyres; gauge position). If RODI shoots their own photos without our target, option A cannot run. Fall back to option B/C, and the worker already returns `null` + `no_aruco_target`.
