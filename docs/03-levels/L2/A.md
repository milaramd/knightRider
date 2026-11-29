# L2 — Option A: classical preprocessing ensemble + RapidOCR (CPU) + Go grammar vote

Code: `/home/claude/rodi/work/L2-A/` (a copy of `repo/`; `repo/` was not touched).

> **Every number in this document comes from SYNTHETIC images.** There are no real sidewall photos on this build box. The images are rendered text, embossed, shaded, noised and bent. They prove the pipeline runs end to end and show which parts help on *that* data. They do **not** predict accuracy on real rubber. The venue bench (`rodi-l2bench`, §7) produces the numbers that count.

## 1. Approach

1. The **worker** (Python, stateless) turns each photo into an ensemble of cheap classical variants:
   - preprocessing steps: illumination flattening, CLAHE, Sobel emboss map, inversion, top-hat;
   - small rotations;
   - overlapping tiles for curved lines.

   It runs **RapidOCR** (PP-OCR det+cls+rec on ONNX Runtime, CPU) on every variant and returns **all raw lines** with score, variant name and box (mapped back to original pixels). It makes no decisions.
2. **Go** (`tyrecode.VoteSidewall`) parses every line with the L1 grammar (`Scorer`) and votes **three field groups independently**: size, load/speed and DOT date. Our protocol puts the size and the DOT on different photos, and a line that is half-read still contributes the half it got right. The voted string is then decoded once by the L1 decoder, which fills kg, km/h, ISO-week Monday and age.
3. The grammar is the only gate. A value the grammar rejects gets no votes, so it can only end up `null`. It is never guessed (examples: width not a multiple of 5, LI outside the table, speed `X`, a DOT in the future).
4. Per-field confidence goes into `fields_confidence{size, load_speed, dot}`. A field below 0.5 is still returned but gets `LOW_CONFIDENCE_<FIELD>`, and the UI paints it amber.

## 2. Capture protocol (receptionist, about 20 s per wheel)

The screen is `web/src/screens/SidewallCapture.tsx`.
1. The screen opens the camera and turns the **torch on** automatically.
2. **Shot 1, "MEDIDA"**: put the size string (`205/55 R16 91V`) inside the dashed box, 20–30 cm away. **Tilt the phone 30–45°** so the torch rakes across the letters. Tap.
3. **Shot 2, "DOT"**: frame the DOT line. If the line is long, the **date oval alone** is enough (4 digits). Tap.
4. Blur gate (Laplacian variance): a blurred photo prompts a retake, or "Usar igualmente" (`quality.forced`).
5. The decoded preview shows Medida / Carga-velocidad / DOT. Amber fields get a 5 s check. The receptionist taps ✓, or types into the masked field and taps "Editar" (decoded live by `POST /decode/tyre`).

## 3. Algorithm

**Worker** (`worker/rodi_worker/preprocess.py`, `ocr.py`):
1. Convert to grayscale. Scale the long side down to at most 1600 px (`RODI_OCR_MAX_SIDE`).
2. **flatten**: divide by a Gaussian blur (σ = 25 px per 1000 px of long side), stretch percentiles 0.5–99.5, then CLAHE (clip 3, about 200 px tiles).
3. Variant kinds (`RODI_OCR_VARIANTS`, default all five):

   | Kind | What it is |
   |---|---|
   | `gray` | raw grayscale |
   | `flat` | output of step 2 |
   | `inv` | 255 − flat |
   | `emboss` | inverted Sobel magnitude of flat |
   | `tophat` | white top-hat minus black-hat of flat, inverted |

4. Each kind is read at 0° only by default (since 2026-11-29: the ±4° passes doubled the time for no measured gain). `RODI_OCR_ROTATIONS=-4,0,4` restores the rotated copies, with an expanded canvas and the affine kept.
5. **Tiles** (`RODI_OCR_TILES=1`, default on): the 0° `flat` and `inv` variants of wide images (w > 2h) are cut into 3 overlapping half-width tiles. This fixes curved long lines (§5).
6. Run RapidOCR on each variant (rec score floor 0.3).
   - Each detected box is emitted as one line.
   - A `+row` line also joins the boxes on the same text row left to right, because PP-OCR det splits `205/55 R16 91V` into three boxes.
7. In total there are 5 + 6 = **11 OCR passes per image** (5×3 + 6 = 21 with the ±4° passes).

The response follows the existing contract: `{lines:[{text,score,variant,image,box}], timings_ms:{load,preprocess,ocr,total}, warnings:[UNDECODABLE_IMAGE:…, LOW_RESOLUTION:…, NO_TEXT_DETECTED]}`.

