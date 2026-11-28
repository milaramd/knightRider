# L5 option A: VLM-first walk-around analysis

Copy: `/home/claude/rodi/work/L5-A/`. `go build ./... && go vet ./... && go test ./...` is green.

## 1. Approach

The video is turned into 24–60 keyframes using pure Go and the ffmpeg/ffprobe binaries. Two kinds of question go to Claude through the Anthropic Messages API, using plain `net/http` and strict JSON via a forced `tool_use`:

1. **Viewpoint, in screen terms only.** Which end of the car is visible? Is a long side visible? Toward which image edge does the car's front point?
2. **Damage candidates per batch of 3–6 consecutive frames.** Each candidate is part, screen side, bbox, type, confidence and a Spanish description.

The VLM is **never asked for vehicle left/right**. RODI's own `.txt` sheets got that wrong (bea, sergi). Go derives it with the ARCHITECTURE §3 rule ("front toward screen-left on a flank ⇒ vehicle LEFT"). The rule also holds for corners. Go then smooths views over time (Viterbi on the 8-view ring), maps every candidate to the vehicle frame, deduplicates, crops evidence and emits `rodi.intake.v1`. Every AI item is `PENDING`.

Gating:

| Env | Behaviour |
|---|---|
| none | Keyframes and batches are produced, and `damages` is empty with a note. This is the manual flow. The output is `ok: true`. |
| `RODI_USE_CLOUD=1` + `ANTHROPIC_API_KEY` | Real calls, recorded into `RODI_VLM_CACHE` (default `data/vlm-cache/<tool>/<sha>.json`). |
| `RODI_REPLAY=1` | Cache only and no network (demo). A miss is reported in `notes`. |
| `RODI_VLM_MODEL` | Model id. The default `claude-sonnet-4-5` is a constant in `vlm.go`. **Verify it** against the current model list; I could not reach the docs from this box. |

## 2. Capture protocol (receptionist)

1. Start at the front of the car, about 1.5 m away, with the phone upright. Walk all the way round in either direction, at a slow walking pace (30–75 s).
2. Keep the whole height of the car in frame on the flanks. Pause about 1 s at each corner.
3. Optionally finish with close-ups of anything suspicious. These become `closeup` frames. The smoother assigns them the neighbouring view.

No direction is enforced. Direction is inferred: `walk.direction` is CW for angel, bea and sergi and CCW for elisenda and jordi.

## 3. Algorithm

| Stage | File | What it does |
|---|---|---|
| Probe | `frames.go` `ProbeVideo` | ffprobe JSON. Rotation side-data is applied: bea and sergi are stored 1280x720 with −90°, so they are shown as 720x1280. |
| Pass 1 | `AnalyzeFrames` | ffmpeg decodes at 6 fps, as 160-px gray rawvideo over a pipe. Per frame it computes Laplacian variance (sharpness), a 64-bit DCT pHash, and a signed horizontal pan (column-gradient profile alignment, sub-pixel). |
| Select | `SelectKeyframes` | Target = 0.8 × duration, clamped to [24, 60]. Windows have equal *progress*: half time, half cumulative \|pan\|, so standing still adds nothing. In each window it keeps the best `sharpness/(1+0.15·\|pan\|)`. It then drops a frame if its pHash Hamming distance to the previous kept frame is < 6. |
| Pass 2 | `ExtractKeyframes` | One ffmpeg run with `select=eq(n,…)` writes full-resolution JPEGs (long edge ≤ 1280, autorotated). |
| Batching | `views.go` `GroupKeyframes` | Contiguous groups of 3–6 frames. A group closes at 120 px of cumulative pan or at a pHash jump of ≥ 30. Each group becomes one damage call. |
| Views | `claude.go` `ClassifyViews` | 16 frames per call, as 640-px thumbnails. `ViewFromObs` applies §3. `SmoothViews` runs Viterbi: stay 0.7, ±1 step 0.13, ±2 steps 0.015, across the car 0.0005. `Sectors` and `WalkDirection` follow. |
| Damages | `DetectDamages` | Per group, frames at ≤ 1280 px plus a view hint. Tool schema enums come from `schemas/zones.json`. Go re-validates every item: it drops unknown parts or frames, clamps confidence and bbox, maps an unknown type to OTHER, and keeps the warnings in `notes`. |
| Vehicle frame | `MapSide` | Unsided parts (bonnet, roof, tailgate…) → CENTER. A VLM "BOTH" → BOTH. In a FRONT view the car faces the camera, so screen-left = vehicle RIGHT. In a REAR view, screen-left = vehicle LEFT. The middle third → CENTER. Flank and corner views → the side of the view. An undecidable case → BOTH, flagged `SideAmbiguous`. |
| Dedup | `dedup.go` | Merges on the same part and compatible side, if the candidates are ≤ 4 s apart *or* in the same or an adjacent batch. An ambiguous-side candidate joins the sided cluster of the same part. Confidence = max + 0.1 per extra supporting frame (cap 0.95). |
| Output | `analyze.go` | Damages below 0.25 confidence are dropped. Items are numbered front→rear, then left→right on the diagram. Each gets `zone_label_es` (`Zones.Label`), a diagram anchor, an overview frame plus a padded crop (`crops/NN_PART_SIDE.jpg`), and `t_start/t_end` ±0.5 s. `no_damage_parts` = parts covered by the analysed views with no damage. `keyframes.json` (stats, groups, timings) is written next to the frames for the review UI. |
| Scorer | `eval.go`, `rodi-l5 eval` | Implements the LEVEL-BRIEFS rule: side equal (GT BOTH accepts any side), part ∈ {part} ∪ alt_parts, time overlap ±2 s, type ignored. Matching is one-to-one, greedy by confidence. A prediction that hits an already-matched GT item counts as a **duplicate**, neither TP nor FP. It reports recall, recall on `pdf_status=CONFIRMED`, precision, side accuracy, duplicates, and FP/min. `ViewAccuracy` scores sectors against hand view labels. |

