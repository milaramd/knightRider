# L3 — Review and merge (tread depth, 300 pts + tie-breaker)

Merged code: `/home/claude/rodi/work/L3-REVIEW/`. Patch against `repo/`: `docs/03-levels/L3/merged.patch`.
- 47 files, no binaries; `patch -p0 --dry-run` applies cleanly to a fresh copy of `repo/`.
- The diff also excludes `__pycache__` and `.pytest_cache`: `repo/` contains stale `.pyc` files.
Green: `go build ./... && go vet ./... && go test ./...`; worker `pytest` 22 passed; `tsc --noEmit` and `vite build` pass.

**Every accuracy number below is SYNTHETIC.** There is no real tyre photo with a gauge reading on this box. The stick and card numbers come from A's ray tracer; the coin numbers come from B's renderer, which shares its geometry with B's estimator ("inverse crime"), so the coin numbers are more optimistic than the others. The real ranking is decided at the venue bake-off; the rule for it is in §5 and is implemented in `rodi-l3-calib`.

## 1. Decision

**A hybrid. One Go package, one worker router, and all three reference methods shipped behind it.** The venue data decides the order.

| Part | Taken from | Why |
|---|---|---|
| Worker router `tread_router.py` + dispatcher `tread.py`, option C `tread_noref.py` (off by default) | **C** | The router is the only safe way to run B (§4). C's honesty rules are kept. |
| ArUco card A1 + depth stick A2 (`tread_aruco.py`, `aruco.py`, `l3_targets.py`), printable `assets/l3/*.pdf`, ray-traced sim `tools/l3/sim` | **A** | The stick has the lowest MAE in every stress condition. |
| €1 coin (`tread_coin.py`, `coin.py`), coin renderer `worker/l3sim` | **B**, hardened | Nothing to print, and it is the brief's own hint. It ships as an automatic method behind the router. |
| Go `internal/tread` (`measure.go`, `calib.go`) | **A**'s aggregation as the base, plus B's single-photo zones, `ui_step`/`filled`, captures and radius, plus C's honesty rules | See §6 |
| Calibration CLI `cmd/rodi-l3-calib` | **A**, plus the bake-off decision rule (new) | Its leave-one-tyre-out (LOTO) model selection protects the bench fit from overfitting. |
| Capture screen `TreadCapture.tsx` | **A**'s screen, plus per-method guidance, coin overlay, level bar and gravity → JPEG COM (B's TODO, done) | §7 |
| Cross-evaluation harness `tools/l3/crosseval.py` | new | §3 |

**Default method order (worker `RODI_L3_ORDER`, UI `VITE_L3_ORDER`): `aruco_stick, eur1_coin, profile_card`.** Option C is the last resort and stays off; it returns null plus a manual-entry warning.

## 2. Scoring per merge criterion (numbers reproduced here)

Each row was re-run by the reviewer. "Merged pipeline" means the method ran through router → option → Go zones → `rodi-l3-calib` LOTO, with the bench labels using a simulated gauge (truth + N(0, 0.08), 0.1 mm display, median of 3).