**Go** (`internal/tyrecode/sidewall.go`):
- For each line, build candidate texts:
  - the text itself;
  - a bare 4-digit line → `"DOT "+text` at ×0.5 weight (the date oval read alone);
  - a line on an image where any variant saw `DOT`, ending in 4 digits → `"DOT "+last4` at ×0.5 (a tile of a curved DOT line).
- `weight = ocr_score × (0.5 + 0.5 × grammar_plausibility) × factor`.
- For each group, tally weight and *support*. Support is the number of distinct image+variant pairs (rows belong to their parent; tiles count separately; all unwrap variants of a photo are one view).
- `confidence = winner_weight / group_weight × min(1, support/3)`. A winner below 0.15 is dropped.
- **Rotation weight** (since 2026-11-29, when the worker default went to 0° only): if the response holds no rotated line, each full-frame 0° variant (`flat@0`, with its `+row`) counts as 3 variants (`legacyRotations`, the old −4/0/+4 default) in the weight sums, the support and the flag rule. The vote is then exactly the old vote on 3-angle output with the same read at each angle (`TestVoteEquivGolden`, golden outputs from the pre-change code). Tiles, unwrap strips and every variant of an opt-in `RODI_OCR_ROTATIONS=-4,0,4` response count 1, as before.
- Overall `confidence = 0.6·size + 0.2·load_speed + 0.2·dot`. `ok = size voted`.
- A flag (XL, M+S) needs at least 2 supporting variants (rotation-weighted).
- `raw_text` = the verbatim OCR lines that won each group, joined with ` | `.
- `candidates[]` = the top 10 texts by weight.

**Grammar**: if the Decoder passed to `NewSidewallReader` implements `Scorer` (the merged L1), it is used. Otherwise the **interim** scorer in `sidewall_grammar.go` is used. It is about 200 lines and does:
- size/LS/DOT regexes;
- digit-slot repair `O,Q,D→0 I,L,|→1 S→5 B→8 Z→2 G→6 T→7 A→4`;
- slash repair `215170R16→215/70R16`;
- range and table checks;
- score 0.5/0.25/0.25 per group, ×0.9 if a repair fired, −0.15 per rejected group.

**Delete it when L1 merges.** `VoteSidewall` only needs the `Scorer` interface.

## 4. Files changed (in `work/L2-A`)

| File | Status |
|---|---|
| `internal/tyrecode/sidewall.go` | new: reader + `VoteSidewall` + `ScorerFor` |
| `internal/tyrecode/sidewall_grammar.go` | new, **interim** L1 scorer (remove after L1 merge) |
| `internal/tyrecode/sidewall_test.go` | new: grammar table, vote, tile-DOT, empty and weak cases |
| `internal/tyrecode/tyrecode.go` | removed `stubSidewall`/`NewSidewallReader` stub (now in sidewall.go); signature unchanged |
| `cmd/rodi-l2bench/main.go` | new: venue bench + ablations |
| `worker/rodi_worker/preprocess.py` | new |
| `worker/rodi_worker/ocr.py` | implemented (was `NotImplementedError`) |
| `worker/tools/synth_sidewall.py` | new: synthetic generator |
| `worker/tests/test_ocr.py` | new: variants, affine round trip, tiles, flatten, real RapidOCR read |
| `web/src/screens/SidewallCapture.tsx` | stub replaced by a 2-shot capture + amber preview + manual edit |
| `Makefile` | targets `l2-synth`, `l2-bench` |

**Shared-file changes:**
- `Makefile` (2 targets added);
- `internal/tyrecode/tyrecode.go` (stub removed).

No schema, `types.ts`, `client.go`, `main.py` or `pyproject.toml` changes. `rapidocr>=3.0` + `onnxruntime` were already in the `ocr` extra. uv resolved rapidocr 3.10.0, which bundles its PP-OCR ONNX models in the wheel, so **no model download at runtime**.

## 5. How to run

```bash
cd worker && uv sync --extra ocr --extra dev && uv run uvicorn rodi_worker.main:app --port 8090   # or: make worker EXTRAS="--extra ocr"
go run ./cmd/rodi-grade l2 --in photos/ --out out/l2 --ref-date 2026-11-28                       # grading CLI
make l2-synth L2_SYNTH=/tmp/l2-synth                                                            # synthetic set (30 tyres)
make l2-bench IN=/tmp/l2-synth                                                                  # accuracy + ablations
cd worker && uv run pytest -q
```

## 6. Measured results (SYNTHETIC; 12 tyres = 24 images; seed 7; `L2-A-data/synth`)