## 4. Files changed (all in `work/L5-A/`)

New:
- `internal/intake/frames.go`: probe, pass 1/2, selection, `SampleVideo`.
- `internal/intake/views.go`: batching, `ViewFromObs`, Viterbi, sectors, direction, `MapSide`.
- `internal/intake/vlm.go`: `ToolCaller`, the Anthropic HTTP caller, record/replay cache, `MockCaller`, env gating.
- `internal/intake/claude.go`: prompts, tool schemas, strict validation.
- `internal/intake/dedup.go`
- `internal/intake/evidence.go`: crops, thumbnails, contact sheet, no font dependencies.
- `internal/intake/analyze.go`: `VLMAnalyzer`, which replaces the stub `NewAnalyzer`.
- `internal/intake/eval.go`: `Evaluate`, `Aggregate`, `ViewAccuracy`.
- `internal/intake/oracle.go`: the GT-driven mock VLM, plus a view-label loader.
- `internal/intake/clock.go`
- `internal/intake/l5a_test.go`: 12 tests, including an end-to-end test on an ffmpeg `testsrc` video.
- `cmd/rodi-l5/main.go`: `frames`, `run`, `eval` subcommands.
- `testdata/l5/views.labels.json`: hand view labels, see §5.

Modified:
- `internal/intake/intake.go`: removed the stub analyzer and the stub `Metrics`/`Evaluate`, which moved to `eval.go` with extra fields.

**Shared-file changes: none.** The schema, `schema.go`, `grade.go`, the Makefile and `client.go` are untouched. `rodi-grade l5` picks up the new analyzer through the unchanged `intake.NewAnalyzer(workerURL)` signature.

## 5. How to run

```bash
cd work/L5-A
go build -o bin/rodi-l5 ./cmd/rodi-l5
# stages 1-2 only (keyframes, batches, contact sheet <id>_sheet.jpg, keyframes.json)
bin/rodi-l5 frames --in ../../_input/videos-360 --out out/l5-frames
# full pipeline with the real VLM (owner, with key), then score
RODI_USE_CLOUD=1 ANTHROPIC_API_KEY=... bin/rodi-l5 run --in ../../_input/videos-360 --out out/l5 --vlm env
bin/rodi-l5 eval --gt testdata/l5 --pred out/l5 --json out/l5/_metrics.json   # add --min-conf 0.4 to sweep
# demo without network after one recorded run
RODI_REPLAY=1 bin/rodi-l5 run --in ../../_input/videos-360 --out out/l5 --vlm env
# plumbing test (no key needed)
bin/rodi-l5 run --in ../../_input/videos-360 --out out/l5-oracle --vlm oracle
# grading CLI path (same analyzer)
go run ./cmd/rodi-grade l5 --in ../../_input/videos-360 --out out/l5
```

