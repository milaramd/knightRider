# L5 — Option B: local GPU models (YOLO11-seg parts + CarDD damage, HMM views, Go fusion)

Code: `/home/claude/rodi/work/L5-B/` (a copy of `repo/`). `go build ./... && go vet ./... && go test ./...` passes. Worker tests (`uv run pytest`) pass: 7 tests.

## 1. Approach

Pixels in the worker, decisions in Go.

```
video ─ffprobe/ffmpeg (Go, 4 fps, long side ≤ 960)─▶ frames[]
      ─POST /damage/detect (one ordered sequence)─▶ worker
            parts : YOLO11n-seg on Carparts-seg, collapsed to 12 side-agnostic types → masks (≤32-pt polygons)
            damage: YOLO11s-seg on CarDD (6 classes) + ByteTrack (model.track persist=True) → boxes + track ids
      ◀─ {parts[], detections[] (track_id, class, score, bbox)}
Go:   per-frame view emission from part geometry ─▶ 8-state ring HMM ─▶ Viterbi ─▶ sectors + CW/CCW
      damage bbox ∩ part polygon (Sutherland–Hodgman clip) ─▶ part; view + face position ─▶ LEFT/RIGHT/CENTER
      track persistence (≥ 2 frames, unless score ≥ 0.75) ─▶ candidates
      evidence crop (best frame) ─POST /embed─▶ DINOv2 ViT-S/14 vectors
      union-find dedup (part, side, type, time gap, cosine) ─▶ incident grouping ─▶ rodi.intake.v1 (all PENDING)
```

What makes it option B rather than A or C:

- **Fully offline, local models.** No hosted API. The models run on the RTX 5070. Without weights, the worker still answers 200 with warnings, so the Go path and the manual flow keep working.
- **The worker decides nothing.** It returns raw class names (`front_door`, `dent`) and geometry only. Viewpoint, left/right, part naming, persistence and dedup are all pure Go, and all of it is unit-tested.
- **Left/right never comes from dataset labels.** `prepare_carparts.py` removes the L/R classes before training. The reasons:
  - ARCHITECTURE §3 already forbids trusting dataset L/R.
  - There is also a training bug: Ultralytics' `fliplr=0.5` augmentation mirrors the pixels but not class ids like `front_left_door`. Half of the flipped samples would teach the wrong side.

  The side comes from the **longitudinal ordering of parts on screen**. Each part type has a position `u` along the car (front bumper 0 … rear bumper 1). A weighted regression of `u` on screen-x gives the sign: when `u` grows to the right, the front is on screen-left, so the camera sees the vehicle's **LEFT** flank. This is the ARCHITECTURE rule, generalised to corners. It holds for any walk direction.

## 2. Capture protocol (receptionist)

Same as the shared L5 protocol, with two option-B specifics.

1. Start anywhere. "Start at the front" is only a suggestion. Walk once around the car at about 1–1.5 m, phone upright, 30–75 s. The direction is free: the HMM infers CW or CCW.
2. Keep the whole height of the car in frame on the flanks. The side decision needs **at least two part types at different longitudinal positions** in one frame, for example the mirror and the rear door, or the headlight and the front door. Close-ups like elisenda's rim at 43–53 s carry no side evidence. The HMM carries the last flank through them, which works as long as the close-up follows the walk.
3. Slow down by any damage you already know about, for 2 s or more. Persistence needs at least 2 frames at 4 fps.
4. In review, each proposal shows its crop and its overview frame. Tap Confirmar, Descartar or Editar. Nothing is auto-confirmed.

## 3. Algorithm details (all in `internal/intake/`)

