# L3 — Option B: €1 coin in the groove (scaffold + synthetic evaluation)

Working copy: `/home/claude/rodi/work/L3-B/`. Synthetic data and results are outside the repo, in `/home/claude/rodi/work/L3-B-data/` (they can be regenerated from fixed seeds).

## 0. Verdict for the tie-breaker reviewer

- **On synthetic renders, the method is far inside the brief's full-score band.**
  - The protocol-compliant but messy set (n=150) gives an MAE of **0.106 mm** with phone gravity (IMU). The median is 0.046 mm, 99 % of readings are within 0.5 mm, and 1 of 150 photos gave no reading.
  - Without IMU the MAE is **0.210 mm**, with 91 % within 0.5 mm.
  - These numbers are a **lower bound**, not a forecast. The renderer and the estimator share the same geometric model (pinhole camera, rigid thick disk, ideal groove), so the test is an "inverse crime". Real coins, real rubber and real groove floors add error that this box cannot measure.
- **The physics is what dominates, not the pixels.** Two effects are larger than every image-processing error:
  - **The coin leans in the groove.** Without the lean correction the MAE goes from 0.11 to 0.58 mm, and the p90 to 1.8 mm.
  - **Parallax when the coin does not touch the near wall.** A 3 mm gap seen from 20° gives an error of about −1.3 mm.
  - The protocol and the geometry below remove both, but only if the receptionist tips the coin against the near wall and the phone's gravity vector is captured.
- **A systematic real-world bias is invisible to any image:** the coin's 2.33 mm edge sitting on a rounded groove floor. Estimated at +0.2…0.55 mm too shallow (section 5). The Saturday gain/bias calibration must absorb it, and its tyre-to-tyre spread is unknown.
- **Recommendation.** B is a credible contender for the tie-breaker *if* RODI lets us shoot (or hand them) the test photos with our app, which embeds gravity in the JPEG. If RODI shoots its own photos without a coin, B scores nothing. Decide at the 15:00 bake-off on real gauge data.

## 1. €1 coin facts: what was verified and what was not