| Criterion | A2 stick | B coin | A1 card | C no-reference |
|---|---|---|---|---|
| **1. Metric**: LOTO MAE, merged pipeline, clean renders | **0.157** (n 60, 100 % ≤ 0.5, cover 100 %) | 0.194 with IMU (n 84, 98 %, cover 93 %); 0.267 without IMU | 0.285 (n 60, 85 %, cover 100 %) | DA-V2 Small 1.94 mm (n 21/30), worse than a constant prior (1.82). Ships OFF, so null. |
| Option's own claim → reproduced | 0.157 → **0.157**; `rodi-grade` 0.158 → **0.158** | 0.106 own eval; `rodi-grade` in-imu 0.158 → **0.158** (same files) | 0.271 → **0.271** (`rodi-grade`); 0.285 after the JPEG re-encode of the harness | proxy table reproduced exactly (0.49 / 0.43 / 0.92 …); DA-V2 2.41 (n 44/60) → 1.94 (n 21/30) |
| **2. Robustness**: "bad phone" (blur 1.5 + ½ res + noise + glare + JPEG 70) | **0.208**, cover 98 % | 0.351, cover 84 % | 0.519, cover 98 %, MAE < 3 mm **1.97** | n/a |
| Real coin-less frames (226): photos given a number, behind the router | **0** | **0** (B alone: 90 numbers + 3 crashes; hardened alone: 67 + 0) | **0** | **0** |
| Other agent's angles (A's renderer, B-style yaw ±15°, roll ±20°, elevation 2–20°) | 0.183 (n 20), 100 % ≤ 0.5 | elevation 0–30°: 0.04–0.08 with IMU; 0.17–0.37 without IMU above 17° | roll ±20°: 0.54 overall, 0.084 without a wear bar under the tangent (8/20 shots had one). yaw ±15°: 13/20 returned; after Go's aim gate only 5/20 kept | — |
| **3. Receptionist s/tyre** (estimates, unmeasured) | ~20 s (3 photos), works on mounted wheels | ~15–25 s (3 photos), mounted fronts only at 12 o'clock | ~15 s for one pass, ~30 s for two; loose tyres only | < 20 s (no protocol) |
| **4. Code** (runtime lines) | `tread_aruco` 420 + `aruco` 226 + `l3_targets` 138 | `coin` 820 + `tread_coin` 80 | shared with A2 | `tread_noref` 471 + router 217 |
| **5. Setup risk on the Arch laptop** | opencv-contrib only (already a dependency) | none extra; browser IMU sign convention to check on the demo phone | same as A2 + glue onto a rigid 90° block | torch + transformers (`gpu` extra); off by default |

What decides the ranking:
- **The stick** is the best or tied-best in every condition. It is the only method that stays ≤ 0.21 mm under the bad-photo stack. It works on mounted wheels. Its renderer is independent of its estimator.
- **The coin** is accurate on clean renders, but:
  - it is weak to glare (0.343, coverage 78 %);
  - it needs the phone IMU (0.267 without it);
  - it has a gross-error mode (2 of 84 readings off by > 3 mm: m071 and m019, a wrong occluder line);
  - its numbers are optimistic (shared geometry with the estimator, plus an unmodelled +0.2–0.55 mm groove-floor bias, B §5).
- **The card** needs a white backlight, the crest free (loose tyres only) and two passes against wear bars. Any single shot with a TWI under the tangent reads 1.3–1.7 mm shallow. It degrades most on bad photos.

## 3. Cross-evaluation (same perturbations, same merged pipeline)

Harness: `tools/l3/crosseval.py` (`prep` → `run` → `table`).
- Inputs: A's bench renders (10 tyres × 3 zones × 2 operators; card with 2 passes, stick with 1) and B's first 90 main-set renders (30 pseudo-tyres).
- Each condition is re-degraded identically, then scored by `rodi-l3-calib` through the worker on port 8395.
- Coin photos carry gravity (perturbed 1.5°), focal and principal point in the JPEG COM segment, exactly as the capture screen writes them. B's renders are crops, hence the principal point.
- Glare is an image-space additive specular blob. It approximates B's in-renderer glare and is not ray-traced.

| condition | stick LOTO MAE (cover) | coin LOTO MAE (cover) | card LOTO MAE (cover) |
|---|---|---|---|
| base | **0.157** (100 %) | 0.194 (93 %) | 0.285 (100 %) |
| blur σ 2 px (A-style) | **0.175** (100 %) | 0.188 (96 %) | 0.297 (100 %) |
| ½ resolution (A-style distance/res) | **0.183** (100 %) | 0.227 (94 %) | 0.326 (97 %) |
| JPEG q60 (B-style) | **0.175** (100 %) | 0.184 (92 %) | 0.285 (100 %) |
| 2 glare blobs (B-style) | **0.272** (97 %) | 0.343 (78 %) | 0.276 (98 %) |
| noise σ 6 DN | **0.160** (100 %) | 0.196 (92 %) | 0.262 (100 %) |
| bad phone (all of the above, milder) | **0.208** (98 %) | 0.351 (84 %) | 0.519 (98 %) |
| coin without IMU | — | 0.267 (93 %) | — |

