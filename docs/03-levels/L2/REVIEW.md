# L2 review: read the tyre sidewall from a photo

**Decision: hybrid, as the brief expected.**
- **Primary path: option A.** A's close-up ensemble on RapidOCR CPU, with A's field-wise vote. It was reviewed and measured with 21 views (5 contrast kinds × 3 rotations, plus 6 half-width tiles); since 2026-11-29 the default is 11 views (the kinds at 0° only, plus the tiles), and the vote weights each 0° kind ×3 so that it reproduces the 21-view vote (see A.md, Go).
- **Auto-triggered path: option B.** When the worker finds a wheel/rim ellipse, it also runs B's polar unwrap of the sidewall. Lines from both paths go into the same vote.
- **Gated fallback: option C.** The VLM is called only when a field is missing or amber, and only if a provider is configured (`RODI_USE_CLOUD=1` + key, a local Qwen-VL, or replay). C contributes its legibility gate, grammar re-check and OCR cross-check, its `internal/vlm` package (byte-identical to the copy L5 already merged), and its evaluator (`internal/l2eval`).
- **One grammar.** All three stand-in grammars are deleted. Every OCR line and every VLM answer is judged by L1's `Parser.Score`, and the voted keys are decoded once by L1's `Decoder`.
- **`Candidates` is wired but off by default.** L1's repair search is available behind `RODI_L2_REPAIR=1`. On real OCR output it measured worse (§2.3).

**Where it is:**
- Merged code: `work/L2-REVIEW/`. It was **rebased onto the current `repo/` HEAD** (`f37d18b`, which already has L1, L3, L4 and L5).
- Patch: `docs/03-levels/L2/merged.patch`. I checked that it applies with `patch -p0` to a copy of `repo/` and builds.
- The patch excludes your uncommitted `README.md`, `.gitignore` and `docs/` edits in `repo/`.

**Green in `work/L2-REVIEW`:**
- `go build/vet/test ./...` and gofmt clean;
- `tsc --noEmit` and `vite build`;
- worker `pytest`: 39 passed (10 are L2);
- 198 `rodi-grade l2` outputs valid against `schemas/tyre.v1.json` (python `jsonschema`): 0 invalid.

## 1. How the options were compared

**All numbers are on SYNTHETIC renders.** There are no real sidewall photos with labels on this box. The numbers show the pipelines work and how they compare on the same inputs. They do **not** predict accuracy on real rubber.

**Data: the union of the three options' sets**, 66 tyres / 78 images, built by `worker/tools/synth_l2.py`. It reproduces the set byte for byte.
- **A** (12 tyres): flat close-ups, `size.jpg` + `dot.jpg` per tyre, easy/medium/hard (seed 7).
- **B** (18 tyres): curved whole wheels, 3 tilts × 2 emboss levels × 3 scales (seed 7, n=18). Glyphs are 26, 15 or 9 px.
- **C** (36 tyres): embossed close-ups, in full, size-only and DOT-only layouts. `-` labels mean "not in the photo, null is the right answer", so these photos measure invention.

**Method: identical OCR in, identical scorer out.**
1. Each option's own worker ran once over the union on port 8495, and every raw `/ocr/sidewall` response was cached (`work/L2-REVIEW-data/cache/{A,B,C,M}`, M = merged).
2. Each option's own `rodi-grade l2` binary, built from its own `work/L2-x` with its own stand-in grammar, then read those responses through a replay proxy.
3. Every output was scored by **one** scorer: `rodi-l2bench score`, which is C's `l2eval` extended.
   - Exact field match: size `205/55R16`, load/speed `91V`, DOT `WWYY`.
   - **Confident-wrong** = a wrong or invented value with `fields_confidence ≥ 0.5`, i.e. not shown amber. C's own UI threshold was 0.7, so that column is reported too.
4. The merged `rodi-grade` output and the `rodi-l2bench run` output are identical.

**Timing caveat.** The box has 2 shared CPUs. A's first 12 tyres ran at load average 4–7, while the other runs were near load 1. Seconds per image are measured but contended. Expect roughly 3–5× faster on the owner's idle laptop (estimate).

