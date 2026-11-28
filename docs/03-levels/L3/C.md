# L3 — Option C: no reference object (last resort) + the method router

Work copy: `/home/claude/rodi/work/L3-C/`. Go and the worker both build and test green: `go build ./... && go vet ./... && go test ./...` and `uv run pytest` (7 tests).

## 0. Verdict first

- **No-reference tread depth does not reach the brief's 1 mm partial band with any method we can run.** The only scale-free cue in an uncontrolled photo is the 1.6 mm wear bar (TWI). The geometry that uses it works when the relative depth is near perfect: MAE 0.43–0.49 mm on synthetic renders. Off-the-shelf monocular depth does not supply that depth. The real Depth Anything V2 Small, run on the same renders, gives **MAE 2.41 mm**. A constant guess on the same set gives **MAE 1.82 mm**, so the network is worse than guessing.
- **Consequence: the depth voter ships OFF** (`RODI_L3C_DEPTH=1` turns it on). With it off, option C returns `null` plus warnings. Go turns that into `ok:false` ("enter by hand / gauge"). This follows the brief: "never output a number from nothing".
- **The router is the part of this package that matters for the score.** It is accurate (§6), and it protects option B. B's own coin finder, run alone on real RODI video frames with no coin, returned a number on **29 of 76** frames and crashed on 2. Behind the router it is never called on those frames: **0 of 226** real frames were routed to it.
- **If RODI shoots the private photos without our object, L3 is lost on those photos whatever we do.** The real mitigation is ARCHITECTURE §10 Q1: get our card or coin into their photos. A secondary one is to make sure their photos include a ▲TWI, then validate C on the bench (§9).

## 1. Approach

### Why most "no-reference cues" are not cues

| Cue | Physics | Verdict |
|---|---|---|
| Groove width in pixels | Groove width is not standardised (7–12 mm on our renders, wider on real tyres), and it does not change with wear. | Gives no depth at all. |
| Shadow length under raking light | Shadow L = d / tan(light elevation). That needs both the light angle and the mm/px scale, and neither is known in a RODI photo. A phone flash sits next to the lens, so it casts no visible shadow. | Degenerate. It only works as a ratio to the TWI shadow, which is the same principle as below. |
| Monocular *metric* depth | Error is in cm at 15–30 cm. Tread relief is 1.6–8 mm. | Useless as an absolute measure. |
| Tyre-size scale (L2 decodes 205 → tread ≈ 0.70–0.85 × 205 mm) | Gives mm/px, but only in a tangent **silhouette** view. About ±10 % in scale, so ±0.5 mm at 5 mm. | Only if RODI's photos are silhouettes. Not implemented (§10). |
| **TWI ratio** | TWIs stand **1.6 mm** above the groove floor. With any *relative* depth signal, `d = 1.6 · (floor − rib) / (floor − twi_top)`. The unknown scale **and** offset cancel. | **The one physically grounded cue. Implemented.** |
| VLM estimate | Learned priors, unmeasured accuracy. | Implemented as a voter, gated (§5). |

### How the TWI-ratio error behaves

The error grows with the square of the depth: `σ_d = d²/1.6 · σ_q`, where q = (floor − twi)/(floor − rib).

| Depth d | σ_d at σ_q = 0.03 |
|---|---|
| 2 mm | 0.08 mm |
| 4 mm | 0.30 mm |
| 8 mm | 1.20 mm |

So the method is precise near the legal limit, where the decision is made, and poor on new tyres.

Two more error sources are analytic, not measured:
- **TWI height tolerance.** We assume ±0.1 mm on 1.6 mm, about 6 %, which is ±0.5 mm at 8 mm. This tolerance is an assumption.
- **The TWI must be in the frame.** A 205/55 R16 has a circumference of about 1985 mm and usually 6 TWI positions, so they are about 330 mm apart. A close-up covering 100–150 mm of the circumference therefore contains a whole TWI with probability **≈ 0.27–0.42**. On random RODI photos, option C has no cue at all on most images.

## 2. Capture protocol (receptionist)

Option C exists for photos we do not control, so there is no protocol for those. If C is ever used on our own captures, the `TreadCapture` hint would be:

1. Find the **▲ / TWI** mark on the shoulder.
2. Frame the tread around it from 15–20 cm, tilted 20–40° from straight-on, so the groove floor and the bar are both visible.
3. Flash on. Use 1 photo per tyre. Zones are the same value (`zone_assigned_by: single_image`).

This takes under 20 s and needs no object. Its accuracy is unproven (§7).

## 3. Algorithm

### Router: `worker/rodi_worker/tread_router.py`

The router runs once per image (downscaled to ≤ 1280 px) and decides which option measures it:

| Detected | Chain |
|---|---|
| ArUco marker | A → C |
| €1 coin | B → C |
| Nothing | C |

If `meta.method` is set to anything other than `auto`, detection is skipped and the requested option runs first, falling back to C.

**ArUco detection**
- Dictionary `DICT_4X4_50`, the same as `L3-A l3_targets.ARUCO_DICT`. `RODI_ARUCO_DICT` overrides it.
- Corners are refined to sub-pixel.
- **False-positive guard:** every side must be ≥ max(16 px, 2 % of the short side), and the side ratio must be ≤ 2.5. Without it, one real frame (`elisenda_047`) produced a spurious 18×9 px "marker" with id 17.

**Coin candidates**
- Hough circles (`HOUGH_GRADIENT_ALT`).
- Gold-pixel blobs, circle-fitted on the hull arc so the straight occlusion chord is ignored. This catches coins half hidden in a groove.

**Bimetal test**
- The gold ring must contain ≥ 30 % gold pixels: hue 14–36, sat ≥ 55.
- The centre must contain ≥ 30 % silver pixels: sat < 60 and V ≥ 0.6 × the gold V. Brightness is judged relative to the gold, because the same light falls on both metals.
- Gold must cover ≥ 50 % of 16 angular sectors.
- ≥ 25 % of the band just outside the rim must be darker than 0.5 × gold V. This is the rubber the coin is pushed into.
- The centre and at least half a radius of the coin must be inside the frame.
- Minimum score 0.35.
- **€2 is off** (`RODI_COIN_EUR2=1` turns it on). Option B measures €1 only, and every one of the 13 real-frame false positives before this change was a "€2-like" gold blob in a grey ring.

**Running the options**
- Options A and B run **unchanged**, through the worker contract they already implement: `module.measure([(name, data)], {**meta, "zones": [zone]})`.
- A missing module, an exception or a null result moves to the next option, with a warning such as `fallback: router saw ARUCO, measured with option C`.
- Each zone entry gets `method`, `reference` and `router: {reference, option, aruco_ids | coin}`.

### Option C: `worker/rodi_worker/tread_noref.py`

1. **Relative disparity** from a `DepthProvider`.
   - Default provider: Depth Anything V2 Small through `transformers`. `RODI_DEPTH_MODEL` swaps in Base or Large.
   - It is **off unless `RODI_L3C_DEPTH=1`**.
2. **Surface removal.** First a robust quadratic fit to the rib tops: 6 iterations, keeping the residual ≤ 45th percentile, which absorbs tyre curvature and perspective. Then a grey **closing** with a kernel of 2.5 × the groove width (estimated from the distance transform), which fills the grooves while following the slow trend. The result is depth below the local rib tops.
3. **Main grooves.**
   - Take elongated components of `residual > 0.4 · p99`.
   - Group them into direction clusters (20°) and keep the cluster with the largest Σ length·width². Main grooves are the widest long features.
   - Merge collinear pieces: a flush TWI cuts a groove in two.
   - Fit a **quadratic centreline**, because grooves are curved in the image.
4. **Profile along each groove.**
   - At each step, take the 95th percentile across the groove; that point is the floor if it is visible. The rib level comes from bands just outside the groove.
   - The floor baseline is a local maximum filter over 4 groove widths, because the floor level drifts along the groove.
   - A **TWI** is a dip of ≥ 12 % of the local relief, 0.3–5 groove widths long, fully inside the frame, **with floor on both sides**.
   - `d = 1.6 · (F − rib)/(F − T)`. The per-groove σ comes from the profile MAD plus the TWI-height term.
