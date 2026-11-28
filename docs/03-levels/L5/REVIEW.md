# L5 review: 360° video → intake sheet (+ check-in/out compare)

Merged code: `/home/claude/rodi/work/L5-REVIEW/`. Patch against `repo/`: `docs/03-levels/L5/merged.patch` (80 files).
Status: `go build`, `go vet` and `go test ./...` pass. `tsc --noEmit` and `vite build` pass. Worker `pytest` passes (11 tests).

## 1. Decision

**Hybrid.** There is now one package, `internal/intake`, built in three layers:

1. **Backbone: C.**
   - Classical view/side engine: worker `/video/cues`, one-lap model, 8 sectors.
   - Keyframe strip and tap-to-add review UI.
   - RODI-style intake sheet.
   - Compare.
2. **Primary proposer: A's VLM damage call** (`VLMProposer`).
   - Runs on the shared `internal/vlm` client from L2-C: Anthropic structured outputs, OpenAI-compatible local server, record/replay.
   - Every proposal is `PENDING`.
   - The VLM no longer decides the viewpoint. Its per-damage `front_direction` cue is used **only** as a tie-breaker, where the classical sector cannot give a side.
3. **Optional offline proposer: B's YOLO path** (`YOLOProposer`), behind the same `Proposer` interface.
   - Part masks ∩ damage boxes, persistence, embedding dedup.
   - It uses C's view track instead of B's own parts-HMM.

Selection: `RODI_L5_PROPOSER=vlm|yolo|vlm,yolo`. The default is `vlm` when a VLM is configured; otherwise there are no proposals and the tap flow is used.

**Why.**
- C's side engine is the only side method that is measurable here.
- On the same reconciled labels it scores **0.831** side accuracy with **0 opposite-flank seconds**. B's scores **0.312** with **8 flips**. A's needs a VLM and cannot be measured without an API key.
- No option has a measurable *damage* recall here:
  - A has no API key.
  - B has no damage model; CarDD is licence-gated.
  - C proposes nothing by design.
- The acceptance rule ("better recall at ≥ 0.3 precision on the 5 GT videos") is therefore **undecidable on this box**.
- A is made primary because:
  - it needs no training;
  - it carries no licence risk;
  - its oracle ceiling on our pipeline is 0.93.
- B stays as an offline option, to be switched on only if the owner gets CarDD (or another dataset) and it beats A on `rodi-l5 eval`.

## 2. Scoring table (all numbers reproduced by me on this box)

### 2.1 Side/view engine vs one reconciled label set

Labels: three independent hand-label sets existed:
- A's `views.labels.json`;
- B's `views.labels.json`, at the same path;
- C's `<v>.views.json`.

All 225 labelled seconds were compared per second. **Every disagreement between the three sets was one sector apart (adjacent views). None was an opposite flank.** The merged file `testdata/l5/<v>.views.json` takes the majority per integer second. Seconds where all present labels differ (26 boundary seconds) and bea t = 8 s (pillar) are `null`. The A/B `views.labels.json` files are dropped.

Scorer: `rodi-l5 eval` (new `EvaluateSectors`). It scores `walk.sectors` of **any** intake JSON, so all options go through the same code. Side accuracy is computed over labelled flank and corner seconds; a FRONT/REAR prediction counts as wrong, and an opposite flank counts as a flip.

| video | **C** side acc (s) | C flips | C exact / ±1 | C dir | **B** side acc | B flips | B exact / ±1 | B dir | **A** |
|---|---|---|---|---|---|---|---|---|---|
| angel | **1.000** (20) | 0 | 0.76 / 1.00 | CW ✓ | 0.250 | 0 | 0.41 / 0.59 | CW ✓ | n/m |
| bea | **0.647** (17) | 0 | 0.36 / 0.77 | CW ✓ | 0.059 | 5 | 0.18 / 0.36 | UNKNOWN ✗ | n/m |
| elisenda | **0.591** (44) | 0 | 0.51 / 0.77 | CCW ✓ | 0.114 | 0 | 0.18 / 0.35 | CW ✗ | n/m |
| jordi | **1.000** (51) | 0 | 0.56 / 1.00 | CCW ✓ | 0.431 | 3 | 0.39 / 0.53 | CW ✗ | n/m |
| sergi | **0.909** (22) | 0 | 0.77 / 1.00 | CW ✓ | 0.682 | 0 | 0.39 / 0.77 | CW ✓ | n/m |
| **all** | **0.831** (128/154) | **0** | | 5/5 | 0.312 | 8 | | 2/5 | **not measurable** |