**View HMM** (`viterbi.go`, `views.go`):
- There are 8 states in ring order, clockwise seen from above: FRONT → FRONT_RIGHT → RIGHT → REAR_RIGHT → REAR → REAR_LEFT → LEFT → FRONT_LEFT.
- Transitions are per frame at 4 fps: stay 0.90, ±1 0.042 each, ±2 0.006 each, the rest 0.004 spread. CW and CCW are symmetric.
- The emission for each view combines three terms:
  - a Gaussian on the weighted mean `u` (ideal: FRONT 0.08, corner 0.25/0.75, flank 0.5, REAR 0.92);
  - a Gaussian on the flank-part share (doors, mirror, wheel);
  - ± the side-sign term, `kSign 2.5 × |r| × spread`. Face views get a penalty when a strong sign is present.
- Everything is scaled by an evidence factor in [0, 1] and clamped at −8 nats. A frame without parts emits a flat row, so the HMM carries the state.

**Locate** (`views.go`):
- The part is the one whose polygon covers at least 20% of the damage box, by coverage × score.
- Wheels resolve to front or rear from the frame's `u(x)` fit, so it is RIM_FRONT or RIM_REAR. `tire_flat` maps to WHEEL_*.
- A damage on no mask uses the `u` fit, because Carparts-seg has no fender, quarter panel, sill or roof classes. `u` < 0.3 gives FENDER_FRONT, `u` > 0.75 gives QUARTER_REAR, and a low box gives SILL. Otherwise the part is OTHER.

**Side:**
- Unsided parts (bonnet, windshield, roof, tailgate, rear window) are CENTER.
- On flank and corner views, the side is the view's flank.
- On FRONT and REAR, the side comes from the position inside the union box of the face parts. In FRONT, screen-right means the vehicle's LEFT; in REAR, screen-right means RIGHT. The thresholds are 0.38 and 0.62. Bumpers off-centre get the position "esquina".

**Fusion** (`fuse.go`):
- Detections are grouped by ByteTrack id. Untracked ones are linked greedily by IoU ≥ 0.3 over gaps of ≤ 2 frames.
- Persistence: a track needs at least 2 frames, or one detection with score ≥ 0.75.
- Part and side are a score-weighted vote over the track's frames. The best evidence frame maximises score × √area × centring.
- The confidence heuristic is `top3-mean-score × min(1, .55+.15·n) × (.7+.3·partCoverage)`, capped at 0.95. **It is not calibrated.**

**Dedup** (`dedup.go`): union-find.
- Same part, side and type: merge when the time gap is ≤ 3 s or the cosine is ≥ 0.85. This also covers "same corner filmed twice".
- Same part and side, any type: merge when the cosine is ≥ 0.92.
- The 20 most confident damages are kept, to stay inside the receptionist's < 3 min budget.
- Incident `group_id`s: damages on adjacent parts and the same side, whose best-evidence frames are ≤ 3 s apart. Spans are not used, because after dedup a span can cover the whole walk.

**Compare** (`compare.go`):
- Greedy one-to-one matching over the score `0.45 + 0.1·same part + 0.1·same type + 0.35·cos` (or +0.15 when no embeddings exist). Only pairs with the same side and the same or an adjacent part are considered. The threshold is 0.6.
- The outputs are `existing`, `new` (checkout only) and `not_seen` (checkin only), all PENDING.

**Eval** (`eval.go`, `vieweval.go`, `cmd/rodi-l5eval`):
- The brief's rule: same side (BOTH accepts either), part ∈ {part} ∪ alt_parts, time overlap ±2 s, type ignored.
- Matching is **one-to-one maximum bipartite** (Kuhn), so duplicates count as false positives.
- Reported: recall, recall on `pdf_status=CONFIRMED`, precision, side accuracy (among part+time hits), and FP per minute.
- The view metrics are computed against `testdata/l5/views.labels.json` (§6).

## 4. Files