5. **Fusion.**
   - The median over grooves gives the estimate.
   - σ combines the median per-groove σ with half the spread between grooves.
   - `confidence = 0.3 · exp(−σ)`, so **≤ 0.3** always.
   - If an optional VLM vote exists, it is combined by inverse variance. Its σ is set to 1.5 mm, an unmeasured assumption.
   - `reference` is `WEAR_BAR`, or `NONE` when only the VLM voted.
6. **Debug overlay.** Groove centrelines are drawn in cyan, the TWI segment in red with its mm value, and a banner shows either the estimate or `no TWI -> null`. Go writes it to `<out>/_debug/<element>_l3_<i>.png` when run with `--debug`.

### Go: `internal/tread/measure.go` and `calib.go`

`WorkerMeasurer` implements `tread.Measurer`. Calibration comes from `calib/l3.json`, or the path in `RODI_L3_CALIB`.

**Zone assignment**
- Filename hint → `filename`.
- Exactly 3 photos with no hints → inner/centre/outer (`order`).
- A zone the worker reports → `geometry`.
- Otherwise the readings are pooled into every empty zone (`single_image`).

**Per reading**
- Per-method `Calibration.Apply`, clamped at ≥ 0.
- **Confidence capped at 0.3** for `noref*`, `WEAR_BAR` and `NONE` readings.
- The median per zone, with `n_readings`.

**Top-level fields**
- `method` is the sorted `+`-join of the methods actually used, for example `noref_twi_depth`, `profile_card`, or `eur1_coin+noref_twi_depth`.
- `reference` is the majority reference. On a tie the **weaker** one is reported.
- `confidence` is the minimum over zones.

**Outcomes**
- Nothing measured → every numeric key is `null`, with `ok:false` and the error "no zone measured … enter by hand".
- `PriorMM` is an **opt-in** population prior: confidence 0.05, `method:"prior"`. It is off by default. Its expected error is the spread of the test set (§7), and the brief says no numbers from nothing.
- `AllowCloud` is never set by `rodi-grade`; only the API may set it (§5).

## 4. Files changed

**New**
- `internal/tread/measure.go`: the router-backed `WorkerMeasurer`, which replaces the stub.
- `internal/tread/calib.go`: `LoadCalibration` and `DefaultCalibPath`.
- `internal/tread/measure_test.go`: 6 tests with a fake worker.
- `worker/rodi_worker/tread_router.py`
- `worker/rodi_worker/tread_noref.py`
- `worker/rodi_worker/synth_tread.py`: renderer, dev/test only.
- `worker/tests/test_tread_c.py`
- `worker/tools/eval_l3c.py`
- `worker/tools/eval_l3c_dav2.py`
- `worker/tools/eval_router.py`

**Modified (owned)**
- `internal/tread/tread.go`: stub removed.
- `worker/rodi_worker/tread.py`: the dispatcher.

**Shared-file changes** (all minimal)
- `internal/infer/client.go`:
  - `TreadMeta.AllowCloud` (`allow_cloud,omitempty`);
  - `TreadZone.Method`, `TreadZone.SigmaMM`, `TreadZone.Router` (all `omitempty`).
- `cmd/rodi-grade/main.go`:
  - loads `calib/l3.json` (or `RODI_L3_CALIB`), and a missing file means identity;
  - `--debug` writes overlays to `<out>/_debug/`;
  - adds the `path/filepath` import.
- `worker/pyproject.toml`: `transformers>=4.45` added to the `gpu` extra.
- `worker/uv.lock`: re-locked; adds transformers 5.24.1 and tokenizers.
- `worker/tests/test_health.py`: `/tread/measure` with garbage bytes now returns 200 with `mm:null` and "cannot decode image" (it was 501).

**Merge note for the reviewer**
- L3-A also writes `internal/tread/measure.go` (lateral-order clustering, max-of-repeats).
- Keep **A's Go aggregation** and port these rules from mine:
  - the `noref` confidence cap;
  - `single_image` pooling;
  - `method` join and weaker-reference tie;
  - `ok:false` with all keys null;
  - opt-in `PriorMM`;
  - `AllowCloud=false` on the grading path.