`rodi-l5 run` also prints view accuracy against `testdata/l5/views.labels.json`. These are coarse hand labels I made from full-size keyframes. Only unambiguous stretches are labelled, with ±1 s boundaries. This is the metric for the real VLM's viewpoint step.

## 6. Measured results (this box)

### Keyframes + batches, real run on all 5 videos

Load average was 15–23 on 2 CPUs, because other agents were running, so wall times are inflated. CPU time is the better figure.

| video | dur s | display | analysed @6fps | keyframes | batches (pan 120) | wall s (stage) | CPU user s (incl. ffmpeg + sheet) |
|---|---|---|---|---|---|---|---|
| angel | 30.5 | 464x832 | 183 | 24 | 6 | 2.6 | 2.6 |
| bea | 26.8 | 720x1280 | 161 | 24 | 7 | 5.4 | 3.9 |
| elisenda | 60.2 | 464x832 | 361 | 48 | 15 | 5.2 | 4.5 |
| jordi | 75.0 | 576x1024 | 450 | 57 | 14 | 8.2 | 5.8 |
| sergi | 33.2 | 720x1280 | 199 | 27 | 9 | 4.1 | 4.2 |

pHash dedup removed no frame at the default threshold of 6. These walk-arounds keep moving, so the progress-window selection already avoids near-duplicates.

### Side-assignment sanity check against `testdata/l5/*.gt.json`