New:
- `internal/intake/viterbi.go`, `views.go`, `geom.go`, `partsmap.go`, `fuse.go`, `dedup.go`, `eval.go`, `vieweval.go`, `compare.go`, `frames.go`, `analyze.go`
- `internal/intake/viterbi_test.go`, `views_test.go`, `fuse_test.go`
- `cmd/rodi-l5eval/main.go`: scores `rodi-grade l5` output against the GT and the view labels.
- `worker/rodi_worker/embed.py`: DINOv2 ViT-S/14 crop embeddings, with a colour-histogram fallback.
- `worker/train/{__init__.py, prepare_carparts.py, prepare_cardd.py, train.py, test_prepare.py}`
- `worker/tools/bench_l5b.py`: CPU/GPU latency benchmark.
- `worker/tests/test_l5b.py`
- `testdata/l5/views.labels.json`: hand-labelled viewpoint runs for the 5 videos (§6).

Rewritten: `worker/rodi_worker/damage.py`, which was a stub.

**Shared-file changes** (all minimal):
- `internal/intake/intake.go`:
  - stub analyzer and comparer replaced: `NewAnalyzer` returns `LocalModelAnalyzer`, and `NewComparer` returns `EmbeddingComparer` without an embedder;
  - `Metrics` extended with `gt_confirmed`, `matched_confirmed`, `part_time_matched`, `recall_confirmed`, `side_accuracy`, `fp_per_min`;
  - the `Evaluate` stub moved to `eval.go`.
- `internal/infer/client.go`:
  - `Detection` gets two optional fields, `track_id` and `class`;
  - new type `PartSeg`;
  - `DamageResponse` gets optional `parts`, `models`, `timings_ms` and `warnings`;
  - `DamageMeta` gets `track`;
  - new type `EmbedResponse` and method `Client.Embed`, which calls `POST /embed`.
  - All additions are optional. No key was renamed.
- `worker/rodi_worker/main.py`: the `POST /embed` route, a 400 response on undecodable frames, and the L5 weight status in `/health`.
- `worker/pyproject.toml`: `lap>=0.5` added to the `gpu` extra. ByteTrack needs it, and without it Ultralytics tries to pip-install it at runtime, which fails offline. `uv.lock` was updated for `lap` only.
- `Makefile`: targets `l5b-data`, `l5b-train-parts`, `l5b-train-damage` and `l5b-eval`.
- `intake.v1.json`, `schema.go` and `web/src/api/types.ts` are **unchanged**. The output validates against `schemas/intake.v1.json` (checked with `jsonschema`).

Not done here: the web screens (`Walkaround/Review/Compare.tsx`, `CarDiagram.tsx`), the intake sheet templates (`sheet.go`), the `l5.*` jobs in the API, and `make demo-seed`. These belong to option C's guaranteed UI, and B plugs into them only as a proposal source.

## 5. How to run

```bash
# worker (GPU laptop)
cd worker && uv sync --extra gpu --extra dev
RODI_PARTS_WEIGHTS=models/parts.pt RODI_DAMAGE_WEIGHTS=models/damage.pt \
  uv run uvicorn rodi_worker.main:app --host 127.0.0.1 --port 8090
# grading + eval (repo root)
make l5b-eval                     # = rodi-grade l5 --in ../_input/videos-360 --out out/l5 ; rodi-l5eval --out out/l5
RODI_REPLAY=1 make l5b-eval       # reuse cached worker output (data/replay/<video>.l5b.4fps.json)
```

Environment variables:
- `RODI_L5_IMGSZ`: default 640.
- `RODI_L5_DEVICE`: defaults to cuda:0 when available.
- `RODI_DINOV2=off`: use the colour-histogram fallback instead of DINOv2.
- `RODI_DINOV2_REPO`: a local dinov2 clone, for offline use.
- `RODI_REPLAY_DIR`: the replay cache directory.

Only complete worker answers, those without warnings, are cached.

## 6. Measured results (this build box: 2 shared CPUs, load average 15–25 from other agents, 8 GB RAM, no GPU)

All timings are warm, on CPU, with `torch.get_num_threads()=1` under heavy contention. Treat them as upper bounds; they say nothing about the RTX 5070.