- Worker integration needs no code changes:
  - copy L3-A `rodi_worker/tread.py` → `rodi_worker/tread_aruco.py`, plus `aruco.py` and `l3_targets.py`;
  - copy L3-B `rodi_worker/tread.py` → `rodi_worker/tread_coin.py`, plus `coin.py`.
- **I did this in a scratch copy, and it works:**
  - A's own synthetic profile-card image went router → A and gave 3.00 / 6.50 / 1.88 mm (truth 3.0 / 6.5 / 1.8).
  - B's own synthetic coin render went router → B and gave 2.35 mm (truth 2.0; that error is B's, with focal length unknown).

## 5. Conflict noted: VLM voter vs ARCHITECTURE ruling #16

LEVEL-BRIEFS option C says "plus a VLM estimate as a voter". ARCHITECTURE #16 says a hosted VLM is **never on the L1/L3 graded path**. I followed #16:
- `vlm_estimate()` runs only if all three hold: `RODI_USE_CLOUD=1`, `meta.allow_cloud=true`, and `RODI_VLM_MODEL` is set.
- `rodi-grade` never sets `allow_cloud`, and a Go test asserts it.
- The VLM voter is **untested**: there is no API key here.

## 6. Measured results (all on this box; read the labels)

### Router (`tools/eval_router.py`)

| Set | n | Expected | Correct | Notes |
|---|---|---|---|---|
| ArUco card on rendered tread (synthetic) | 60 | ARUCO | **60/60** | Random homography, blur, noise, JPEG 60–95 |
| €1 coin half-pushed into the groove (synthetic) | 60 | COIN | **60/60** | Coin type correct 60/60 |
| €2 coin (synthetic) | 60 | NONE (by design) | 60/60 | With `RODI_COIN_EUR2=1`: 60/60 COIN, but 6/226 real-frame false positives |
| Plain rendered tread | 60 | NONE | **60/60** | |
| **Real RODI walk-around frames** (1 fps, 5 videos: wheels, rims, badges) | 226 | NONE | **226/226** | Before the guards: 1 ArUco FP, then 13 coin FPs. Each was fixed by a guard described in §3. |
| **L3-B's own coin renderer** (more realistic metal, glare, wet, 30 random scenes) | 30 | COIN | **23/30** | Misses fall to C and become null, never a wrong B number |
| L3-B's detector alone on real no-coin frames (every 3rd frame) | 76 | no number | **29/76 gave a number**, 2 raised | This is why B must sit behind the router |

The router takes 20–75 ms per image on this 2-CPU box.

### Option C geometry on a depth-network proxy (`tools/eval_l3c.py`, 60 renders)

**Setup**
- Depths are uniform in 1.0–8.5 mm.
- The camera is 110–150 mm away, tilted 10–45°, with random azimuth and roll. 3–4 main grooves with drafted walls, a TWI of 1.55–1.65 mm, shoulder grooves, sipes, ±0.12 mm wear and R = 310 mm curvature.
- **The TWI is always in frame**, so these numbers are *conditional on a TWI being visible* (see §1 for how often that happens).
- The proxy is true disparity with an unknown affine transform, resampled to 518 px, then blurred and given low-frequency warp and white noise. Noise is a percentage of the in-image disparity range. **1 % ≈ 0.95 mm** of per-pixel depth noise at the median scene depth range of 95 mm (p10 45, p90 134).
- **It is a proxy, not a network.**