I read full-size keyframes:
- **sergi 7.3 s**: the steering wheel is visible through the front window, front toward screen-left → LEFT. This matches GT #1 and #2 (LEFT, 5–10 s) and confirms the bea/sergi `.txt` mirroring finding.
- **sergi 5.2 s**: rear face on screen-right, flank on screen-left → REAR_LEFT (GT #8, BUMPER_REAR LEFT, 4–5 s).
- **sergi 13.8 s**: FRONT_LEFT, with the chips visible on the bumper corner (GT #3).
- **sergi 25.0 s**: mirror on screen-right and no steering wheel → RIGHT. The fine line near the mirror is GT #6.
- **bea 7.2 s**: grille on screen-right → FRONT_RIGHT (GT #2).
- **bea 25.8 s**: front toward screen-left → LEFT (GT #1).
- **angel 8.0 s and 20.3 s**: LEFT and RIGHT respectively, consistent with the corrected route.
- **jordi and elisenda**: the contact sheets are consistent with their routes. The view ring gives jordi CCW (right → front → left → rear) and elisenda CCW.

The rule held on every frame I checked.

**Lesson:** in 110-px contact-sheet thumbnails I misjudged three of these frames myself, because mirror position is a misleading cue. View thumbnails for the VLM are therefore 640 px, and the prompt names the front-wheel/bonnet cue explicitly.

### VLM stage against the oracle mock

**This is a plumbing test, not model accuracy.** The oracle answers from the GT and the view labels, expressed in camera terms. It exercises JSON parsing, smoothing, `MapSide`, dedup, crops and the scorer on the real keyframes. 63 mock calls in total.

| video | GT | pred | TP | recall | recall CONFIRMED | precision | side acc | dup | view exact / ±1 / side-ok |
|---|---|---|---|---|---|---|---|---|---|
| angel | 2 | 2 | 2 | 1.00 | – | 1.00 | 1.00 | 0 | 0.89 / 0.98 / 0.93 |
| bea | 3 | 3 | 3 | 1.00 | – | 1.00 | 1.00 | 0 | 0.82 / 0.97 / 0.91 |
| elisenda | 6 | 5 | 5 | 0.83 | 2/3 | 1.00 | 1.00 | 0 | 1.00 / 1.00 / 1.00 |
| jordi | 10 | 10 | 9 | 0.90 | 6/6 | 1.00 | 1.00 | 1 | 0.98 / 1.00 / 0.98 |
| sergi | 8 | 8 | 8 | 1.00 | 3/3 | 1.00 | 1.00 | 0 | 0.87 / 1.00 / 0.96 |
| **all** | 29 | 28 | 27 | **0.93** | 11/12 | 1.00 | 1.00 | 1 | |

All outputs validate against `schemas/intake.v1.json` (jsonschema, Draft 2020-12), both the oracle run and the no-VLM `rodi-grade` run.

What the plumbing test found and fixed:
- `FUEL_FLAP` and `ROOF_EDGE` were missing from the flank part list.
- An ambiguous-side candidate at a sector boundary became a BOTH false positive.
- Dedup split one damage across batches that were more than 4 s apart.

What it still shows, by design:
- **Two distinct damages on the same part and side, close in time, merge into one item**: elisenda #1/#2 (one incident), jordi #8/#9 (bonnet dent + chips). The reviewer splits them if needed.
- jordi's two MIRROR BOTH observations, 35 s apart, give 1 duplicate.
- View "exact" below 1.0 is the quantisation of sector boundaries to keyframe times (~1.2 s). With perfect per-frame views, this is the ceiling.

### Not measured here, and why

- **Real VLM recall, precision and view accuracy.** There is no API key, and network access is limited to package registries. **No accuracy number for option A exists yet.**
- Receptionist seconds to finalise: no UI in this option.
- Token cost. *Estimate only*, using the ~w·h/750 tokens-per-image rule of thumb:
  - about 180 keyframes in total;
  - views at 360x640 ≈ 0.3k tokens per frame;
  - damages at 720x1280 ≈ 1.2k tokens per frame;
  - ≈ 280k input tokens for all 5 videos, about 50–90k per video.

## 7. Failure modes

- **Dark or wet paint at low resolution.** Fine scratches on white cars (sergi #5/#6, "Baja") are likely misses for any VLM. Expect high recall on the "obvious" items:
  - jordi: roof, hubcap, headlights, mirrors;
  - elisenda: rear impact;
  - angel: front bumper.
  Expect low recall on the subtle ones.
- **Reflections read as dents or scratches.** This is the main false-positive risk. Mitigations: the prompt rule, multi-frame support boosting confidence, `MinConf` 0.25, and everything is PENDING. Use `eval --min-conf` to tune on the 5 videos.
- **View errors.** A flipped `front_direction` on a flank flips the side of every damage in that batch. Viterbi fixes isolated flips but not a whole wrong sector. A deterministic cross-check (plate = end view, wheel ellipses = flank) is a TODO. It belongs to option C and should be merged as a second emission term.
- **End-view centre band.** In FRONT/REAR views the middle third maps to CENTER. A headlight dead-centre is impossible, but a bumper chip near the plate becomes CENTER. This is correct per GT (sergi #4).
- **Corner views.** End-face parts get the corner's side, even when the damage is on the far half of the end face. Rare, and visible to the reviewer.
- **Same-part merge**, described in §6.
- **API failures.** Each failure is retried 4× with backoff on 429/5xx/529. A batch that still fails is skipped with a note, and the result stays `ok`.

## 8. Effort remaining (estimate)

| Item | h |
|---|---|
| First real run with a key, read 20 random answers, adjust prompts (front cue, reflection guidance) | 2 |
| `--min-conf` sweep and choosing the threshold at ≥ 0.3 precision (acceptance rule) | 0.5 |
| Plate/wheel cross-check emission (from option C) in `SmoothViews` | 2 |
| Wire into `rodi-api` job `l5.damage` + SSE `damage.proposed` + `make demo-seed` with `RODI_REPLAY=1` | 3 |
| Merge with C's review UI and sheet (C owns them) | — |
| **Total for A's part** | **≈ 7.5** |

## 9. What the owner must do on the laptop

1. `export ANTHROPIC_API_KEY=…`, then check the model id: `RODI_VLM_MODEL=<current Sonnet/Opus id>`.
2. Confirm with RODI (ARCHITECTURE §10 Q9) that their images may be sent to a hosted API, and declare it in the README.
3. `RODI_USE_CLOUD=1 bin/rodi-l5 run --in ../_input/videos-360 --out out/l5 --vlm env`. This records `data/vlm-cache/`; keep that cache for the demo (`RODI_REPLAY=1`).
4. `bin/rodi-l5 eval --gt testdata/l5 --pred out/l5`. Put the table, including view accuracy, in `docs/03-levels/L5/REVIEW.md` and compare it against B. Accept A as the proposal source only if recall is best at precision ≥ 0.3.
5. Open `out/l5/<video>_frames/crops/` and check that the bboxes land on the damage. Bbox quality from the VLM is unmeasured.