**6.1 Downloads and environment (this box).**
- The `yolo11n-seg.pt` / `yolo11s-seg.pt` weights (GitHub releases) and `carparts-seg.zip` (133 MB) downloaded fine.
- Ultralytics 8.4.220 and torch 2.15.0+cpu installed in a scratch venv.
- DINOv2 ViT-S/14 loads from a local `git clone` (`RODI_DINOV2_REPO`), with weights from dl.fbaipublicfiles.com. `torch.hub.load("facebookresearch/dinov2:main")` got **HTTP 403** through this proxy (GitHub archive download). The worker then fell back to `colorhist-fallback`, as designed.
- CarDD could not be obtained (licence form, §9).

**6.2 CPU inference latency** (`worker/tools/bench_l5b.py`, frames extracted at 4 fps, long side ≤ 960):

| Model | imgsz | Mode | Warm mean ms/frame | p90 | Frames |
|---|---|---|---|---|---|
| yolo11n-seg (COCO, pretrained) | 640 | predict | 881 | 1081 | 20 (elisenda) |
| yolo11n-seg (COCO) | 320 | predict | 223 | 235 | 20 (elisenda) |
| yolo11n-seg (COCO) | 320 | **track (ByteTrack)** | 219 | 270 | 30 consecutive (sergi) |
| yolo11s-seg (COCO) | 640 | predict | 1428 | 1573 | 15 (sergi) |
| parts model (ours, n-seg, 320) | 320 | batch-16 predict inside `/damage/detect` | **44.5** | — | 903 (all 5 videos) |
| DINOv2 ViT-S/14 `/embed` | 224 | batch of 16 crops | 440 per crop (7.0 s/16, third call) | — | 16 |

- The first frame costs 11–17 s (model init and lazy imports).
- End-to-end `rodi-grade l5` on all 5 videos with the parts model only (903 frames, 171 s of video) took **72 s wall**: probe, ffmpeg, worker and Go.
- Plumbing run on sergi: COCO yolo11n-seg standing in as the "damage" model (it detects *cars*, not damage), with ByteTrack, crops and a DINOv2 embedding. It took **62 s wall** for 133 frames; the track step alone was 35.4 s.
- ByteTrack ids came back as expected: the car was id 1 on 127 of 133 frames, and the stray ids were short. The Go fusion turned them into 1 candidate. The output validates against `schemas/intake.v1.json`.

**6.3 Parts model trained on CPU here** (pipeline smoke test, NOT the deliverable model):
- Training: `train.train parts --imgsz 320 --epochs 2 --fraction 0.5` (1,578 training images, side-agnostic 12 classes), **2,274 s** on CPU.
- Validation (401 images), mask metrics: **mAP50 0.599, mAP50-95 0.388**. Box mAP50 was 0.599. After epoch 1 it was mask mAP50 0.274.
- Per-class mask mAP50:

| Class | Mask mAP50 |
|---|---|
| front_glass | 0.90 |
| front_bumper | 0.90 |
| hood | 0.89 |
| front_light | 0.77 |
| front_door | 0.63 |
| back_bumper | 0.60 |
| back_door | 0.56 |
| back_light | 0.56 |
| back_glass | 0.57 |
| mirror | 0.34 |
| tailgate | 0.30 |
| **wheel** | **0.17** |

- **On our videos it barely fires on flanks.** It finds 0.9–1.8 parts per frame. Only 50–82% of frames have any part. The detections are dominated by `front_bumper`/`front_glass`. Examples on elisenda:
  - no parts at all on the left flank (6–15 s);
  - the rear bumper is called `front_bumper` at 22–25 s.

  The cause: Carparts-seg is mostly full-car shots at 640 px, while we have close (about 1 m) flank views at 320 px, and the model has only had 2 CPU epochs.

**6.4 Viewpoint HMM on the 5 videos, with that weak parts model** (`rodi-l5eval`, against `testdata/l5/views.labels.json`, 0.25 s samples):