## 2. Results (measured here, 2026-11-28)

### 2.1 Cross-evaluation, offline OCR path (no VLM)

| run | size (54) | load/speed (42) | DOT (54) | all labelled fields exact | wrong | invented (of 48 absent) | conf-wrong ≥0.5 / ≥0.7 | s/img mean |
|---|---|---|---|---|---|---|---|---|
| A as delivered | 37 | 28 | 41 | 66.7 % | 4 | 0 | 2 / 2 | 22.2 |
| B as delivered | 47 | 33 | 39 | 69.7 % | 6 | 0 | 4 / 4 | **2.1** |
| C as delivered (offline) | 35 | 23 | 34 | 59.1 % | 2 | 0 | **0 / 0** | 4.2 |
| **merged** | **50 (93 %)** | **38 (90 %)** | **50 (93 %)** | **86.4 %** | 9 | 1 | 2 / 2 | 21.6 |

Per set, as correct counts for size / load-speed / DOT:

| run | A close-ups (12/12/12) | B whole wheels (18/18/18) | C embossed (24/12/24) |
|---|---|---|---|
| A | **9/11/12** | 4/5/8 | 24/12/21 |
| B | 7/7/2 | **16/15/14** | 24/11/23 |
| C | 9/9/4 | 3/2/7 | 23/12/**23** |
| **merged** | **10/10/12** | **16/16/16** | 24/12/22 |

Reading it:
- **Each option wins on its own set, and the hybrid takes the best of each.**
  - A's ensemble is needed for flat close-ups: B reads only 2/12 DOT there with its single direct pass.
  - B's unwrap is needed for whole wheels: A reads 4/18 sizes there.
- **All 9 merged errors except two are amber.** The two confident-wrongs are C-set hard DOTs: `2016→2015` at 0.93 and `4425→1125` at 0.78. In both, about 20 of A's 21 views misread the same way (correlated error on one image), so no vote can see it. C's 3-variant preprocessing read one of them right and left the other amber.
  - This is the **one regression versus C offline** (0 confident-wrong).
  - Mitigations: a second photo (flash plus no flash gives truly independent views), or `RODI_L2_VLM_MODE=always` as a cross-check. See risk R2.
- **The 1 merged invention** is `112S` on a DOT-only photo. It has confidence 0.33, so it shows amber.
- **Speed.** As measured, the merged path cost A's 21 passes per photo, plus B's geometry (≈0.1 s) and the unwrap OCR on wheels.
  - 0° only (11 passes) halves the time, and on this set it cost nothing (§2.3). It is the default since 2026-11-29; `RODI_OCR_ROTATIONS=-4,0,4` restores the 21 passes.
  - Processing time is not scored (FAQ).

### 2.2 VLM fallback (gate and guards), with a simulated VLM

No API key is available here. `work/L2-REVIEW-data/tools/vlmsim` serves the Messages API as an **"oracle inventor"**:
- it returns the TRUTH for every field that is in the photo;
- it **invents** `91V` whenever load/speed is absent.

So the accuracy in these runs is meaningless. What they measure is call volume, invention leakage and confidence handling.

| run | VLM calls / 66 tyres | invented in final | of which not amber (≥0.5) | load/speed readable kept |
|---|---|---|---|---|
| C as delivered (VLM always) | 66 | 12 | **12** at the merged 0.5 threshold (VLM_ONLY = 0.6); 0 at C's own 0.7 | 42/42 |
| merged, `fallback` (default) | **45** | 13 | **0** (VLM_ONLY = 0.45) | 42/42 |
| merged, `fallback` + `RODI_L2_REQUIRE_SUPPORT=load_speed` | 45 | **1** | 0 | 39/42 |
| merged, `always` | 66 | 13 | 0 | 42/42 |

- **Why 45 calls and not fewer.** Whole-wheel photos are **always** amber by design, because one strip is one view (§3), so all 18 call the VLM. Size-only and DOT-only photos have a missing field, so they call it too.
- **Strong OCR never calls the VLM.** There is a unit test for this, `TestVLMFallbackGate`. The other side of that: the two correlated-misread DOTs (conf 0.93/0.78) are not sent to the VLM either.
- **The guards behave as C designed.**
  - Legibility and grammar cannot catch a confident, well-formed invention.
  - Only the OCR-support rule can, at the cost of recall when OCR misses a real value: 3 of 42 load/speed values here.
  - The default stays as C left it (support not required). The venue probe decides (§7).

### 2.3 Ablations (same merged worker output, re-voted; `rodi-l2bench run`)

| variant | size | load/speed | DOT | all exact | conf-wrong | invented |
|---|---|---|---|---|---|---|
| **shipped** | 50 | 38 | 50 | 86 % | 2 | 1 |
| + L1 `Candidates` repairs (`RODI_L2_REPAIR=1`) | 49 | 24 | 42 | 53 % | 1 | 8 |
| no unwrap lines (A alone) | 38 | 25 | 40 | 65 % | 2 | 1 |
| unwrap + `flat@0` only (B alone) | 46 | 35 | 41 | 74 % | 0 | 0 |
| no tiles | 50 | 37 | 45 | 83 % | 3 | 0 |
| 0° only (drops 10 of 21 passes) | 50 | 37 | 50 | 85 % | 2 | 1 |
| no emboss | 50 | 37 | 49 | 85 % | 2 | 1 |
| only `gray` (+unwrap) | 41 | 33 | 35 | 62 % | 0 | 0 |

These rows were measured before the trailing-service rule was added, which gives +1 load/speed; the shipped row includes it.

- **Tiling** (A's finding) is confirmed: −5 DOT without it.
- **L1 `Candidates` repairs** were measured on four different workers' outputs. On every one they turned nulls into wrong values and never fixed a value: 5–14 new errors, 0 gains.
  - Reason: the ensemble already supplies the "alternative readings" that the search would invent. The search's repairs are plausible-but-wrong service descriptions (`63S`, `62V`).
  - So it is off by default, and the bench shows the row so it can be re-checked on real photos.
- **Wheel geometry, re-run with the merged code** (B's `eval_l2b.py geom`):
  - synthetic: 18/18 with IoU ≥ 0.8, median 0.98;
  - real RODI video frames (B's 5 hand-labelled): median IoU 0.71 (0.68 / 0.71 / 0.76 / 0.76 / 0.00 on jordi_20).
  - This reproduces B's doc exactly. The tread-shoulder lock on elisenda is still there.
- **False wheel triggers.** 3 of 12 A DOT close-ups contain a DOT oval that scored 0.65–0.70 as a "wheel". With B's "only one direct pass on wheel photos" rule, one DOT was lost.
  - Fix: on a detected wheel the worker now still runs the **full** direct ensemble (`RODI_L2_WHEEL_DIRECT=all`). A false trigger now only adds a few garbage strip lines.
  - Re-measured: A-set DOT went from 11/12 back to 12/12.

### 2.4 Scoring per merge criterion

| criterion | A | B | C | merged |
|---|---|---|---|---|
| Size exact, union | 69 % | 87 % | 65 % | **93 %** |
| All labelled fields, union | 67 % | 70 % | 59 % | **86 %** |
| Confident-wrong (≥0.5) | 2 | 4 | **0** | 2 |
| Inventions on absent fields, offline | 0 | 0 | 0 | 1 (amber) |
| Handles uncontrolled whole-wheel photos | no (4/18) | **yes** | no offline (3/18) | **yes** (16/18) |
| VLM fallback, invention measurement | – | – | **yes** | yes (gated, guards kept) |
| s / image (contended) | 22 | **2** | 4 | 22 |
| Capture UI | **SidewallCapture.tsx** | stub | stub | A's screen |
| Dependencies | rapidocr + onnxruntime (already in the `ocr` extra) | same | same + net/http (no SDK) | same, no new deps |

## 3. What was taken from each option, and what is new

**A:**
- `preprocess.py` ensemble: flatten/CLAHE, emboss, inv, top-hat, gray × ±4°, half-width tiles, affine box mapping;
- `ocr.py` row joins (`+row`);
- the Go vote design: field groups, the `ocr × (0.5+0.5·plausibility)` weight, `share × min(1, support/3)` confidence, bare-4 and tail-4 DOT rules, "a flag needs 2 views", the final single L1 decode;
- the bench CLI and its ablation idea;
- `SidewallCapture.tsx` (2 shots, torch, blur gate, amber < 0.5, manual edit);
- the synthetic close-up generator (`tools/synth_sidewall.py`).

**B:**
- the `find_wheel` / `unwrap_annulus` / tile-mosaic geometry, verbatim (B's `flatten` renamed `flatten_div`);
- the strip OCR path with border-drop and overlap merge;
- the optional YOLO-seg hook;
- joins of up to 3 consecutive lines;
- **one vote per (image, variant) group**;
- `OCRResponse.Geometry` in `client.go`;
- the wheel generator (`tools/synth_wheel.py`) and its geometry tests.

**C:**
- `internal/vlm`, unchanged and identical to `repo/`;
- the schema with legibility verdicts first, the prompt, `validateVLM`, zoom crops from OCR boxes, `fuse` outcomes, the `supported()` fuzzy check, the `RODI_L2_REQUIRE_SUPPORT` / `ON_DISAGREE` policies;
- stage candidates (`stage:final|vlm_raw|vlm_valid|ocr_vote`);
- `internal/l2eval` (score, Wilson CI, probes);
- the 14 mock fixtures;
- EXIF-upright decode in the worker, matching Go crops;
- the embossed generator (`tools/synth_embossed.py`).

**Deleted:** A's `sidewall_grammar.go`, B's `grammar_shim.go`, and C's field parser and validators (`sidewall_grammar.go`). Their job is done by L1 `Parser` plus `FieldKey`.

**New in the review:**

- **`FieldKey` gate.** A field votes only if L1 decodes it **without** a rejection warning:
  - size: `WIDTH|ASPECT|RIM_UNUSUAL`;
  - load/speed: `LOAD_INDEX_UNKNOWN`, `SPEED_SYMBOL_UNKNOWN|MISSING`, `LOAD_INDEX_DUAL_NOT_LOWER`;
  - DOT: `DOT_WEEK_INVALID|IN_FUTURE`, `PRE_2000_DOT`.

  These are honest warnings for typed text (L1), but on OCR they are misreads. The same gate applies to VLM answers.
- **Evidence views.** All unwrap variants of one photo count as **one** support view. Flat and inv of the same strip misread together (2 confident-wrongs before this change, 0 after on set B). The effect is that a whole-wheel photo alone is always amber, which routes it to the VLM fallback when one is configured.
- **Confidence floor.** A winner below 0.15 is not emitted; it becomes null with `L2_TOO_UNCERTAIN_DROPPED`. In the calibration buckets, values under 0.2 were 0 correct out of 2.
- **Trailing service-description rule (half weight).** When OCR glues a garbled rim to the service description (`20.98T`), the trailing group alone also votes, at half weight. Measured on four caches: +3 correct, +3 amber-wrong, 0 confident.
- **A decode-drift check.** The single L1 decode must give back exactly the voted keys; otherwise that field is nulled (`L2_<F>_DECODE_MISMATCH`).
- **Fallback amber.** Outcome confidences were re-based on a single amber threshold of 0.5:
  - AGREE 0.95, VLM_SUPPORTED 0.8;
  - VLM_ONLY / VLM_UNCHECKED 0.45 and DISAGREE 0.35, all amber.
- **One bench CLI**, `cmd/rodi-l2bench` with `run`, `score` and `probe`. It replaces C's `rodi-l2eval`. `l2eval` gained:
  - label aliases (A's `dot_date`, B's `id`/`dot_week`+`dot_year`);
  - a `set` / `difficulty` per-group table;
  - the confident-wrong count, seconds per image, and in-memory scoring for ablations.
- **`worker/tools/synth_l2.py`** builds the 66-tyre union bench set.

## 4. Files

**Owned by L2:**

| file | status |
|---|---|
| `internal/tyrecode/sidewall.go` | new: reader, config, gate, result building |
| `internal/tyrecode/sidewall_vote.go` | new: `VoteOCR`, `FieldKey`, units/joins, DOT/service tail rules |
| `internal/tyrecode/sidewall_vlm.go` | new: C's schema/prompt/validate/crops/fuse on L1 |
| `internal/tyrecode/sidewall_test.go` | new (gate table, close-up vote, unwrap joins/views, floor, repairs flag, 14 mock VLM cases, fallback gate, request shape, legibility, support) |
| `internal/l2eval/{l2eval,probe,l2eval_test}.go` | new (C + extensions) |
| `cmd/rodi-l2bench/main.go` | new: `run` / `score` / `probe` |
| `testdata/l2/vlm-mock-cases.json` | new (C's fixtures; 5 expectations re-based, noted in the file) |
| `worker/rodi_worker/ocr.py`, `preprocess.py` | implemented (A + B + C decode) |
| `worker/tests/test_ocr.py` | new, 10 tests (2 run real RapidOCR, incl. a whole-wheel unwrap read) |
| `worker/tools/synth_{sidewall,wheel,embossed,l2}.py` | new synthetic generators (not real tyres) |
| `web/src/screens/SidewallCapture.tsx` | A's screen + one "lectura asistida por IA" line |

**Shared files (integrator: small, additive):**
1. `internal/tyrecode/tyrecode.go`: L2 stub removed (`stubSidewall`, stub `NewSidewallReader`). The signature is unchanged and now lives in `sidewall.go`. Nothing else in that file changed.
2. `internal/infer/client.go`: `OCRGeometry` type + `OCRResponse.Geometry` (`omitempty`, backward compatible). 9 lines.
3. `Makefile`: `l2-synth`, `l2-bench` targets + `.PHONY`.
4. **Not changed:** `internal/vlm` (identical to HEAD), `grade.go`, `rodi-grade` main (it already calls `NewSidewallReader`), `server.go`, schemas, `types.ts`, `client.ts`, `pyproject.toml`, worker `main.py`.

**Env knobs:**
- worker:
  - `RODI_L2_MODE` (`auto|direct|unwrap`);
  - `RODI_L2_MIN_WHEEL_SCORE` (0.6);
  - `RODI_L2_UNWRAP_VARIANTS` (`flat,inv`);
  - `RODI_L2_WHEEL_DIRECT` (`all`);
  - A's `RODI_OCR_VARIANTS|ROTATIONS|TILES|MIN_SCORE|CUDA`;
  - `RODI_L2_DEBUG_DIR`;
- Go:
  - `RODI_L2_VLM_MODE` (`fallback|always|off`);
  - `RODI_L2_ON_DISAGREE`, `RODI_L2_REQUIRE_SUPPORT`, `RODI_L2_MAX_IMAGES`, `RODI_L2_SUPPORT_FULL`, `RODI_L2_REPAIR`;
  - C's `RODI_USE_CLOUD`, `RODI_VLM_*`.

## 5. Remaining work (estimates)

| item | h |
|---|---|
| Integrator: apply the patch (only Makefile/`client.go` hunks can touch other levels' lines) | 0.3 |
| Wire the `l2.sidewall` job: SIDEWALL media of a wheel → `NewSidewallReader().Read` → `tyres` row → SSE `tyre.decoded` + `wheel_pos`; `PUT /tyres/{pos}` for the manual fix (the screen already calls it) | 1.5 |
| Venue bench on real tyres (§7), then set variants/rotations and the VLM policy from the tables | 1.5 |
| On-phone test of `SidewallCapture.tsx` (torch, `BLUR_MIN`, guide box); optional whole-wheel shot button + ellipse overlay from `geometry` | 1–3 |
| Tread-shoulder vs rim disambiguation in `find_wheel` (B's TODO; real-frame IoU 0.71) | 3 (only if RODI sends whole wheels) |
| Optional: local Qwen-VL check (does ollama honour `json_schema`?) | 1 |

## 6. Owner to-do (laptop / venue)

1. Install and test the worker:
   ```
   cd worker && uv sync --extra ocr --extra dev && uv run pytest -q
   ```
   The models ship in the rapidocr wheel.
2. Time one tyre on the idle laptop:
   ```
   make l2-synth L2_SYNTH=/tmp/l2-synth && make worker EXTRAS="--extra ocr"
   make l2-bench IN=/tmp/l2-synth
   ```
   This must reproduce §2.1's merged row; time is the only number that should change.
3. Saturday 09:00, ask RODI **Q5**: close-ups or whole wheels? Which fields are scored? Is the DOT always on the photographed side?
4. Shoot every tyre in the room: size + DOT close-ups, flash and no flash, plus one whole-wheel photo each.
   - Write `labels.csv` (`element,size,load_speed,dot,difficulty`; `-` = not in the photo).
   - Run `make l2-bench IN=photos`. Keep or drop rotations/emboss from the ablation table.
5. If `ANTHROPIC_API_KEY` is allowed (Q9), measure inventions on probe images and set the policy from the result:
   ```
   go run ./cmd/rodi-l2bench probe --in photos-flat --labels … --out probes
   RODI_USE_CLOUD=1 RODI_VLM_RECORD=fx go run ./cmd/rodi-grade l2 --in probes --out out/probes
   go run ./cmd/rodi-l2bench score --out out/probes --labels probes/labels.csv
   ```
   - If the invention CI upper bound is > 10 %, set `RODI_L2_REQUIRE_SUPPORT=load_speed`.
   - Declare Claude in the README.
6. Keep `RODI_VLM_RECORD` on during grading, so `RODI_VLM_REPLAY` can reproduce any answer offline.

## 7. Open risks

| # | risk | mitigation |
|---|---|---|
| R1 | **Everything is synthetic.** Real rubber (wear, dirt, glare) is untested; the B-set wheels are cleaner than reality; the real video frames are too low-res to read (B: 0/8). | Venue bench first (§6.4). The bench and the cache make re-tuning take minutes. |
| R2 | **Correlated misreads.** One image seen 21 ways can be confidently wrong (2 cases). The VLM fallback is not consulted then. | Ask for 2 photos per field (independent views); or `RODI_L2_VLM_MODE=always` (+66 % calls); the receptionist ✓ step. |
| R3 | **VLM inventions:** a confident, well-formed `91V`. Only the OCR-support rule catches it. | Amber by default (0.45); `REQUIRE_SUPPORT` after the probe measurement. |
| R4 | **Whole-wheel geometry on real cars:** tread-shoulder lock (real IoU median 0.71); dark rims/hubcaps give no ellipse. | Direct ensemble always runs too; amber by construction; B's two-ellipse TODO. |
| R5 | **The false wheel trigger** on a DOT oval costs time (+~2 OCR passes), no longer accuracy. | Threshold `RODI_L2_MIN_WHEEL_SCORE`; real wheels on the synthetic set score ≥ 0.9, false ones 0.65–0.70. |
| R6 | **Time:** ~20 s per close-up photo on this contended box (21 passes). | Done 2026-11-29: 0° only is the default (half the time); the vote weights each 0° kind as its 3 old angles, so it gives the 21-view result on the same reads. `RODI_OCR_CUDA=1` untested. Not scored. |
| R7 | **Integrator merge:** `client.go` and the Makefile were also edited by L3/L5 (already in HEAD). The patch was rebuilt against HEAD `f37d18b` and applies cleanly; a later HEAD may need a re-diff. | `diff -ru work/L2-REVIEW repo` is L2-only. |

Review scratch (not in the patch): `work/L2-REVIEW-data/`. It holds the union set, the cached raw worker responses per option, the replay proxy (`tools/ocrcache`), the VLM simulator (`tools/vlmsim`), all scored outputs (`xv/*`) and the pre-rebase tree `work/L2-REVIEW-prebase`.