| Condition | Coverage | MAE mm | Median AE | ≤ 0.5 | ≤ 1.0 | Bias | MAE d<3 | MAE d≥3 | Traffic-light accuracy | Constant-prior MAE |
|---|---|---|---|---|---|---|---|---|---|---|
| Ideal (exact relative depth) | 58/60 | **0.49** | 0.32 | 66 % | 97 % | +0.42 | 0.93 | 0.35 | 86 % | 1.82 |
| Blur 1 px | 59/60 | **0.43** | 0.30 | 64 % | 95 % | +0.33 | 0.68 | 0.35 | 83 % | 1.82 |
| Blur 2 + 1 % noise | 60/60 | 0.92 | 0.45 | 57 % | 75 % | +0.82 | 2.02 | 0.52 | 80 % | 1.82 |
| Blur 2 + 3 % LF + 2 % noise | 57/60 | 1.66 | 1.21 | 23 % | 46 % | +1.33 | 2.88 | 1.22 | 61 % | 1.82 |
| Blur 3 + 5 % LF + 3 % noise | 48/60 | 1.46 | 1.22 | 27 % | 46 % | +0.05 | 1.93 | 1.35 | 58 % | 1.82 |
| Blur 4 + 10 % LF + 5 % noise | 39/60 | 1.93 | 1.75 | 13 % | 23 % | −0.51 | 2.35 | 1.84 | 59 % | 1.82 |

- The positive bias at low noise is partly the 1/Z non-linearity of disparity: relief/Z ≈ 5 %, which shows up as a gain that the bench calibration would absorb.
- The rest of the bias comes from partly hidden floors in oblique views. A hidden floor makes F too shallow, and the ratio rises.
- Gross failures: a lateral groove taken as the main groove, or a flush TWI that was missed. Two to four cases per 60.

### Option C end to end with the real Depth Anything V2 Small (`tools/eval_l3c_dav2.py`)

The network ran on CPU here (`torch 2.15 cpu`, weights from HF), on the same 60 renders.

| Model | Coverage | MAE | Median AE | ≤ 0.5 | ≤ 1.0 | Bias | Relief correlation (median, IQR) | Time |
|---|---|---|---|---|---|---|---|---|
| DA-V2 Small, 518 px | 44/60 | **2.41** | 1.52 | 18 % | 39 % | +1.80 | **0.43** (−0.02…0.64) | 12.9 s/img CPU |

- On 12 cases, running at 1036 px instead of 518 px did not help: relief correlation 0.39, MAE 4.25 on 8 estimates. That test is inconclusive because the renders are only 640 px wide.
- **Interpretation.** The network recovers less than half of the mm-scale relief; the true relief correlates at only 0.43 with its output. The resulting depths are worse than a constant guess. Rendered Lambertian rubber is not real rubber, so the real-photo result could be better or worse. **It is unmeasured.** This is the number that decided *default OFF*.

### Production path smoke test

```
rodi-grade l3 --in /tmp/l3-e2e --out /tmp/l3-out --worker … --debug
```

- Input: 4 tyres, 6 JPEGs (renders, one with a coin, one with a card). The worker ran with `RODI_L3C_DEPTH=1`.
- Routing worked: coin → B missing → C, and card → A missing → C, each with explicit warnings.
- **0 of 6 images got a C estimate.** In production there is no tyre mask; the evaluation used the renderer's valid mask. The background regions then break the surface fit.
- All outputs were `ok:false` with every key null, and the overlays were written.

### Could not be measured here

- Real tyre photos with gauge readings: none exist on this box.
- Depth Anything V2 Base/Large on GPU.
- Real €1 coins and real printed cards.
- The VLM voter: no API key.
- Wet or dirty rubber, stones in the groove.
- The real TWI height tolerance.
- How often RODI's photos contain a TWI.

## 7. Expected error, honestly

| Scenario | Expected MAE | Basis |
|---|---|---|
| RODI photo, no object, no TWI in frame (most photos) | **No number** (null), so 0 points either way | §1 coverage (analytic) |
| …same, with the opt-in constant prior | ≈ the test-set spread: 1.8 mm for uniform 1–8.5 mm, about 1.25 mm for uniform 2–7 mm | Measured / analytic |
| TWI in frame, DA-V2 Small as the depth source | ≈ 2–2.5 mm (synthetic) | Measured, synthetic |
| TWI in frame, with a depth source as good as the 1 % proxy | ≈ 0.9 mm | Measured, proxy |
| TWI in frame, near-perfect relative depth (e.g. phone LiDAR/ToF, not reachable from a browser) | ≈ 0.45 mm before calibration | Measured, proxy |

None of the realistic rows reaches ≤ 0.5 mm. **The illegal/OK flag is no better**: traffic-light accuracy is 58–61 % at realistic proxy noise.

## 8. Failure modes