Notes on the table:
- % ≤ 0.5 mm: the stick is 97–100 % in every row; the coin 82–98 %; the card 81–87 %.
- Coverage is the share of labelled grooves that got a number. The coin's coverage loss is router misses plus B's null gates; it is never a wrong number.
- A's estimator on B's renders, and B's estimator on A's renders, cannot measure anything: there is no shared reference. Both were run, and both return null:
  - A's estimator on B's 150 coin renders: **0/150** numbers;
  - hardened B alone on A's 180 card and stick renders: **0/180**;
  - the router sends A's renders 180/180 to ArUco.

Per-photo coin sweeps through the merged router (B's `elev`/`res` sets, 112 images, IMU embedded) reproduce B's curves:
- elevation 0–30°, IMU: 0.036–0.080;
- elevation, no IMU: 0.06 up to 15°, 0.17–0.37 at 17–30°;
- coin size: 0.73 (< 75 px), 0.45 (75–110), 0.18–0.28 (110–215), 0.10 (215–300), 0.05 (> 300 px). **The ≥ ¼-frame overlay is required.**

## 4. Router verification (`worker/tools/eval_router.py`, extended)

| set | n | expected | correct |
|---|---|---|---|
| C: ArUco card / €1 / €2 (by design NONE) / plain tread, synthetic | 60 each | ARUCO / COIN / NONE / NONE | 60 / 60 / 60 / 60 |
| **RODI walk-around frames, 1 fps, 5 videos (real)** | 226 | NONE | **226/226** |
| same frames + 2 glare blobs + noise + JPEG 60 (real, perturbed) | 226 | NONE | **226/226** |
| A1 card renders / A2 stick renders (A's bench) | 120 / 60 | ARUCO | 120/120, 60/60 |
| same, bad-phone perturbation | 120 / 60 | ARUCO | 120/120, 60/60 |
| B main renders | 150 | COIN | **141/150** (was **59/150** before the reviewer's fix) |
| B elevation 0–30° / resolution 60–500 px / lean / upright + gap | 56 / 56 / 40 / 27 | COIN | 56 / 54 / 40 / 26 |
| B main, bad-phone perturbation | 90 | COIN | 78/90 |

End to end with `rodi-grade l3` on all 226 real frames (one tyre per frame): **226 `ok:false`; every numeric key null, `confidence` null, `MANUAL_ENTRY_REQUIRED`, 0 numbers.**
- Forcing each method on the 226 real frames and on the 226 perturbed ones (receptionist picked the wrong object) also gives **0 numbers** for coin, stick and card.
- All 270 graded outputs validate against `schemas/tread.v1.json` (jsonschema, Draft 2020-12).

Reviewer fixes found by this verification:
1. **Router coin recall 39 % → 94 % on B's renders, still 0 false positives.** C measured 23/30 on a sample; on all 150 renders it was 59/150.
   - The "dark rubber outside the rim" guard required V < 0.5 × gold. Rubber in B's renders sits at about 0.6 × gold. The guard is now 0.7 (`RODI_COIN_DARK_RATIO`). Recall plateaus from 0.7 to 0.9 with 0/226 false positives.
   - The colour test also gained **ellipse candidates**: a coin seen at an angle is an ellipse, and the circle test missed it.
2. **B must never run unguarded.** B alone gave a number on 90/226 coin-less real frames (C measured 29/76 on every third frame) and crashed on 3 (`cv2.fitEllipse` with < 5 points).
   - The crash is fixed.
   - The null gates are `depth_out_of_range` and `rim_unsupported` (< 60 rim points or a NaN fit). With them, B alone still gives 67/226, because some false fits have confidence 0.85.
   - The router therefore runs B **only when it saw a €1 coin, even when the method is forced**. The fix is in the worker, not just the UI.
3. **Captures were mis-indexed behind the router.** Each image is sent alone to an option module, but B read `captures[i]`. Fixed: `_sub_meta` slices the capture entry per image. Without the fix, every photo after the first lost its IMU.
4. **A now probes when the router sees nothing.** A's full-resolution marker detector runs (0 false positives on 452 real and perturbed frames), so a target the ≤ 1280 px router misses is still measured.

## 5. Default order and the venue bake-off decision rule

**Default (before venue data): stick → coin → card.**
- Stick: lowest MAE in all 8 conditions, robust to the other agent's angles, works on mounted wheels, printable for under €3.
- Coin: no-print automatic fallback. The receptionist always has one; it is the brief's hint; its accuracy is good when the IMU and the ¼-frame rule are met.
- Card: last. Loose tyres only, two passes, wear-bar risk per shot, worst under bad photos.

**Bake-off rule** (implemented: `tread.Decide`, printed by `rodi-l3-calib`, written to `calib/l3.report.json` → `decision`):
1. **Same grooves for every method.** Use ≥ 10 tyres (≥ 30 grooves), 2 operators, gauge median of 3 at the chalk mark. The folder layout `calib-data/<tyre>/<card|stick|coin>/<operator>/<pass>_<zone>.jpg` tells the worker which method to force. The router still has to see the object.
2. **Eligible** = ≥ 5 tyres **and** coverage ≥ 80 %. Coverage = grooves with a number ÷ (labelled grooves × operator sessions). A method that nulls often is not a primary.
   - With `--mounted-only` (RODI tests on cars), the card is not eligible.
3. **Rank by the chosen calibration model's LOTO MAE.** The model is identity, bias or gain+bias; a richer model must win by > 0.02 mm.
4. **Tie (≤ 0.05 mm)** goes to, in order:
   1. the higher % ≤ 0.5 mm;
   2. fewer seconds per tyre (`timing.csv`);
   3. fewer retakes;
   4. the method that works on mounted wheels.
5. **Primary** = rank 1. **Fallback** = rank 2. Set `RODI_L3_ORDER` on the worker and `VITE_L3_ORDER` on the web to the printed order. If the primary's LOTO MAE is > 0.5 mm, the CLI prints "iterate until 19:00".
6. Option C is never ranked. Turn on `RODI_L3C_DEPTH=1` only if it beats the bench's constant-prior MAE by > 0.3 mm (C's rule).

## 6. Merged Go package (`internal/tread`)

**Zones**
- Card photos: A's lateral-order clustering with a hint-consistent primary groove. The 0.08 aim gate and the occlusion-limited secondaries are kept.
- Single-reading photos (stick, coin, C):
  - the hint wins: `filename` when the file suffix agrees, else `ui_step`;
  - next, the worker's own `geometry`;
  - otherwise the protocol order over the zones not yet hinted (B);
  - a lone unhinted photo is CENTER (`single_image`);
  - a lone no-reference estimate is pooled into all zones (C).

**Repeats**
- A's rule: confidence-weighted mean, or the **max** when readings differ by > 0.8 mm (a wear bar only reads shallow).
- Occlusion-limited readings are dropped when a clean one exists.

**Calibration, rounding, status**
- Calibration is per method (`calib/l3.json`); a method without calibration gets the warning `uncalibrated: …`.
- Values are clamped to [0, 20] and rounded to 0.1, and the traffic light is computed from the **rounded** minimum (1.59 → 1.6 = CHANGE, unit-tested).

**Honesty (C)**
- No reading: every numeric key is null, `confidence` is null, `ok:false`, error "enter by hand" and `MANUAL_ENTRY_REQUIRED`. Never 0 (tested on the marshalled JSON).
- No-reference readings are capped at confidence 0.3.
- The reported reference is the weaker one on a tie.
- `AllowCloud` is never set by `rodi-grade`.
- `PriorMM` and `FillMissingZones` (B's fill, `zone_assigned_by:"filled"`, `--l3-fill-missing`) are both **opt-in**.

**Calibration CLI** (`cmd/rodi-l3-calib`, B's `rodi-l3cal` dropped): A's labels/raw CSV, LOTO identity/bias/gain+bias, BA bias/LoA, MAE < 3 mm, status agreement, plus `--timing`, `--mounted-only` and the decision.

Tests: `measure_test.go` (A, 8 tests) and `merged_test.go` (11 tests). The new tests cover UI-step hints and captures forwarding, single-photo CENTER, fill opt-in, the no-reference cap and pooling, null-never-zero JSON, the prior opt-in, mixed methods with the weaker reference, order skipping hinted zones, the HTTP contract, the radius, `Decide` and `ParseTiming`.

## 7. Capture screen (`web/src/screens/TreadCapture.tsx`)

**Method toggle** in the bake-off order (`VITE_L3_ORDER`). Each method has three Spanish guidance steps and its own overlay:
- stick: a frame;
- coin: a circle covering ≥ ¼ of the frame width;
- card: crosshair plus magenta line.

**Level bar** from `DeviceMotionEvent`, with the iOS permission request and sign flip. The green band is the method's look-down window: stick 8–15°, coin 5–20°, card ±3°. The phone's gravity is written into the JPEG COM segment (`{"rodi":1,"gravity_cam",…}`), so the coin's lean correction also works in files-only grading.

**Shot plan**: 3 zones per method; the card adds an optional second pass. Each upload carries its `zone_hint`.

**Fallbacks**
- "¿No detecta la referencia? Prueba con …" names the next method in the order. The card is never offered on rear wheels.
- Manual entry: three ±0.1 mm steppers with `source: MANUAL`.

## 8. Files

**Owned by L3** (new or replacing stubs):
- `internal/tread/{measure.go, calib.go, measure_test.go, merged_test.go}`; `internal/tread/tread.go` (stub removed; `Request` gains `TyreRadiusMM`, `DebugDir` and `Captures`; `TyreRadiusMM()`; `CaptureMeta`).
- `cmd/rodi-l3-calib/main.go`.
- `worker/rodi_worker/{tread.py (router dispatcher), tread_router.py, tread_noref.py, synth_tread.py (dev/test renderer), tread_aruco.py, aruco.py, l3_targets.py, tread_coin.py, coin.py}`.
- `worker/tests/{test_tread_aruco.py, test_tread_coin.py, test_tread_router.py, test_tread_merged.py}`.
- `worker/l3sim/*` (B's renderer), `worker/tools/{eval_l3c.py, eval_l3c_dav2.py, eval_router.py}` (C).
- `tools/l3/*` (A: assets generator, focal tool, scorer, templates, `sim/`) plus `tools/l3/crosseval.py`.
- `assets/l3/{profile_card_a4, depth_stick_a4}.{pdf,svg}`. The PDFs are hand-written text PDFs, so they are inside the patch.
- `web/src/screens/TreadCapture.tsx`.

**Shared-file changes (minimal, all additive):**
- `internal/infer/client.go`:
  - `TreadMeta`: `TyreRadiusMM`, `Captures`, `AllowCloud`;
  - new `TreadCapture`;
  - `TreadZone`: `Method`, `Router`, `Groove`, `XMM`, `WidthMM`, `RaySlope`, `VisibleLimitMM`, `ElevationDeg`;
  - new `TreadImageInfo`;
  - `TreadResponse.Images`.
- `cmd/rodi-grade/main.go`:
  - `--calib` (default `RODI_L3_CALIB` or `calib/l3.json`; a warning when missing) and `--l3-fill-missing`;
  - L3 overlays are always written to `<out>/debug`;
  - imports `infer` and `path/filepath`, plus an `envOr` helper.
  - **`internal/grade/grade.go` is NOT changed.**
- `schemas/tread.v1.json`: the `zone_assigned_by` enum gains `ui_step` and `filled`. No new keys, so `types.ts` is unchanged.
- `worker/pyproject.toml`: `transformers` added to `gpu`; new `sim = ["numba>=0.60"]`. `worker/uv.lock` re-locked.
- `worker/tests/test_health.py`: `/tread/measure` returns 200 with a null reading, not 501.
- `Makefile`: targets `l3-assets`, `l3-calib` and `l3-sim`; `rodi-l3-calib` added to `build`; the help regex accepts digits.

## 9. Remaining work (hours, estimates)

| Task | h |
|---|---|
| API job `l3.tread`: gather TREAD media + `media.quality`/captures → `Measure` → `tread_readings` + SSE (the measurer is ready) | 1.5 |
| Capture screen: show worker warnings and retake reasons, the debug overlay and the traffic light after the job; open the manual panel on `MANUAL_ENTRY_REQUIRED` | 1.5 |
| First real photos (Friday at home, any tyre, stick + coin + card, €5 gauge): tune A's `_edge_down` thresholds and B's HSV gold thresholds on real rubber; check the router on real coins (`RODI_COIN_DARK_RATIO`) | 3 |
| Coin: hull-chord vs fitted-chord consistency gate (B's TODO); flag a zone reading < 0.6 × its neighbours (R3) | 1.5 |
| Bake-off data at the venue + `make l3-calib` + set the order | 2.5 (Sat 09:00–15:00) |
| **Total before the venue** | **≈ 7.5** |

## 10. Owner's to-do (laptop and venue)

1. **Friday.**
   - Print `assets/l3/*.pdf` at 100 % and check the 80/100 mm bars.
   - Laminate and cut 4 sticks on the "tallar aquí (0)" line.
   - Glue 2 cards onto rigid 90° blocks.
   - Have 3 bright €1 coins and a digital gauge.
2. **Demo phone.**
   - Run `tools/l3/focal.py` at the app's capture resolution, then set `RODI_L3_FOCAL_PX` and `RODI_L3_FOCAL_REF_W`.
   - Check the gravity sign: lying flat, screen up, the COM must read `gravity_cam ≈ (0, 0, 1)`. On iOS, grant motion permission.
3. **Saturday 09:00: ask RODI Q1/Q2.**
   - Can our object be in their photos?
   - Mounted or loose tyres? (→ `--mounted-only`)
   - Which groove is CENTER on 4-groove tyres?
   - Are three zones scored? (→ `--l3-fill-missing` only if a null zone scores worse)
4. **Saturday until 15:00.** Collect the bench in the layout of §5, then run `make worker` and `make l3-calib DATA=calib-data`. Set `RODI_L3_ORDER` and `VITE_L3_ORDER` to the printed order and commit `calib/l3.json`.
5. **Sunday 06:00.** Re-fit with the extra tyres.

## 11. Open risks

| Risk | Note |
|---|---|
| **All accuracy is synthetic.** The coin's is the most optimistic (inverse crime). | Only the venue bench measures real MAE; the decision rule is built for that. |
| Real rubber or lighting breaks a detector: card silhouette, stick occlusion edge, coin gold segmentation | Friday home test; debug overlays are always written. |
| Router coin threshold 0.7 tuned on B's renders | Real rubber is darker than rendered, so recall should hold. False positives held at 0/452 real/perturbed frames, but no real *coin* photo exists here. |
| Coin gross errors (2/84: wrong occluder line) and groove-floor bias (+0.2–0.55 mm, estimate) | Calibration absorbs the mean bias, not the spread. A second photo per zone would let the max/mean rule catch outliers. |
| A wear bar under a single card shot or under the stick (−1.3 to −1.7 mm) | Two card passes; "evita ▲TWI" in the guidance; the max-of-repeats rule. |
| RODI shoots its own photos without our object | L3 returns null plus manual entry. C is off because its measured accuracy is no better than a constant guess. |
| No real coin under the browser IMU path | Without IMU the coin MAE was 0.267 (synthetic). `RODI_L3_ASSUMED_ELEV_DEG` default 12°. |