| Video | Samples | Exact | Within ±1 view | Flank side correct | Flank **swapped** L↔R | Direction pred / label |
|---|---|---|---|---|---|---|
| angel | 122 | 0.48 | 0.67 | 0.34 | 0.00 | CW / CW |
| bea | 110 | 0.18 | 0.36 | 0.05 | 0.27 | UNKNOWN / CW |
| elisenda | 244 | 0.18 | 0.39 | 0.12 | 0.00 | CW / **CCW** |
| jordi | 302 | 0.36 | 0.52 | 0.39 | 0.07 | CW / **CCW** |
| sergi | 134 | 0.47 | **0.88** | **0.77** | 0.00 | CW / CW |

How to read this:
- Most flank errors are "flank predicted as FRONT/REAR", not left/right swaps. The swap rate is 0 on 3 of 5 videos.
- When doors, mirrors and lights *are* detected, the geometry works. Examples: sergi; jordi 0–40 s (RIGHT 3–15.75 s, FRONT_RIGHT 16–23 s, FRONT 23–40 s, all matching the labels).
- Where the parts model is blind, the HMM has nothing to smooth: jordi's left flank, elisenda's left flank.
- **These numbers measure the undertrained parts model more than the HMM.** The HMM and the geometry are validated by the unit tests:
  - synthetic flank, face and corner frames;
  - a CW walk with 20% L/R-flipped frames and 20% empty frames recovers all 8 segments.
- Re-measure after `make l5b-train-parts` on the GPU.
- The view labels were made by this agent from 2 s contact sheets. Every sided GT item falls on a labelled view of the same flank, and a unit test checks this.

**6.5 Damage metrics.** **Not measurable here**: there is no damage model (§7). With no weights, every video gives 0 proposals, so recall is 0 by construction. This is not a result. The scorer is tested on the GT itself:
- the GT used as a prediction scores recall = precision = side accuracy = 1;
- mirrored sides score 0, with full part/time hits;
- duplicates and REJECTED items are handled.

**6.6 Tests.**
- Go: 18 tests in `internal/intake`, covering the ring/HMM, Viterbi smoothing and segments, emissions for 6 viewpoints, Locate (parts, wheels front/rear, quarter fallback, face sides, unsided parts), polygon clipping, fusion persistence and the IoU linker, dedup (time and embedding), incident groups, Evaluate on all 5 GTs, Compare, and the view labels.
- The full `go test ./...` is green.
- Worker: 7 pytest tests (no-weights path, bad frame 400, polygon simplify, embed fallback, CarDD COCO→YOLO conversion, Carparts L/R remap).

## 7. What could NOT be measured here, and why

- **Damage recall and precision of option B: not measured.** There are no CarDD weights. CarDD is licence-gated: you fill in a form and email it to USTC (§9). No damage model exists here, and the COCO model only finds cars. The eval harness is ready (`make l5b-eval`). Every number in the damage table above comes from a stand-in model or a placeholder, not from damage detection.
- **GPU latency on the RTX 5070: not measured.** This box has no GPU. The CPU numbers above are under heavy contention, so treat them as upper bounds.
- **A properly trained parts model: not available.** The parts model here had 2 epochs at 320 px on half of Carparts-seg (CPU). It is a pipeline smoke test, not the model the owner will train (60 epochs at 640 px).
- **Domain gap.** CarDD is ~0.7 MP stock and insurance photos. Our frames are 464–720 px wide video frames: soft, wet, with reflections on white paint (elisenda, sergi, bea). Expect a large recall drop on small chips and scratches. The GT has many "picotazos" (chips) at 0.2–0.6 certainty, and CarDD has no chip class.
- **DINOv2 dedup thresholds (0.85 / 0.92): not tuned.** Real damage crops are needed. The embedding endpoint itself works on CPU (§6).
- **Check-in vs check-out: no paired videos** of the same car exist, so the comparer is tested only on synthetic intakes.