- **No TWI in frame.** This is the dominant case: the result is null.
- **Background in frame.** There is no tyre segmentation yet, so the surface fit fails. TODO, about 2–3 h.
- **The depth net smooths away the 1.6 mm step**, which gives a large error or no plateau.
- **Lateral or shoulder grooves chosen** instead of main grooves, which gives a gross error. The rule that main grooves are the widest is mitigated but not eliminated.
- **Floor hidden at steep view angles**, which biases the estimate high.
- **Stone or debris in the groove** reads as a TWI. Untested.
- **Worn TWI, or a TWI height that is not 1.6 mm**, gives a proportional error (6 % per 0.1 mm).
- **Router misses** a glare-heavy or very tilted €1 coin (23/30 on B's renders). That photo falls to C, so it gets null rather than a wrong number.
- **€2 coins are ignored by design.**

## 9. Effort remaining and what the owner must do on the laptop

**Saturday (about 1 h, the decision gate)**
1. Run the bench set (shared calibration protocol) through C with `RODI_L3C_DEPTH=1` and `uv sync --extra gpu`.
2. Try `RODI_DEPTH_MODEL=depth-anything/Depth-Anything-V2-Large-hf` on the RTX 5070.
3. Compare the leave-one-tyre-out MAE against the **constant-prior MAE of the same set**.
4. Keep C on only if it beats the prior by more than 0.3 mm. Otherwise ship C as "null + manual" (the default).

**Before that, only if Q1 says RODI shoots its own photos**

| Task | Effort |
|---|---|
| Tyre/tread mask: largest dark low-saturation region, or a SAM/YOLO-seg mask | 2–3 h |
| Run DA-V2 tiled at full phone resolution: 2×2 tiles, stitched with an affine fit per tile | 2 h |
| `TreadCapture.tsx` hint "incluye el ▲ TWI" when the router finds no reference | 1 h |
| VLM voter smoke test with a key: API path only, never graded | 1 h |

Total ≈ 6–7 h. I would not spend them before the Q1 answer.

**Integration (§4 merge note):** about 1 h, including porting the Go rules into A's `measure.go`.

**Hand these to the A and B owners**
- **B:** B's detector alone gives a number on 38 % of non-coin real frames, and raises on 3 % (`cv2.fitEllipse` with fewer than 5 points in `_ransac_ellipse`). Keep B behind the router, and fix the crash.
- **Router misses on B's renders:** 7/30, mostly heavy glare and steep tilt. If the bench shows real misses, lower the gold saturation threshold, or let the router call B's `find_coin_rough` as a second opinion.

## 10. How to run

```bash
cd /home/claude/rodi/work/L3-C
go test ./internal/tread/                         # Go: zones, calibration, cap, nulls, prior
cd worker && uv sync --extra dev && uv run pytest -q
# synthetic evaluations (renders are cached in --out; first run ~13 min on 2 CPUs)
uv run python tools/eval_l3c.py --n 60 --out /tmp/l3c-eval
uv run python tools/eval_router.py --tread-cache /tmp/l3c-eval --frames /tmp/frames   # frames: ffmpeg -vf fps=1 from _input/videos-360
uv pip install torch --index-url https://download.pytorch.org/whl/cpu && uv pip install transformers   # or: uv sync --extra gpu
uv run python tools/eval_l3c_dav2.py --cache /tmp/l3c-eval
# production path
RODI_L3C_DEPTH=1 uv run uvicorn rodi_worker.main:app --port 8090 &
cd .. && go run ./cmd/rodi-grade l3 --in <dir> --out out/l3 --debug
```

Environment variables:

| Variable | Effect |
|---|---|
| `RODI_L3C_DEPTH=1` | Turns on the depth voter |
| `RODI_DEPTH_MODEL` | HF model id for the depth provider |
| `RODI_ARUCO_DICT` | ArUco dictionary (default `DICT_4X4_50`) |
| `RODI_COIN_EUR2=1` | Lets the router accept €2 coins |
| `RODI_USE_CLOUD=1` + `RODI_VLM_MODEL` | VLM voter (API path only) |
| `RODI_L3_CALIB` | Path to the calibration file |