**GT items, side auto-filled from the sector** (21 LEFT/RIGHT items located in time):

| | correct | needs the tap position (FRONT/REAR sector) | wrong flank |
|---|---|---|---|
| C | 14 | 7 | 0 |
| B | 7 | 12 | 2 |

**Robustness to the label set.** C scores 0.818 against A's labels, 0.806 against B's and 0.821 against C's. B scores 0.374, 0.289 and 0.285 against the same three.

**Reproductions:**
- C's own track-based figure is **0.832** (149/179) with 0 flips, matching C.md.
- B's own `rodi-l5eval` figures match B.md §6.4. They were replayed from B's recorded worker answers (`/tmp/l5b-resp`, CPU-trained parts model, 2 epochs).
- **Live worker** (merged worker on :8295) against the cached cues: the sectors are **byte-identical on all 5 videos**.

**Why A is "n/m":**
- A's views come from the VLM.
- A's "view accuracy 0.82–1.00" in A.md comes from the oracle, which answers *from the same hand labels*. That is circular.
- B's low numbers measure an undertrained parts model as much as the HMM. Re-measure B after `make l5-yolo-train-parts` on the GPU if wanted.

### 2.2 Damage proposals (LEVEL-BRIEFS rule, one-to-one matching, `rodi-l5 eval`)

| run | recall | recall CONFIRMED | precision | side acc | FP/min | what it measures |
|---|---|---|---|---|---|---|
| A, real VLM | — | — | — | — | — | **not measured** (no API key) |
| B, real damage model | — | — | — | — | — | **not measured** (no CarDD weights; recall 0 by construction) |
| C | 0 | 0 | — | — | 0 | proposes nothing by design |
| A's oracle in A's tree (views = hand labels) | 0.931 (27/29) | 0.917 | 0.964 | 1.00 | 0.27 | plumbing with perfect views (A.md says 0.93: reproduced) |
| **Merged, oracle, C views, no tie-breaker** | 0.828 (24/29) | 0.917 | 0.800 | 0.897 | 1.60 | ceiling of a perfect VLM on **our** side engine |
| **Merged, oracle, C views + `front_direction` tie-breaker** | **0.931** (27/29) | 0.917 | 0.931 | 1.00 | 0.53 | same, if the VLM reads the car's front direction correctly |
| C `simulate` (GT tapped into the review flow) | 1.000 (29/29) | 1.000 | 1.000 | 1.00 | 0 | tap flow plus sector side; not detection |

Notes:
- **The oracle is not a model.** It answers in camera terms from the GT and the *true* view. Its only use is to measure what the Go chain loses:
  - Without the tie-breaker, bea loses 2 items and elisenda 1. The classical sector there is REAR/FRONT, so `MapSide` returns `BOTH` ("don't know") rather than guessing.
  - `TestOracleNeverFlipsFlank` asserts that no GT item ever lands on the opposite flank.
  - With the tie-breaker the ceiling is back to A's perfect-view 0.93.
  - The tie-breaker's real accuracy with Claude is unmeasured. A.md notes that the front direction is easy to misjudge on small thumbnails.