## 8. Failure modes (expected, and how the design reacts)

| Failure | Effect | Mitigation in this option |
|---|---|---|
| Reflections or water read as dents/scratches (white cars) | False positives | ≥ 2-frame persistence. Never auto-confirm. Cap at 20 damages. Plan: a minimum box area and a "specular" filter (high V, low S in HSV) in Go. |
| Small chips below CarDD's scale at 640 px | Misses (GT jordi, sergi chips) | Train and infer at 960–1280 px on the laptop (`RODI_L5_IMGSZ`). Accept it. Option C's tap-to-add covers it. |
| Close-ups with no part context | No side evidence | The HMM carries the state. If a close-up starts the video, the side stays uncertain, because the prior is flat. |
| Damage on parts Carparts-seg lacks (fender, quarter, sill, roof, roof edge, fuel flap) | Wrong or generic part | `u`-fit fallback (fender/quarter/sill). Roof and fuel flap become OTHER, and the receptionist edits them. GT jordi roof/fuel flap/roof edge will be missed by part. |
| CarDD class mismatch (no chip/scuff/faded/missing classes) | `type` wrong | Type is not part of matching. The receptionist edits the type chip. |
| One impact spans several parts (elisenda G1) | Several proposals | `group_id` pre-fill. Merge in the UI. |
| ByteTrack id switches during fast pans | Duplicate tracks | Time-gap and embedding dedup. |
| Worker without weights | No proposals | 200 + warnings. The intake notes say so. The manual flow still works. |

## 9. Data, weights and licences (verified 2026-11-28)

| Asset | Where | Licence and terms |
|---|---|---|
| **Carparts-seg** (3,833 images, 640×640, 23 classes; we collapse them to 12 types) | `https://github.com/ultralytics/assets/releases/download/v0.0.0/carparts-seg.zip` (133 MB; downloaded and unzipped fine here). Docs: docs.ultralytics.com/datasets/segment/carparts-seg | The source is Roboflow Universe "car-seg" by Gianmarco Russo, listed as **CC BY 4.0**. Ultralytics' docs give no licence for the data. Their YAML header is AGPL-3.0, which is their code licence. Attribute Roboflow/Russo in the README. |
| **CarDD** (about 4,000 images, more than 9,000 instances; dent, scratch, crack, glass shatter, lamp broken, tire flat; split 2,816/810/374; COCO polygons) | cardd-ustc.github.io. Access: fill in `docs/CarDD_license.pdf` and email it to the PIC Lab (USTC) to get the link. | **Research use needs the lab's prior consent. Commercial use needs authorisation. No redistribution.** Unofficial Hugging Face mirrors (e.g. `harpreetsahota/CarDD`, `mouen5/CarDD`) exist, but they are non-commercial research copies, so do not rely on them. A company-sponsored hackathon may count as commercial: **ask the lab and the organisers before using it.** Never commit the images or the fine-tuned `damage.pt` to a public repo. |
| YOLO11n-seg / YOLO11s-seg weights | `github.com/ultralytics/assets/releases/download/v8.3.0/yolo11{n,s}-seg.pt` (downloaded fine here) | **AGPL-3.0** (Ultralytics). Fine for an open-source hackathon repo. A closed product would need the Ultralytics enterprise licence. Declare it in the README. |
| DINOv2 ViT-S/14 | Code from `github.com/facebookresearch/dinov2`, weights from `dl.fbaipublicfiles.com` (both reachable here; loaded via a local clone) | **Apache-2.0** (code and weights). |