The generator is `worker/tools/synth_sidewall.py`:
- DejaVu Sans Condensed Bold, letter-spaced;
- height map from a blurred mask (emboss), plus rubber micro-texture and radial ribs;
- Lambert + specular shading under a raking light, black albedo (mean grey 40–100);
- flash falloff, noise, blur, rotation, perspective, arc curvature, JPEG 60–90;
- distractor lines (TUBELESS, M+S…) and a DOT oval.

Difficulty presets, each with 4 tyres:

| Preset | Emboss | Light elevation | Noise σ | Rotation | Curvature radius |
|---|---|---|---|---|---|
| easy | strong | 15–25° | 2–4 | ±3° | straight |
| medium | — | 20–40° | 4–7 | ±7° | 1800–4000 px |
| hard | weak | 35–65° (nearly frontal) | 6–11 | ±12° | 900–2000 px |

Output is in `/home/claude/rodi/work/L2-A-data/` (`run1-notiles/`, `run2-tiles/` with `bench.json` and cached raw worker responses).

**Shipped ensemble (run 2: 5 kinds × 3 rotations + tiles):**

| | Size | Load/speed | DOT date | All 3 |
|---|---|---|---|---|
| **all 12** | **75 % (9/12)** | **92 % (11/12)** | **100 % (12/12)** | **75 % (9/12)** |
| easy | 4/4 | 4/4 | 4/4 | 4/4 |
| medium | 4/4 | 4/4 | 4/4 | 4/4 |
| hard | 1/4 | 3/4 | 4/4 | 1/4 |

**Ablations** come from the same raw OCR responses, re-voted on subsets of lines:

| Variant set | Size | LS | DOT | All 3 |
|---|---|---|---|---|
| ALL | 75 % | 92 % | 100 % | 75 % |
| no tiles (= run 1 design) | 75 % | 75 % | **50 %** | 50 % |
| 0° only (no ±4°) | 75 % | 92 % | 100 % | 75 % |
| no `+row` joins | 75 % | 92 % | 100 % | 75 % |
| all but gray | 67 % | 92 % | 100 % | 67 % |
| only gray (raw) | 75 % | 75 % | 25 % | 25 % |
| only flat | 67 % | 83 % | 92 % | 58 % |
| only inv | 58 % | 83 % | 83 % | 42 % |
| only tophat | 67 % | 75 % | 42 % | 42 % |
| only emboss | 42 % | 33 % | 25 % | 17 % |

**Calibration of the amber flag.**
- Size with conf ≥ 0.5 was right 9/9 times.
- The one wrong size (hard tyre, `275/50 R20` vs `175/40 R20`) had conf < 0.5, so it would be shown amber.
- 2 hard tyres returned size `null` (`ok:false`, "enter it manually").
- **No confident wrong answers on this set.**

**Takeaways (synthetic, n=12, so ±1 tyre = ±8 pp):**
1. **Tiling is the one change that clearly mattered.** Curved long DOT lines are missed by PP-OCR det when read whole, and tiles took DOT accuracy from 50 % to 100 %. It also helped load/speed on hard tyres.
2. Raw `gray` is as good as any single preprocessed variant for the size string on these renders. That is why it is in the default set. Preprocessing helps most on the DOT line.
3. `emboss` is the weakest variant here, and the ±4° rotations and `+row` joins changed nothing. Remove these only if the venue bench agrees: real photos have the specular highlights and dirt that emboss/rotation are meant for.
4. Hard tyres (nearly frontal light, weak relief) fail on size. This is the physics argument for the **raking-torch** protocol step, which a classical pipeline cannot replace.

**Grading CLI:** `rodi-grade l2` on 2 synthetic tyres wrote valid `rodi.tyre.v1` files, plus `_summary.json` with 1 ok and 1 `ok:false` (hard tyre: size unread, DOT 2022 still returned with confidence 0.667).

**Speed (measured here, CONTENDED).** The 2-CPU box was shared with other agents, with load average 2–21 during the runs.
- One RapidOCR pass on an 1178×450 variant: **≈1.45 s** at load ~2.3, and ≈10 s at load ~20.
- Bench wall time: 24.6 s per image in run 2 and 56 s per image in run 1.
- *Estimate* for the owner's laptop (8+ cores, idle): 0.2–0.4 s per pass, so about 5–10 s per photo and about 10–20 s per tyre. The FAQ says processing time isn't scored. To cut it, drop `emboss` and the ±4° rotations, which saves 9 of the 21 passes. `RODI_OCR_CUDA=1` with `onnxruntime-gpu` is untested.