| Fact | Value used | Source (fetched 2026-11-28) |
|---|---|---|
| Diameter | **23.25 mm** | ECB, common sides of euro coins: "Diameter (mm): 23.25" (https://www.ecb.europa.eu/euro/coins/common). Council Regulation (EC) 975/98, Art. 1 table: "23,25" (mirror: https://www.amisdeleuro.org/static/documents/I_00_1998_DPI_008.pdf). Banco de España, *Monedas en euros 2026*: "23.25 mm" (https://www.bde.es/f/webbe/EFE/BilletesYMonedas/monedas_en_euros/Monedas_en_euros_2026_ingles.pdf). |
| Thickness | **2.33 mm** | ECB "Thickness (mm): 2.33". BdE "2.33 mm". The original Reg. 975/98 table says 2,125 mm and calls thickness values "of an indicative nature". The estimator is insensitive to this choice: 0.078 mm MAE with either 2.33 or 2.125 on the same 60 renders. |
| Material | outer ring nickel brass (gold); inner three layers CuNi/Ni/CuNi (silver) | ECB; Reg. 975/98 ("Yellow nickel-brass" / "White, three-layer"). |
| **Width of the gold ring** | **NOT VERIFIED → NOT USED** | None of the ECB, Reg. 975/98 table, BdE PDF, English Wikipedia (https://en.wikipedia.org/wiki/1_euro_coin) or euro-coin-collector.com (https://www.euro-coin-collector.com/Physical-Properties-of-Euro-Coins.html) gives an inner-core diameter or a ring width. Spanish press repeats the folk test inconsistently: motor16.com says the "borde … mide más de 3 mm", and autofacil.es says "un grosor de 3 mm". Both pass on Fesvial's advice *against* the coin test. The brief says "~3.5 mm". EUR-Lex 729/2014 could not be read here (rate-limited). |

Consequences:
- The estimator uses only the 23.25 mm diameter for scale, plus the 2.33 mm thickness for the silhouette model.
- The brief's "gold ring visible ⇒ < ~3.5 mm" gate is **not implemented**.
- The renderer randomises the ring width between 3.0 and 3.7 mm to show that nothing depends on it.
- If the owner wants the gate, measure a real coin with calipers on Friday.

## 2. Capture protocol (receptionist, about 15 s per groove, 3 photos per tyre)

On-screen text is in Spanish (the UI language). Coin = any €1 coin; the reception desk keeps one.

1. **Where to put the coin.**
   - Loose tyre: stand it upright and use the top (12 o'clock).
   - Mounted front wheel: turn the steering to full lock and use the most accessible upper part of the tread.
   - In all cases avoid the ▲TWI wear-bar marks.
2. **Insert the coin.** Push it edge-first into the groove until it touches the bottom. Then **tip it towards you so it rests against the groove wall nearest the phone** ("apóyala contra la pared más cercana a ti").
   - This removes parallax: the occluding rubber edge then lies in the coin's own face plane (section 4).
3. **Frame the photo.** Hold the phone **level with the tread, looking slightly down (5–20°)**, about 10–20 cm away.
   - A live level bar from the phone's gravity sensor turns green inside 5–20°.
   - The coin must fill **≥ ¼ of the frame width**. The overlay circle shows this; it gives ≥ 250 px at 1080p (see the resolution curve).
4. **Take the photo.** The app stores the gravity vector with it. Repeat for **inner, centre and outer**: the screen steps through the zones in that order, and the order is the zone assignment.
5. **Quality gates** (worker warnings → amber prompt to retake; never blocking):
   - `coin_not_found`;
   - `coin_small_in_frame` (< 120 px);
   - `rim_fit_poor` (rim residual > 1 px);
   - `coin_leans_a_lot` (> 35°): "ponla más recta, pegada a la pared".

Note: the time per tyre (3 × insert + shoot) is an estimate, not measured.

## 3. Algorithm (`worker/rodi_worker/coin.py`)

1. **Find the coin.**
   - The gold (nickel-brass) ring is segmented in HSV: hue 8–40, S ≥ 60, V ≥ 60.
   - Pieces split by glare or relief are merged, and the convex hull is taken. It covers the visible coin, and it closes along the occluding rubber edge where the groove hides the bottom.
2. **Sub-pixel edges.** 720 radial rays from the hull centre. On each ray:
   - find where it leaves the hull;
   - search a ±8 % window around that point for the strongest bright→dark step on "gold-ness" (V·S), which separates nickel-brass from any grey or white background and from rubber;
   - where the silver core meets rubber and gold-ness has no step, use brightness V instead;
   - refine with a parabola.
3. **Occluder + rim, found jointly.** Greedy RANSAC proposes up to 6 line hypotheses. For each, a RANSAC ellipse is fitted only to points on the coin side of the line. A hypothesis is accepted only if:
   - the coin centre is "above" the line (opposite to gravity in the image, or image +y without IMU, with ±66° tolerance);
   - the line cuts the ellipse;
   - the occluder points lie inside the ellipse.

   Score = rim inliers + occluder inliers. The occluding edge is then re-sampled densely with profiles perpendicular to it, on V.
4. **3-D pose of the coin.**
   - The perspective image of the coin is fitted directly to the rim points (5 parameters: front-face centre C, normal n). The known radius R = 11.625 mm fixes the scale.
   - The silhouette model is a **thick disk**: the boundary of the union of the front-face and back-face ellipses (back = C − 2.33·n). It uses signed Sampson distances, Huber IRLS and Levenberg–Marquardt.
   - Initialisation:
     - both solutions of the classic circle-pose two-fold ambiguity;
     - four protocol-prior poses: the coin plane contains the occluder direction and leans 0/15/30/45° from the tyre radius towards the camera.
   - Selection: the lean must be plausible (−5…60°). Among candidates within 5 % of the best cost, which the data cannot tell apart, the smallest |lean| wins.
   - The focal length comes from capture metadata, then EXIF `FocalLengthIn35mmFilm`, then a 26 mm-equivalent default. A 10 % focal error changed the MAE by < 0.001 mm.
5. **Depth along the coin plane: chord/sagitta geometry.**
   - Occluder pixels are back-projected onto the front-face plane.
   - In that plane, fit h(a) = h₀ + b·a − a²/(2R_tyre): a line plus the tread's circumferential curvature, a fixed prior. R_tyre = 315 mm, or the value from the L1-decoded size via `tread.TyreRadiusMM`.
   - s = distance from the circle centre to that curve at the foot point. Then **d_coin = R − s**. This is identical to the sagitta of the visible chord c: R − √(R² − c²/4). It is unit-tested.
6. **Lean (tilt) correction.**
   - The gauge measures along the tyre radius r̂, so **d = d_coin · (ê_up · r̂) = d_coin · cos φ**.
   - r̂ = −gravity (IMU; coin at 12 o'clock), projected orthogonal to the occluder tangent.
   - Without IMU, r̂ is rebuilt from an assumed camera elevation θ₀ = 12°, the middle of the protocol's 5–20° (default; env `RODI_L3_ASSUMED_ELEV_DEG`). The evaluation used θ₀ = 10°.
   - Why it works: the first-order sensitivity of d to an error in the fitted tilt is ∝ sin(θ_camera), so a near-level camera gives a depth that barely depends on the pose. The IMU fixes the rest.
7. **Optional parallax term** for a coin that does *not* touch the near wall: d += gap·tan(elevation). The default gap is 0, which is the protocol.
8. **Outputs.** Raw mm (no calibration), confidence, warnings, a debug PNG (fitted rim ellipse, rim and occluder points, d / d_coin / lean), and `diag` (d_coin, lean, view angle, elevation, coin px, rim rms, IMU used).
   - Confidence is a heuristic multiplier, **not a probability**: ×0.6 for a small coin or a poor rim fit, ×0.85 without IMU, ×0.7 for lean > 35°.

IMU transport (`coin.capture_meta_from_jpeg`):
- Our capture app writes `{"rodi":1,"gravity_cam":[gx,gy,gz],"tread_plane":"top","focal_px"?:f}` into the JPEG **COM segment**, so a files-only grader still gets it. `meta.captures[]` on `/tread/measure` overrides it.
- Camera frame: x right, y down, z forward.
- Web (TODO): g_cam = (−aₓ, a_y, a_z)/|a| from `DeviceMotionEvent.accelerationIncludingGravity` in portrait.
  - Check on the demo phone: lying flat, screen up, it must give (0, 0, 1).
  - iOS has the opposite sign convention and needs `requestPermission()`.

## 4. Go side (`internal/tread`)

- **`measure.go`.** `NewMeasurer(workerURL, cal)` is now the real worker-backed implementation. `NewMeasurerWith(client, cal, Options)` exists for tests.
  - **Zone assignment, in `AssignZones`:**
    - a hint wins: `filename` when the file suffix matches, otherwise `ui_step`;
    - images without a hint get the protocol order INNER → CENTER → OUTER (`order`), repeating, and skipping zones already hinted;
    - a single unhinted image becomes CENTER (`single_image`).
  - Per zone: the **median** of the calibrated readings and `n_readings`.
  - **Missing zones are filled** with the mean of the measured zones (`filled`, confidence ×0.5, a warning). The grader scores 3 zones, and a same-tyre estimate beats null. This is controlled by `Options.FillMissingZones`. **Confirm with RODI (Q2).**
  - Values are clamped to [0, 20] and rounded to 0.1. `Finalize` gives min, mean and the **traffic light**: <1.6 ILLEGAL · [1.6, 3) CHANGE · [3, 4] PLAN · >4 OK (unchanged and already tested).
  - No coin in any image ⇒ `ok:false`, all depths `null` and an error. Never 0.
  - Debug PNGs are written when `--debug` is set.
- **`calib.go` (calibration hook).**
  - `LoadCalibration` reads `calib/l3.json`; a missing file means identity, plus the warning "uncalibrated".
  - `CalibrationFor(method)` picks the row; `FitLinear` and `FitLOTO` fit it.
  - FitLOTO reports the leave-one-tyre-out MAE, % ≤ 0.5 and ≤ 1.0 mm, the Bland-Altman bias and the MAE below 3 mm.
- **`cmd/rodi-l3cal`.** Reads `labels.csv` (`tyre,zone,file,gauge_mm`), measures each photo raw through the worker, fits, merges the result into `calib/l3.json` and prints the report.
- **`cmd/rodi-grade`.** Loads `--l3-calib` (default `calib/l3.json`) and passes the debug directory.

## 5. Error budget (analytic, mm). Estimates unless marked measured

| Term | Size | Handling |
|---|---|---|
| Parallax, upright coin with gap g to the occluder, elevation θ | −g·tan θ. **Measured:** −0.33 (g 1.5, 10°), −0.61 (1.5, 20°), −0.70 (3, 10°), −1.26 (3, 20°) | Protocol: coin rests on the near wall, so g = 0 (measured 0.02–0.04 MAE) |
| Coin lean φ (wide groove, shallow depth: φ up to ~50°) | d_coin − d = d(1/cos φ − 1). **Measured** without correction: MAE 0.58, p90 1.8 | IMU lean correction (measured MAE 0.11). Without IMU, the assumed-elevation error grows with \|θ − θ₀\| (measured −0.44 bias at 30° vs θ₀ = 10°) |
| Milled edge (thickness) seen in the silhouette | Up to t·sin α ≈ 1–2 mm offset of the top rim at α = 30–60° | Thick-disk silhouette model. **Measured:** thin model 0.196 vs thick 0.106 MAE |
| Coin edge sitting on a rounded groove floor (fillet radius r_b) | r_b − √(r_b² − (t/2)²): r_b = 1.5 → 0.55, r_b = 2 → 0.37, r_b = 3 → 0.23 mm (coin reads shallow). *Estimate; invisible to the camera* | Saturday bias calibration. Spread across tyre models is unknown |
| Coin sinks into soft rubber when pushed | ~0.1 mm? *Guess* | Calibration |
| Tread curvature across the visible chord (~20 mm) | ≈ c²/(8R) ≈ 0.16 mm if ignored | Modelled with a fixed prior (315 mm). The rendered radius varied 290–345 mm |
| Focal length unknown | **Measured:** +10 % focal → ΔMAE < 0.001 | EXIF / 26 mm default |
| Resolution | **Measured:** coin 60 px → 1.07 MAE; 90 → 0.41; 130 → 0.19; 250 → 0.12; 350 → 0.06; 500 → 0.03 | Overlay forces ≥ ¼ frame width; gate < 120 px |
| Gauge itself (RODI's ground truth) | ±0.1 mm typical for a dial or digital gauge? *Estimate* | Median of 3 gauge readings (bench protocol) |

## 6. Synthetic renderer (`worker/l3sim/coin_render.py`)

**Scene.**
- Exact analytic ray casting: the tyre is a cylinder (radius 290–345 mm) with five circumferential grooves cut as annular slots, 6–11 mm wide, with their own depths.
- The coin is a thick disk (23.25 × 2.33 mm) with:
  - a gold ring of random width 3.0–3.7 mm and a silver core;
  - a raised-lip ring and random relief strokes;
  - a milled gold edge.
- **Lean mode:** the front face rests on the near-wall top edge. The bottom contact sits anywhere across the floor, or on a drafted wall at 3–15°.
- **Vertical mode:** the coin stands upright with a gap to the near wall.

**Camera.** Pinhole, 26 mm-equivalent FOV, 100–220 mm distance, elevation, yaw ±15°, roll ±20°, coin off-centre in the frame.

**Shading and degradation.**
- Lambert + Phong.
- Specular glare blobs (0–2), which can sit on the rim or on the rubber; wet-rubber specular.
- Random backgrounds, from dark to bright grey.
- Adaptive 4×4 supersampling on material edges.
- Gaussian blur σ 0.5–1.4 px, sensor noise 1.5–5 DN, gamma, JPEG q75–95.

**Ground truth.** The gauge depth, plus φ, d_coin, gravity in camera coordinates, focal, principal point and the true pose. Only the window around the coin is rendered (2 × coin px), with the full-frame intrinsics.

**Not modelled.** Shadows or ambient occlusion in the grooves, drafted or U-shaped groove walls and floors (section 5), TWI bars, stones, water or dirt in the groove, a worn or dirty coin, rolling shutter, real coin colour under sodium or LED light, phone ISP sharpening, and hands or fingers in the frame.

## 7. Measured results (synthetic only; `L3-B-data/results/summary.md`, per-image CSVs alongside)

Main set: 150 random protocol-compliant scenes.
- d ~ U(1, 8.5) mm.
- Lean: half on a drafted wall at 3–15°, half free (up to 50°).
- Elevation 2–20°.
- Coin 160–420 px.
- Glare blobs on 2/3 of the scenes.
- IMU gravity perturbed by N(0, 1.5°).

| variant (main set, n=150) | detected | MAE | median | p90 | bias | ≤0.5 | ≤1.0 | MAE d<3 mm | MAE after 2-fold gain/bias |
|---|---|---|---|---|---|---|---|---|---|
| **imu** (shipped default when gravity is present) | 149 | **0.106** | 0.046 | 0.213 | +0.037 | 99 % | 99 % | 0.174¹ | 0.120 |
| no_imu (assumed elevation 10°) | 149 | 0.210 | 0.121 | 0.458 | −0.014 | 91 % | 99 % | 0.267 | 0.233 |
| imu, thin-disk silhouette | 149 | 0.196 | 0.107 | 0.291 | −0.099 | 93 % | 96 % | 0.140 | 0.193 |
| imu, "front rim or silhouette" model | 149 | 0.127 | 0.053 | 0.265 | −0.005 | 97 % | 98 % | 0.101 | 0.128 |
| imu, no lean correction | 149 | 0.575 | 0.144 | 1.792 | +0.570 | 68 % | 80 % | 0.592 | 0.651 |
| imu, focal +10 % | 149 | 0.106 | 0.051 | 0.215 | +0.030 | 99 % | 99 % | 0.173 | 0.122 |

¹ One outlier (m071: lean 50°, glare at the occluder end, d = 2.88 mm read as 6.6 mm) dominates. The other 32 have a median of 0.04 mm.

On a synthetic set with no systematic error, the gain/bias calibration does not help: 0.106 → 0.120 with 2-fold cross-validation. Its job is the real-world bias in section 5.

**Error vs tilt: camera elevation** (coin on a 10° drafted wall, d = 2 and 5 mm, 8 images per point).

| elevation | 0° | 5° | 10° | 15° | 20° | 25° | 30° |
|---|---|---|---|---|---|---|---|
| MAE, IMU | 0.10 | 0.07 | 0.04 | 0.04 | 0.06 | 0.04 | 0.08 |
| MAE, no IMU (θ₀ = 10°) | 0.06 | 0.06 | 0.04 | 0.11 | 0.20 | 0.26 | 0.44 |
| bias, no IMU | −0.02 | +0.05 | +0.04 | −0.11 | −0.20 | −0.26 | −0.44 |

**Error vs tilt: coin lean** (elevation 10°): MAE 0.03 / 0.05 / 0.06 / 0.04 / 0.07 mm at 0 / 10 / 20 / 30 / 40° with IMU. It is the same without IMU here, because the assumed θ₀ equals the true 10°.

**Error vs resolution** (apparent coin diameter, 8 images per point, random protocol scenes).

| coin px | 60 | 90 | 130 | 180 | 250 | 350 | 500 |
|---|---|---|---|---|---|---|---|
| detected | 7/8 | 8/8 | 7/8 | 7/8 | 7/8 | 8/8 | 8/8 |
| MAE | 1.07 | 0.41 | 0.19 | 0.22 | 0.12 | 0.06 | 0.03 |
| ≤ 0.5 mm | 43 % | 62 % | 86 % | 71 % | 100 % | 100 % | 100 % |

**Parallax** (upright coin, *not* touching the wall; bias ≈ −gap·tan θ as predicted).

| gap \ elevation | 0° | 10° | 20° |
|---|---|---|---|
| 0 mm | −0.04 | −0.00 | −0.00 |
| 1.5 mm | −0.09 | −0.33 | −0.61 |
| 3.0 mm | −0.18 | −0.70 | −1.26 |

**Breakdown of the main set (IMU), MAE:**
- glare 0.12 vs no glare 0.07;
- true lean ≤15° 0.05, 15–30° 0.12, >30° 0.22;
- d < 3 mm 0.17, 3–6 mm 0.10, ≥ 6 mm 0.08.

**Detection failures:** 1/150 in the main set, "no occluding rubber edge". The resolution set had 4/56: 1 each at 60, 130, 180 and 250 px.

**Through the real code path** (`rodi-grade l3` → HTTP worker → Go zone, calibration and status), on 4 synthetic "tyres" × 3 zones from the main set, with EXIF focal (integer mm):
- **IMU embedded in the JPEG COM segment: MAE 0.158 mm** (max 0.97).
- No IMU: MAE 0.403 mm (max 1.58). This case also carries a synthetic artefact: the renders are crops, so the principal point is wrong.
- Statuses were consistent with the readings. All elements were `ok`.

**Latency:** 0.7–2.8 s per photo on this shared 2-CPU box under load. CPU only; no GPU needed.

**Could NOT be measured here:**
- any real photo: there is no tyre, no €1 coin and no depth gauge on this box, so there is **no real MAE at all**;
- the groove-floor bias and its spread;
- real coin appearance: wear, dirt, colour casts, specular nickel-brass;
- the browser IMU sign conventions on the demo phone;
- receptionist compliance and the 20 s per tyre target;
- behaviour on mounted wheels.

## 8. Failure modes

- **No coin in the photo, or RODI shoots its own photos without our protocol** → no reading, `ok:false`, null depths. Option C or manual entry must cover this.
- **Bright background behind the coin top** (low gold/background contrast): noisy rim, `rim_fit_poor`, errors up to about 0.6 mm (m097). Mitigation: shoot from a higher elevation so the tyre is behind the coin, or put a hand behind it.
- **Strong glare on the occluding edge**, or **extreme lean (≥45°)**: wrong occluder line → gross error (m071: +3.7 mm). Flagged only by `coin_leans_a_lot` and `rim_fit_poor`.
  - TODO: a consistency gate between the hull chord and the fitted chord.
- **Without IMU**, errors grow with \|true elevation − θ₀\|: 0.44 mm bias at 30°.
- **Coin stuck on a wear bar (TWI), a stone or a sipe** → reads shallow. Mitigation: the protocol says avoid ▲, and a zone that reads < 0.6 × its neighbours should be flagged (TODO, same as risk R3).
- **Rounded or V-shaped groove floor** → a systematic shallow bias of 0.2–0.55 mm (estimate). Calibration absorbs the mean, not the spread.
- **Coin below about 130 px** (far away or low-resolution stream) → MAE ≥ 0.2 and failures. The overlay must force a close shot, and the camera must focus at 10–20 cm.
- **Mounted rear wheels** are not reachable at 12 o'clock, and the gravity prior assumes `tread_plane:"top"`. For other positions the IMU correction is wrong; the code falls back to the assumed elevation only if `tread_plane` ≠ "top" is sent.

## 9. Files changed (in `work/L3-B`)

New:
- `worker/rodi_worker/coin.py`: detection, edges, thick-disk pose fit, sagitta depth, lean and parallax correction, JPEG-COM IMU reader, debug overlay.
- `worker/l3sim/coin_render.py`, `worker/l3sim/make_dataset.py`, `worker/l3sim/eval_coin.py`: renderer, dataset and evaluation.
- `worker/tests/test_coin.py`: conic and sagitta identities, two end-to-end renders (< 0.35 mm), worker contract.
- `internal/tread/measure.go`: worker-backed Measurer, `AssignZones`, median, fill, calibration, Finalize.
- `internal/tread/calib.go`: `LoadCalibration`, `FitLinear`, `FitLOTO`.
- `internal/tread/measure_test.go`.
- `cmd/rodi-l3cal/main.go`: bench calibration CLI.

Modified (owned by L3):
- `internal/tread/tread.go`: `Request.Captures` and `Request.TyreRadiusMM`, `TyreRadiusMM()`, stub removed.
- `worker/rodi_worker/tread.py`: `/tread/measure` implementation for `eur1_coin` / `auto`.

**Shared-file changes (minimal):**
- `internal/infer/client.go`: `TreadMeta` gains `Captures []TreadCapture` and `TyreRadiusMM`, plus the new `TreadCapture` struct. Both are additive and omitted when empty.
- `schemas/tread.v1.json`: the `zone_assigned_by` enum gains `ui_step` and `filled`.
- `cmd/rodi-grade/main.go`: the new `--l3-calib` flag loads `calib/l3.json`; `--debug` writes L3 overlays to `<out>/debug`.
- `worker/tests/test_health.py`: `/tread/measure` is no longer a 501 stub. A non-image now returns 200 with `mm:null`; `method:"aruco_gauge"` still returns 501 in this copy.

Not touched: `web/` (the TreadCapture overlay, level bar and COM writer are TODO), `internal/api` (the TREAD job wiring is TODO).

## 10. How to run

```bash
cd work/L3-B
go build ./... && go vet ./... && go test ./...           # green
cd worker && uv sync --extra dev && uv run pytest -q      # 6 passed
uv run uvicorn rodi_worker.main:app --port 8090 &         # worker
cd .. && go run ./cmd/rodi-grade l3 --in tyres/ --out out/l3 --worker http://127.0.0.1:8090 --debug
# tyres/: <id>_inner.jpg <id>_center.jpg <id>_outer.jpg (or one sub-dir per tyre)
# synthetic study (about 30 min render + 10 min eval on 2 CPUs):
cd worker && uv run python l3sim/make_dataset.py --out ../../L3-B-data --procs 2
uv run python l3sim/eval_coin.py --data ../../L3-B-data --out ../../L3-B-data/results
# Saturday calibration:
go run ./cmd/rodi-l3cal --labels calib-data/labels.csv --worker http://127.0.0.1:8090 --out calib/l3.json --rows out/l3cal_rows.csv
```

## 11. Effort remaining (estimates) and owner actions on the laptop

| Task | h |
|---|---|
| Friday: 10–20 real photos at home (any tyre, a €1 coin, a €5 depth gauge) through `rodi-grade l3 --debug`. Tune the HSV gold thresholds and the window sizes on real colours. **This is the first real test of the method.** | 2 |
| Web `TreadCapture.tsx`: coin overlay circle (≥ ¼ width), level bar from DeviceMotion, write gravity JSON into the JPEG COM segment (or send `captures` meta), iOS permission, zone stepper | 3 |
| API: TREAD upload → `l3.tread` job → `Measure` with `Captures` from `media.quality` → `tread_readings` + SSE | 1.5 |
| Saturday bench: ≥ 30 gauge-labelled grooves (3 readings, median), `rodi-l3cal`, compare with options A and C at 15:00 | 2 |
| Gates: hull-chord vs fitted-chord consistency; TWI/neighbour outlier flag | 1 |
| **Total** | **≈ 9.5** |

Owner actions:
1. Merge the files listed in section 9 into the repo, including the 4 shared-file edits.
2. Buy 2–3 €1 coins (bright, not worn). Check the ring width and thickness with calipers if the gate is wanted.
3. On the demo phone, verify the gravity sign: flat, screen up → (0, 0, 1) in camera coordinates.
4. Ask RODI Q1 and Q2: can our coin and app be in the test photos (B is impossible otherwise)? Which groove counts as "inner"? One gauge reading per zone?
5. Keep `FillMissingZones` on for grading only if RODI scores three zones.