- **The matching rule is unified to one-to-one** (maximum bipartite, from B). A second prediction of an already-matched item is a false positive, and is also reported as `duplicates` (A's diagnostic).
  - C's original rule let one prediction count for several GT items.
  - Under the new rule, elisenda's single blow (one `BUMPER_REAR RIGHT` box for GT #1, #2 and #4) scores 1 of 3. This is stricter and honest. C's unit test was updated accordingly.
- All 26 intake JSONs produced in these runs validate against `schemas/intake.v1.json` (jsonschema, Draft 2020-12).

### 2.3 Merge criteria summary

| criterion | A | B | C | merged |
|---|---|---|---|---|
| 1. Level metric: side engine | n/m | 0.312, 8 flips | **0.831, 0 flips** | C's engine (0.831, 0 flips) |
| 1. Level metric: damage recall | n/m (oracle 0.93) | n/m (no model) | 0 (tap flow 29/29) | n/m live; oracle ceiling 0.83 → 0.93 with tie-breaker |
| 2. Robustness to bad video | VLM sees wet/low-res frames; reflections are its main FP risk | parts model blind on close flanks (50–82 % of frames have any part) | never flips a flank; errors are "flank → end" on bea and elisenda; needs a plate or red at one end | C engine; unknown sides become BOTH, not wrong |
| 3. Receptionist s/car | no UI | no UI | ≤ 90 s target, **estimate, not timed** | C's UI; AI items pre-filled as PENDING |
| 4. Code size | ~3.1k Go lines | ~2.7k Go + Python training | ~2.8k Go + UI | 6.1k Go lines in `internal/intake` (incl. 1.5k test lines; YOLO path ~1.2k of it, optional) |
| 5. Setup risk on Arch | API key, network | cu128 torch, ultralytics (AGPL), CarDD licence, GPU training 2–3 h | OpenCV in the worker only | default path = C + key; YOLO only on opt-in |

### 2.4 Pipeline timings (this box, 2 vCPU, load average 1–3 during the runs)

Live run: worker `/video/cues` on :8295, then Go, then keyframes, with `--proposer none`. Measured with `rodi-l5 run`.

| video | video s | cues (worker) s | views (Go) ms | keyframes (ffmpeg) s | wall s |
|---|---|---|---|---|---|
| angel | 30.5 | 7.4 | 2 | 2.0 | 9.4 |
| bea | 26.8 | 5.1 | 2 | 1.5 | 6.6 |
| elisenda | 60.2 | 13.5 | 3 | 2.6 | 16.1 |
| jordi | 75.0 | 19.2 | 8 | 2.1 | 21.3 |
| sergi | 33.2 | 7.1 | 2 | 2.0 | 9.1 |
| **total** | 225.7 | 52.3 | — | 10.2 | **62.5** |

C.md reported 28–63 s per video for cues; that was under load average 15–25.

Proposer stages:

| stage | angel | bea | elisenda | jordi | sergi |
|---|---|---|---|---|---|
| VLM frame sampling (A pass 1 + 2, pure Go + ffmpeg) | 2.8 s | 3.3 s | 3.7 s | 5.2 s | 3.6 s |
| VLM calls per video (batches of 3–6 frames) | 6 | 7 | 15 | 14 | 8 |

- **VLM calls:** 50 for all 5 videos. Real latency and tokens are **not measured**. A.md's estimate is ≈ 50–90k input tokens per video.
- **YOLO, live on sergi (CPU):** 134 frames at 4 fps, `imgsz` 320. The CPU-trained parts model was used with COCO `yolo11n-seg` as a *stand-in* damage model; it finds cars, not damage, so this is plumbing only. ByteTrack and the colour-histogram embedding fallback were used.
  - frames: 1.5 s;
  - worker: **7.1 s**;
  - total with cues: 16.4 s.
- **Offline replay** (`RODI_REPLAY=1`, no worker): `rodi-grade l5` on all 5 videos takes 7.4 s.

## 3. What was taken from each option

**C, backbone (unchanged unless noted):**
- `frames.go`: cue types, replay, `PickKeyframes`, `ExtractFrame`.
- `views.go`: one-lap model.
- `zonemap.go`: tap → zone.
- `dedup.go`: `DedupProposals`, review state machine, `Finalize`, summary.
- `sheet.go` and `templates/intake.html`.
- `compare.go`: `GeoComparer`.
- `internal/api/l5.go`: stateless `/api/v1/l5/*`.
- The whole web UI.
- `worker/rodi_worker/frames.py`.
- Cue cache `testdata/l5/cues`, `tapzone_cases.json`.
- `rodi-l5` CLI: `sheet`, `compare`, `views`, `simulate`.

**A:**
- Keyframe sampling (`vlm_frames.go`): sharpness, pan, pHash, `SampleVideo`.
- Batching (`GroupKeyframes`).
- Damage prompt and schema, strict validation (`validateObs`).
- `MapSide`.
- VLM dedup (`DedupVLM`).
- Evidence crops (`evidence.go`).
- The oracle, rewritten as a `vlm.Provider` that uses the true view, while Go uses the predicted view.
- Duplicate counting in the eval.
- `run` CLI with timings.

Dropped from A:
- its own HTTP client, replaced by `internal/vlm`;
- `report_views`, `ViewFromObs`, `SmoothViews` (the side engine is C's);
- the contact sheet.

The view cue survives as the per-damage `front_direction` tie-breaker.

**B:**
- `yolo_fuse.go`: persistence, ByteTrack and IoU linking, part/side vote.
- `yolo_locate.go`: `FrameGeom`, `Locate`, face-side split. `Emission` is kept for a future fused term; it is unused in the pipeline.
- `yolo_geom.go`, `yolo_partsmap.go`.
- `yolo_dedup.go`: union-find with embeddings, incident `GroupIDs`.
- `ExtractFrames`.
- Worker side: `damage.py`, `embed.py`, `train/`, `tools/bench_l5b.py`, `tests/test_l5b.py`.
- Client additions: `Detection.track_id/class`, `PartSeg`, `DamageResponse.parts/models/timings/warnings`, `Embed`.
- `lap` added to the `gpu` extra.
- Training make targets, renamed `l5-yolo-*`.
- Maximum-bipartite eval matching.

Dropped from B:
- the parts-HMM `viterbi.go` (measured weaker);
- `EmbeddingComparer` (C's comparer is the UI's);
- `rodi-l5eval` (folded into `rodi-l5 eval`);
- `Probe` (A's `ProbeVideo` is used).

**L2-C:**
- `internal/vlm`, copied **byte-identical** from `work/L2-C/internal/vlm`.
- Default model `claude-sonnet-5-5`. A's outdated `claude-sonnet-4-5` is gone.
- **The L2 reviewer owns this package.** The integrator must keep the L2-REVIEW version and drop this copy if they differ.

## 4. Files

**L5-owned (new):**
- `internal/intake/`: `analyze.go`, `frames.go`, `views.go`, `zonemap.go`, `dedup.go`, `eval.go`, `compare.go`, `sheet.go`, `templates/intake.html`, `evidence.go`, `clock.go`, `vlm_frames.go`, `vlm_propose.go`, `vlm_oracle.go`, `yolo_*.go`, plus tests:
  - `views_test`, `views_debug_test`, `zonemap_test`, `dedup_test`;
  - `vlm_propose_test` (new);
  - `yolo_fuse_test`, `yolo_locate_test`.
- `cmd/rodi-l5/main.go`: `run | eval | sheet | compare | views | simulate`.
- `internal/api/l5.go`, `internal/api/l5_test.go`.
- `worker/rodi_worker/{frames.py, embed.py}`, rewritten `damage.py`, `worker/{train,tools}/`, `worker/tests/{test_frames.py, test_l5b.py}`.
- `testdata/l5/{angel,bea,elisenda,jordi,sergi}.views.json` (reconciled), `testdata/l5/cues/*.cues.json` (160 KB), `testdata/l5/tapzone_cases.json`.
- `web/src/l5/*`, `web/src/components/{CarDiagram,SectorStrip}.tsx`.

**Shared (minimal; the integrator must merge these):**

| file | change |
|---|---|
| `internal/intake/intake.go` | Stub analyzer, comparer and `Evaluate` removed; interfaces unchanged. `NewAnalyzer(workerURL)` keeps its signature and now lives in `analyze.go`. |
| `internal/schema/schema.go` + `schemas/intake.v1.json` | `Walk.method`, `Walk.keyframes[] {t_s, view, path, sharpness}` (optional). New type `schema.Keyframe`. TS types are in `web/src/l5/types.ts`; `web/src/api/types.ts` has no intake type yet. |
| `internal/infer/client.go` | Additive: `VideoCues`, `Embed`, `PartSeg`, `EmbedResponse`, optional `Detection`/`DamageMeta`/`DamageResponse` fields. No key renamed. |
| `internal/api/server.go` | One line: `s.registerL5(mux)`. |
| `worker/rodi_worker/main.py` | `POST /video/cues`, `POST /embed`, 400 on undecodable frames, L5 model status in `/health`. |
| `worker/pyproject.toml` + `uv.lock` | `lap>=0.5` in the `gpu` extra only. |
| `Makefile` | `demo-seed`, `l5-eval`, `l5-yolo-data`, `l5-yolo-train-parts`, `l5-yolo-train-damage`. |
| `web/src/routes.tsx`, `web/src/screens/{Review,Compare}.tsx` | `/l5`, `/l5/comparar`, `/l5/:element`. `Review.tsx` keeps a `TODO(L4)` slot for the wheels table. |
| `internal/vlm/*` | **Owned by L2.** See §3. |

## 5. Environment

| var | effect |
|---|---|
| `RODI_REPLAY=1` (+ `RODI_REPLAY_DIR`, default `testdata/l5/cues`) | cues from the cache, no worker. The YOLO proposer also reuses `RODI_YOLO_REPLAY_DIR` (default `data/replay`). |
| `RODI_L5_PROPOSER` | `vlm`, `yolo`, `vlm,yolo`, or empty. Empty means `vlm` iff a VLM is configured, else none. |
| `RODI_USE_CLOUD=1` + `ANTHROPIC_API_KEY` | hosted Claude, model `RODI_VLM_MODEL` (default `claude-sonnet-5-5`). Without the gate a hosted provider is an **error in the notes**, never a silent call. |
| `RODI_VLM_RECORD=DIR` / `RODI_VLM_REPLAY=DIR` | record fixtures at the venue / offline demo replay. |
| `RODI_VLM_PROVIDER=openai-compat` + `RODI_VLM_URL` + `RODI_VLM_MODEL` | local Qwen-VL on the laptop GPU. Not "cloud". |
| `RODI_PARTS_WEIGHTS`, `RODI_DAMAGE_WEIGHTS`, `RODI_L5_IMGSZ`, `RODI_DINOV2` | worker YOLO path (B.md §5). |

## 6. Remaining work (hours, estimates)

| item | h |
|---|---|
| First real VLM run with a key: read 20 answers, tune the prompt, `--min-conf` sweep at ≥ 0.3 precision, measure the `front_direction` tie-breaker against the labels | 2.5 |
| DB wiring: `store.AddDamage`/`PatchDamage`, `POST/PATCH /inspections/{id}/damages`, `l5.frames`/`l5.damage` jobs, SSE `damage.proposed`, `demo-seed` → DB | 5 |
| View refinement for bea/elisenda ("flank → end" errors): piecewise k or a local HMM around the lap path; "invertir lados" button | 3 |
| Diagram tap → attach the keyframe; edit part on existing items | 1 |
| Compare on a real recorded check-in/out pair (ORB/ECC + SSIM per sector is still TODO) | 4–5 |
| Gotenberg PDF check and page-break polish | 1 |
| Time a real receptionist review on the phone | 1–2 |
| (Optional) YOLO path: train parts + damage on the GPU and `rodi-l5 eval` against A | 0.5 active + 2–3 GPU |
| **Total (without the optional row)** | **≈ 18–20** |

## 7. Owner's to-do on the laptop or at the venue

1. `cd worker && uv sync && make worker`. Then `make demo-seed INPUT=../_input/videos-360` (or `REPLAY=1`) and `make l5-eval`. Expect side accuracy 0.831 with 0 flips.
2. **Ask RODI (ARCHITECTURE §10, Q9)** whether their images may go to a hosted API. Declare it in the README.
3. With a key, run:

   ```
   RODI_USE_CLOUD=1 ANTHROPIC_API_KEY=… RODI_VLM_RECORD=data/vlm-fx go run ./cmd/rodi-l5 run --proposer vlm --in ../_input/videos-360 --out out/l5
   go run ./cmd/rodi-l5 eval --pred out/l5 [--min-conf 0.4]
   ```

   Put the real recall/precision table here. Keep `data/vlm-fx` for the demo (`RODI_VLM_REPLAY=data/vlm-fx`).
4. Check the model id against `GET /v1/models` on the day (default `claude-sonnet-5-5`).
5. Open `/l5` on the phone over Tailscale. Time 2–3 reviews with a stopwatch.
6. Record one check-in/check-out pair of the same car (add a removable sticker), then run `/l5/comparar`.
7. Only if CarDD is granted and time allows: `make l5-yolo-data l5-yolo-train-parts l5-yolo-train-damage`, then `RODI_L5_PROPOSER=yolo`, `rodi-l5 eval`. Keep YOLO only if it beats the VLM.

## 8. Open risks

- **No measured damage recall for any automatic proposer.** All recall numbers above are oracle ceilings or simulations. The jury demo therefore relies on C's tap flow plus whatever the VLM proposes.
- **The side engine is weak on bea and elisenda (0.59–0.65).** The errors are "flank predicted as end", never opposite flank. Effect: AI items there get side `BOTH` (or a tie-breaker side) that the receptionist must check.
- **The side engine needs a plate or tail-light red at one end.** A video with no visible plate can flip the whole lap. The UI colour strip makes this visible, but there is no one-tap fix yet.
- **The `front_direction` tie-breaker is unmeasured** with a real VLM. It never overrides a sided sector.
- **One-to-one scoring** penalises merged multi-part incidents (elisenda). The jury will likely look at the sheet, not this metric.
- **Licences:**
  - CarDD: non-commercial, prior consent.
  - Ultralytics: AGPL-3.0.
  - Both matter only if the YOLO path is used. The default path has no such dependency.
- **`internal/vlm` duplication with L2.** The integrator must keep one copy (L2's).
- **Hand labels:** 225 s on 5 videos, reconciled from three labellers. Treat 0.83 as indicative for the private set.