**Not measured here, and why:**
- No real sidewall photos exist on this box, so there is no real accuracy and no flash vs no-flash comparison.
- No phone, so capture-screen timing is not measured.
- No GPU, so the CUDA EP is not measured.
- Not compared against a merged L1 Scorer, because L1 was not merged.
- `SidewallCapture.tsx` typechecks but was not run in a browser or on a phone.
- The API job runner `l2.sidewall` → `tyre.decoded` is not wired in this package (owned by the platform/jobs code; see §9).

## 7. Venue bench (the numbers that count)

Steps:
1. Photograph every tyre in the room with the protocol. Do two passes, flash and no flash, as separate sub-directories or groups.
2. Lay out the files like this:

```
photos/t01/size.jpg  photos/t01/dot.jpg   ...
photos/labels.csv:
element,size,load_speed,dot_date,difficulty
t01,205/55R16,91V,3423,flash
t02,195/65R15,91H,,noflash        <- empty cell = field not scored (DOT on the other side)
```

3. Run:

```
make l2-bench IN=photos REF_DATE=2026-11-28
```

The bench prints the size / LS / DOT / all-3 accuracy, the amber-flag calibration, the per-group table (use `difficulty` for flash/noflash), the ablation table and the seconds per image. Raw responses are cached in `out/l2bench/raw/`, so voting changes are re-scored instantly. **Delete `raw/` after changing worker variants.** Target from ARCHITECTURE §5: size-code accuracy ≥ 75 %.

## 8. Failure modes

| Failure | Symptom | Mitigation in this option |
|---|---|---|
| Frontal / no raking light | relief invisible, nothing detected | torch + tilt step in the protocol; ends in `SIZE_UNREAD` → manual (never a guess) |
| Long curved line (DOT) | det misses it | tiles + "trailing 4 digits on a DOT photo" rule; protocol: frame the date oval alone |
| Whole-wheel photo (grader-supplied, not our framing) | text is small and strongly curved | **not handled by A**; needs option B's polar unwrap (ask RODI, Q5) |
| `/` read as `1`/`7` | `215170R16` | slash repair in the grammar |
| `O/0`, `B/8`, `S/5` | wrong digit | digit-slot repair + votes across 21 variants |
| Plausible but wrong size (e.g. 275/50 vs 175/40) | wrong value | low support → conf < 0.5 → amber; seen once, correctly flagged |
| Bare 4-digit text that isn't a DOT (mould numbers) | wrong DOT | half weight; future dates and invalid weeks rejected; DOT shown amber when support < 3 |
| Upside-down text (bottom of wheel) | — | RapidOCR cls (180°) is on; untested on real photos |
| Worker down | `job.failed` / `ok:false` | manual entry; L1 decode still works |

## 9. Effort remaining (estimates)

| Hours | Task |
|---|---|
| 1.5 | Venue bench on real tyres (photos + labels: ~20 tyres × 2 shots × flash/no-flash), then prune variants by ablation |
| 1 | Replace the interim scorer with the merged L1 `Scorer`, delete `sidewall_grammar.go`, re-run the bench from cache (`--reuse`) |
| 1 | Wire the `l2.sidewall` job: `SidewallReader.Read` on all SIDEWALL media of a wheel → `tyres` row → SSE `tyre.decoded` with `wheel_pos`. Also `PUT /tyres/{pos}` for the manual fix (currently a 501 stub that the screen already calls) |
| 1 | On-phone test of `SidewallCapture.tsx`: torch support, blur threshold `BLUR_MIN=60` calibration, box placement |
| 0.5 | Optional: a crop-to-guide-box step before upload (smaller images, faster OCR) |
| 1 | Optional: the `RODI_USE_CLOUD=1` VLM fallback when size conf < 0.5 (ARCHITECTURE §4), re-validated by the grammar |

Core total ≈ 4.5 h; with the optional items ≈ 6 h.

## 10. What the owner must do on the laptop

1. `cd worker && uv sync --extra ocr --extra dev && uv run pytest -q`. It must show 5 passed. The models ship inside the rapidocr wheel, so nothing is downloaded.
2. Time one tyre: `make l2-synth && make l2-bench IN=/tmp/l2-synth`. Record seconds per image on the idle laptop.
3. Saturday: ask RODI Q5 (close-ups or whole wheels? which fields are scored?). If they send whole-wheel shots, merge option B's polar unwrap as an extra variant in the same ensemble. The Go voter needs no change.
4. Shoot and label the room's tyres, run `make l2-bench IN=photos`, and set `RODI_OCR_VARIANTS`/`RODI_OCR_ROTATIONS` from the ablation table.
5. After L1 merges, make sure its decoder implements `Scorer`, then delete `internal/tyrecode/sidewall_grammar.go` and the fallback in `ScorerFor`.