**Fallback if CarDD is refused:** train the damage model on a CC BY Roboflow Universe car-damage set, or label about 150 frames from our own check-in videos (not RODI's, which may not be reused). The `prepare_*`/`train.py` split already supports any YOLO-seg dataset.

## 10. What the owner must do on the laptop (Arch, RTX 5070 Laptop 8 GB)

```bash
# 0. Driver + toolchain. Blackwell needs the open kernel modules; Arch's nvidia-open package provides them.
sudo pacman -S --needed nvidia-open nvidia-utils ffmpeg uv git go
nvidia-smi                                  # driver ≥ 570, "CUDA Version: 12.8" or newer
sudo nvidia-smi -pm 1                       # persistence mode; stay on AC power

# 1. Worker env with cu128 PyTorch (pyproject pins torch to the cu128 index)
cd ~/rodi/worker
uv sync --extra gpu --extra dev
uv run python -c "import torch;print(torch.__version__, torch.cuda.is_available(), torch.cuda.get_arch_list())"
#   -> must print True and a list containing 'sm_120'

# 2. Parts model (Carparts-seg, CC BY 4.0)
cd ~/rodi && make l5b-data                  # downloads to ~/data, writes ~/data/carparts-types/carparts-types.yaml
make l5b-train-parts                        # yolo11n-seg, 60 ep, 640 px, batch 16 -> worker/models/parts.pt
#   equivalent: cd worker && uv run --extra gpu python -m train.train parts --data ~/data/carparts-types/carparts-types.yaml
#   if CUDA OOM: add --batch 8 (8 GB VRAM)

# 3. Damage model (CarDD, only after the licence is granted)
cd worker
uv run python -m train.prepare_cardd --coco-root ~/data/CarDD_release/CarDD_COCO --dst ~/data/cardd-yolo
uv run --extra gpu python -m train.train damage --data ~/data/cardd-yolo/cardd.yaml   # yolo11s-seg, 80 ep, 640, batch 12
#   if OOM: --batch 8 ; for small chips try --imgsz 960 --batch 4

# 4. Pre-cache DINOv2 (Friday night, needs Internet once). A local clone is the robust path:
#    torch.hub's GitHub archive download got HTTP 403 behind this box's proxy.
git clone --depth 1 https://github.com/facebookresearch/dinov2 ~/data/dinov2
export RODI_DINOV2_REPO=~/data/dinov2       # add to the worker's env
uv run --extra gpu python -c "import torch; torch.hub.load('$HOME/data/dinov2','dinov2_vits14',source='local')"  # caches weights in ~/.cache/torch/hub/checkpoints

# 5. Run + evaluate on the 5 videos
make worker EXTRAS="--extra gpu"            # loads worker/models/{parts,damage}.pt by default
make l5b-eval                               # writes out/l5/*.json + prints metrics; fills data/replay for RODI_REPLAY=1
uv run --extra gpu python tools/bench_l5b.py --weights models/damage.pt --frames ../out/l5/elisenda_frames/frames --track
```

Training-time estimates. **These are not measured; there is no GPU here.**
- Parts: about 30–45 min for 60 epochs.
- Damage: about 60–100 min for 80 epochs.
- Ultralytics' `patience` stops early when validation plateaus.

## 11. Effort remaining (hours, owner + agents)

| Item | h |
|---|---|
| Train parts + damage models on the laptop (mostly waiting), check `sm_120` | 0.5 active (+2–3 h of GPU time) |
| `make l5b-eval`. Tune HMM `kSign`/`Stay`, persistence and dedup thresholds against the 5 GT videos and the view labels | 2 |
| Specular / minimum-area false-positive filter in Go | 1 |
| Wire `l5.frames` / `l5.damage` jobs in the API (call `Analyzer.Analyze`, store damages, emit `damage.proposed`) | 2 |
| `make demo-seed` with `RODI_REPLAY=1` | 0.5 |
| Merge with option C's review UI and intake sheet (B is only the proposal source) | 1–2 |
| CarDD licence email, plus a fallback dataset if it is refused | 0.5 + (3 if a fallback is labelled) |
| Re-measure the view HMM with the GPU-trained parts model. If flank recall stays low, add our own frames (about 100 labelled flank frames) to Carparts-seg | 1–3 |
| **Total** | **about 9–14 h** |
