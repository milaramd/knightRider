# Rodi Vision

HackEPS 2026: the RODI Motor Services challenge. A receptionist uses a phone to capture the 4 tyres and one 360° walk-around in under 3 minutes. The app then:
- reads the tyre code (L1/L2);
- measures tread depth (L3);
- writes the customer report (L4);
- writes the shop intake sheet with located damage (L5).

Architecture and decisions: `../docs/02-unified/ARCHITECTURE.md`. Per-level reviews: `../docs/03-levels/L*/REVIEW.md`. Integration log: `docs/INTEGRATION.md` (copy of `../docs/04-integration/INTEGRATION.md`). Frontend hand-off: `docs/FRONTEND-HANDOFF.md`.

> **RODI data is not in this repo and must not be published.**
> - The sample videos and report PDFs live in `../_input/`, outside the repo. `*.mp4` is git-ignored.
> - `testdata/l5/*.gt.json` and `testdata/l5/*.views.json` are derived from RODI's sheets and videos. So is `testdata/l5/cues/*.cues.json` (per-second colour/plate cues, no pixels).
> - **These files are for local evaluation only.** Keep the repo private, or delete `testdata/l5/` before publishing anything.

## Level status (measured by the reviewers, 2026-11-28; L5 row updated 2026-11-29)

The app now processes uploads end to end: the API job handlers run L2 sidewall, L3 tread and the L5 walk-around (`internal/api/pipeline.go`), and the manual-entry, damage and compare routes are implemented.

**Synthetic vs real.** Most numbers below are on synthetic or reviewer-made data. Only the L5 side engine and the L3 router "no false number" check ran on RODI's real videos. Re-measure everything on RODI's data on Saturday.

| Level | Method merged | Measured | Data |
|---|---|---|---|
| **L1** tyre code decode | Option B tokenizer + field state machine (Go). C's bounded-edit search is kept only for L2 candidates | 154 hand cases: **100 %** exact (B alone 97.4 %). In-model noise (2,307): **99.4 %** exact, 0 high-confidence wrong. Out-of-model noise: 14.2 % exact, which is the honest floor | synthetic / hand-written |
| **L2** sidewall OCR | A's close-up ensemble on RapidOCR (CPU: 5 contrast kinds at 0° + 6 tiles = 11 views; the old ±4° passes are opt-in) + B's wheel-ellipse polar unwrap (auto when a wheel is found) + C's gated VLM fallback (only for missing/amber fields, only if a provider is configured). Every line is judged by the L1 grammar | 66 tyres / 78 images, measured with the 3-angle (21-view) pipeline: size **93 %**, load/speed 90 %, DOT 93 %, all fields **86.4 %** (best single option 69.7 %). 2 confident-wrong (correlated misreads), 1 amber invention. ~20 s per photo on a contended 2-CPU box. The 0° default (about half the time) reproduces that vote by weighting each 0° kind as its 3 old angles: on the same reads at each angle it gives exactly the 3-angle vote (`TestVoteEquivGolden`) | **synthetic** renders only; real rubber is untested |
| **L3** tread depth | Router → ArUco depth stick (A2) → €1 coin (B) → profile card (A1). No-reference (C) is **off**. Go zones, calibration and rounding | LOTO MAE: stick **0.157 mm**, coin 0.194 (with IMU), card 0.285. Bad-phone stack: stick 0.208. **0 numbers** on 226 real coin-less RODI frames (null + manual entry) | **synthetic** renders (the coin is optimistic: inverse crime); the router check is real |
| **L4** customer report | A's rule engine + RODI-style HTML/PDF, B's React page `/r/{token}` + QR + finalize, C's labelled months-to-change estimate, optional guarded LLM rephrase (off) | 25/25 test inputs exact vs `expected.json`; 35/35 schema-valid; garbage values discarded | invented inputs |
| **L5** 360° intake | C's classical view/side engine + review UI + sheet + compare; A's VLM proposer (PENDING only); B's YOLO path optional; YOLO11n-seg parts model + hack-26 ColCar damage boxes (see "L5 parts model"). Check-in and check-out inspections are stored in the DB (`GET /vehicles/{plate}/inspections`, `GET /inspections/{id}/compare`) | Side accuracy **0.831**, **0 opposite-flank flips** (5 RODI videos, 154 labelled s). With the parts model and hack-26 damage boxes: damage recall **0.24**, precision **0.24**, side correct **0.80** (7 of 29 damages matched; 16 of 29 are types ColCar has no class for). Without a damage model or VLM, recall is not measured. Oracle ceiling 0.93 with the front-direction tie-breaker | **real** videos, hand labels |

## Layout

```
cmd/rodi-api/        Go: REST + SSE + SPA + uploads + in-process job runners (one binary)
cmd/rodi-grade/      Go: correction script, one JSON per element (no DB, no API)
cmd/rodi-l3-calib/   Go: L3 bench calibration (LOTO) + bake-off decision rule
cmd/rodi-l5/         Go: L5 run | eval | sheet | compare | views | simulate
cmd/rodi-l2bench/    Go: L2 bench run | score | probe (labels.csv)
internal/tyrecode    L1 decoder + L2 sidewall vote / VLM fallback (one grammar)
internal/l2eval      L2 scoring (exact fields, confident-wrong, invention CI)
internal/tread       L3 zones, repeats, calibration, rounding, traffic light
internal/calib       calibration bench captures (/calibracion) -> zips for rodi-l3-calib / rodi-l2bench
internal/report      L4 rule engine, estimate, HTML/PDF renderer (+ explain/: guarded rephrase)
internal/intake      L5 views/sectors, keyframes, VLM + YOLO proposers, dedup, sheet, compare, eval
internal/vlm         shared VLM client (Anthropic / OpenAI-compatible / record-replay), owned by L2
internal/{store,jobs,events,media,infer,api,grade,schema}   platform
schemas/             JSON Schemas of every output (grading contract) + zones.json
db/migrations/       Postgres schema (applied at API start)
worker/              Python inference worker (FastAPI, uv). Stateless, never touches the DB
web/                 Vite + React + TS mobile web app
assets/l3/           printable L3 depth stick + profile card (PDF/SVG, print at 100 %)
tools/l3/            L3 asset generator, focal tool, ray-traced sim, cross-evaluation
deploy/              docker-compose (Postgres 17, optional Gotenberg), Caddyfile, arch-setup.md
testdata/            l1 (cases, adversarial, frozen noise), l2 (VLM mock cases), l4 (25 inputs + expected), l5 (GT, labels, cues)
```

## Run

Requirements: Go ≥ 1.24, Node ≥ 20.19, Docker, `uv`, `ffmpeg` (L5), and Chromium or Gotenberg (PDF). On Arch, see `deploy/arch-setup.md`.

```bash
make db                      # Postgres 17 on 127.0.0.1:5432 (rodi/rodi)
make worker                  # inference worker on :8090  (EXTRAS="--extra ocr" for L2; "--extra gpu" for YOLO/DINOv2/Depth-Anything)
make dev                     # rodi-api :8080 + vite :5173
tailscale serve --bg --https=443 http://127.0.0.1:5173   # phone opens https://<laptop>.<tailnet>.ts.net
```

Other ways to run:
- **Without Postgres** (health, SPA, L1 decode, stateless L4 render, L5 demo routes): `RODI_NO_DB=1 go run ./cmd/rodi-api`.
- **Production-style:** `make build` (SPA + `bin/rodi-api`, `bin/rodi-grade`, `bin/rodi-l3-calib`, `bin/rodi-l5`, `bin/rodi-l2bench`), then `RODI_STATIC=web/dist bin/rodi-api`.
- **Demos without a car:**
  - `RODI_DEMO_DIR=testdata/l4/inputs` serves `/r/demo-01-brief-example`.
  - `make demo-seed REPLAY=1` processes the 5 sample videos into `out/l5` (needs `../_input/videos-360` and `ffmpeg`). Then open `/l5`.

## Vídeo de respaldo de la demo

The brief asks for a backup in case the live demo fails. `make demo-backup` drives the phone web app end to end with Playwright (Chromium, 390×844, dark theme, Spanish UI) and records it. The flow: Inicio → Nueva recepción (plate read from a synthetic plate photo) → wheel map → FL sidewall (2 synthetic photos, OCR), FR sidewall typed by hand → tread for all 4 wheels with the manual gauge entry → walk-around video upload → analysis → damage review (confirm one proposal, reject one, add one by hand with a photo) → Entregar (QR) → customer report `/r/:token` + printable sheet (PDF saved) → Informes → Salida → check-out walk-around → Entrada vs salida.

```bash
make demo-backup                       # ~10 min: builds, records, cleans up
DEMO_PACE=1.5 make demo-backup         # slower pauses between actions
```

It starts a throwaway stack only: a fresh `web/dist` build, `rodi-api` on `DEMO_PORT` (8196) with a scratch database (`DEMO_DB=rodi_demo` in the `DEMO_PG_CONTAINER=deploy-db-1` Postgres, dropped at the end) and media under a temp dir. It only reads the inference worker (`DEMO_WORKER_URL`, default `http://127.0.0.1:8091`) and the hack-26 backend for damage boxes (`DEMO_HACK26_URL`, default `http://127.0.0.1:8000`, `""` = none); it never starts or restarts them. The walk-around is `DEMO_VIDEO` (default `_input/videos-360/elisenda.mp4` next to the main checkout, RODI data: referenced by path, never copied). Chromium is Playwright's (`~/.cache/ms-playwright`); the API uses it for the PDF too. Other knobs: `DEMO_VIDEO_OUT` (check-out video), `DEMO_FAST` (speed-up of the analysis waits in the edited video, default 8, 0 = real time), `DEMO_HEADED=1`, `DEMO_PY` (Python with Pillow + OpenCV, default `worker/.venv/bin/python`).

Files land in `data/demo/` (git-ignored: they show RODI footage):
- `backup.mp4`: the edited video (analysis waits sped up, captioned), `raw.webm`: real time
- `shots/NN-<screen>.png`: one screenshot per screen (without captions), for slides
- `timing.json`: seconds per stage, with the check-in stages flagged (the < 3 min goal), also printed at the end
- `glitches.txt`: anything odd seen while driving the app (HTTP errors, console errors, fallbacks taken)
- `report.pdf`, `api.log`, `media/` (the synthetic stills)

Scripts: `tools/demo/` (`run.sh` stack + cleanup, `record.mjs` the Playwright flow, `make_media.py` synthetic plate and damage photos; sidewall photos from `worker/tools/synth_sidewall.py`). It has its own `package.json`, so the web build is unaffected.

## Correction script (graded L1–L3; L4/L5 provided too)

```bash
make worker &                                   # L2/L3/L5 call the worker; L1/L4 are pure Go
go run ./cmd/rodi-grade l1 --in codes.txt --out out/l1 --ref-date 2026-11-28 [--age-mode completed|calendar]
go run ./cmd/rodi-grade l2 --in sidewall_photos/ --out out/l2
go run ./cmd/rodi-grade l3 --in tread_photos/ --out out/l3 [--calib calib/l3.json] [--l3-fill-missing]
go run ./cmd/rodi-grade l4 --in testdata/l4/inputs --out out/l4      # + <id>.html/.pdf (RODI_L4_RENDER=0: JSON only)
go run ./cmd/rodi-grade l5 --in ../_input/videos-360 --out out/l5    # RODI_REPLAY=1: cached cues, no worker
```

Input layout:

| Level | One element is | Accepted input |
|---|---|---|
| L1 | one code | `.txt` (one per line, `#` comments), `.csv` (`id,text`), `.json` (array of strings or objects with `id` + `text`/`code`/`input`/…, or wrapped under `cases`/`items`/…), JSON Lines, or a directory of these. The content is sniffed, a BOM is ok |
| L2 | one tyre | each image in `--in`, or each sub-directory (all its images = one tyre, e.g. size + DOT close-up) |
| L3 | one tyre (1–3 photos) | each sub-directory, or flat files grouped by suffix `<id>_inner/_center/_outer` (also `_int/_c/_ext`, `_1/_2/_3`) |
| L4 | one vehicle | `rodi.report-input.v1` JSON files |
| L5 | one video | `.mp4/.mov/.webm` files |

Output:
- `--out/<element>.json` per element, validated by `schemas/<level>.v1.json`.
- `--out/_summary.json` for the whole run.
- L3 debug overlays go in `--out/debug/`.
- L4 also writes `<element>.html` and `<element>.pdf`.
- L5 also writes keyframes, `*.cues.json` and `*.timings.json`.

Behaviour:
- A failed element still gets its file, with `"ok": false, "error": "..."`. Every numeric key is present (`null` when unknown, never 0).
- The exit code is 0 when the run completes and 2 on usage errors.
- `--ref-date` fixes the tyre age so the output is reproducible.

## Sesión de calibración (real tyres + depth gauge)

A staff-only screen for the bench session with RODI's tyres and depth gauge. It is outside the check-in flow: open **`/calibracion`** (link "Calibración (equipo)" at the bottom of Home). Nothing it captures enters an inspection; files go to `RODI_CALIB_DIR` (default `./data/calib`, git-ignored, works with `RODI_NO_DB=1`).

**Capture, L3 (Banda):**
1. Tyre id: "Neumático nuevo" has the server hand out the next free id (`t01`, `t02`…, never the same one to two phones; chalk it on the tyre), or pick an existing tyre from the list to continue it. Then optional size (gives the radius), operator name (remembered on the phone), reference (Pal / Moneda / Tarjeta, default = first of `VITE_L3_ORDER`).
2. For each groove (interior, centro, exterior), take the photo with the same guide, overlay, angle bar and gravity tag as the receptionist screen, and type the gauge reading in mm (numeric keypad, `4,2`). The first photo of each groove needs a reading; later photos (other methods, more passes) may add one, and all readings become `gauge1_mm…gaugeN_mm` (the tool takes the median).
3. "Otra pasada" repeats the tyre with the same method (`p2_*.jpg`); tap a done groove to retake it (replaces the photo; its gauge reading is kept unless a new one is typed). A pass done in one go is timed (minus typing time) into `timing.csv`.

**Capture, L2 (Flanco):** MEDIDA and DOT photos (or one whole-wheel photo) of one tyre, then the code a person reads **in those photos**: size, load/speed, DOT. Empty = not scored, `-` = not in the photo, `?` = in the photo but illegible (the `rodi-l2bench` label semantics). The id (`s01`, `s02`…) is handed out by the server on save (or with "Flanco nuevo"); saving onto an id that already exists asks first ("Guardar como flanco nuevo" or "Sustituir"), so two phones never overwrite each other.

**Download and run** (buttons at the bottom of the screen; `GET /api/v1/calib/l3.zip`, `/api/v1/calib/l2.zip`; `GET /api/v1/calib/summary` gives the counts):

```bash
cd repo && unzip rodi-calib-l3-*.zip          # -> calib-data/labels.csv, timing.csv, <tyre>/<method>/<operator>/p<pass>_<zone>.jpg
make worker &                                  # :8090
make l3-calib                                  # = rodi-l3-calib --data calib-data --out calib/l3.json (+ calib/l3.report.json, bake-off decision)
unzip rodi-calib-l2-*.zip                      # -> l2-photos/labels.csv, l2-photos/<id>/*.jpg
make l2-bench IN=l2-photos                     # = rodi-l2bench run --in l2-photos --out out/l2bench
```

`calib-data/`, `l2-photos/` and the zips are git-ignored: real photos never enter git.

## Services and models used (declared as the FAQ requires)

| Service / model | Where | Licence | Required? |
|---|---|---|---|
| PostgreSQL 17 (Docker) | API persistence, job queue | PostgreSQL | yes for the app; not for `rodi-grade` |
| OpenCV (`opencv-contrib-python-headless`, incl. `cv2.aruco`) | L3 measurement, L5 cues, worker | Apache-2.0 | yes |
| RapidOCR (PP-OCR models on ONNX Runtime), CPU | L2 OCR (`--extra ocr`); also the licence plate reader on the new-inspection screen | Apache-2.0 | yes for L2; optional for the plate (typing always works) |
| ffmpeg | L5 keyframes and frame sampling | LGPL/GPL (system binary) | yes for L5 |
| Gotenberg 8 (Docker) **or** local Chrome/Chromium | HTML → PDF (L4 report; L5 sheet needs Gotenberg) | MIT / BSD | optional: HTML and browser print otherwise |
| Fira Sans (embedded in the L4 report) | report typography | SIL OFL 1.1 | bundled |
| Hosted VLM: Anthropic Claude (`claude-sonnet-5-5` by default) | L5 damage proposals; L2 fallback for missing/amber fields | API terms | **optional**, only with `RODI_USE_CLOUD=1` + `ANTHROPIC_API_KEY`. Never on the L1/L3 graded path. **Ask RODI whether their images may go to a hosted API** |
| Local VLM over an OpenAI-compatible API (e.g. Ollama + Qwen-VL) | same as above, offline | model-dependent | optional (`RODI_VLM_PROVIDER=openai-compat`) |
| Local LLM over an OpenAI-compatible API | L4 guarded rephrase at finalize | model-dependent | optional (`RODI_LLM_URL`), off by default |
| PyTorch + Ultralytics YOLO11-seg | L5 optional YOLO proposer (`--extra gpu`) | **AGPL-3.0** (Ultralytics) | optional, opt-in `RODI_L5_PROPOSER=yolo` |
| Carparts-seg dataset (training only) | L5 YOLO parts model | CC BY 4.0 (Roboflow "car-seg", G. Russo) | optional |
| CarDD dataset (training only) | L5 YOLO damage model | **non-commercial, prior consent, no redistribution** | optional; not obtained. Never commit images or `damage.pt` |
| DINOv2 (`facebookresearch/dinov2`, torch hub) | L5 YOLO-path crop embeddings (colour-histogram fallback) | Apache-2.0 | optional (`RODI_DINOV2=off` disables it) |
| Depth Anything V2 Small (HF transformers) | L3 option C no-reference depth | Apache-2.0 (Small only; larger variants are CC BY-NC) | optional, **off** (`RODI_L3C_DEPTH=1`) |
| hack-26 backend (colleague's FastAPI, `gitlab.com/iagoprietolamas/hack-26`): PP-OCRv5 mobile ONNX (Apache-2.0), ColCar YOLO11m-seg ONNX (`beaunix/colcar-vision`, **AGPL-3.0**), ArUco cross-section tread | L2 OCR / L3 tread / L5 damage boxes instead of our worker | as listed | optional, only with `RODI_HACK26_URL` (see `../docs/04-integration/HACK26-BACKEND.md`) |
| Tailscale serve / cloudflared | HTTPS for the phone camera | – | demo only |

## L5 parts model (car parts → damage location on the diagram)

The part/viewpoint model is a YOLO11n-seg fine-tuned on Carparts-seg (CC BY 4.0), collapsed to 12 side-agnostic part types (side comes from vehicle-frame geometry in Go). Weights are not committed; reproduce them on the RTX 5070 in about 22 min:

```bash
cd worker && uv sync --extra gpu --extra ocr
curl -LO https://github.com/ultralytics/assets/releases/download/v0.0.0/carparts-seg.zip && unzip -q carparts-seg.zip -d /data/carparts-seg
uv run python -m train.prepare_carparts --src /data/carparts-seg --dst /data/carparts-types
uv run python -m train.train parts --data /data/carparts-types/carparts-types.yaml --device 0   # -> worker/models/parts.pt
```

Measured 2026-11-29: mask mAP50 0.908 / mAP50-95 0.744 on the Carparts val split (401 images). On the 5 RODI walk-arounds, with hack-26's ColCar damage boxes (`RODI_L5_PROPOSER=yolo RODI_HACK26_CAPS=damage`): 7 of 29 damages matched on part + time (recall 0.24, precision 0.24, side correct 0.80). 16 of the 29 RODI damages are types ColCar has no class for (chip, scuff, faded, missing).

**Fusion tuning (2026-11-29).** `rodi-l5 sweep` re-runs the fusion (`FuseParams`, `MaxDamages`, a minimum box area) offline on cached backend answers and picks parameters with leave-one-video-out (LOVO) selection: for each video, choose on the other 4 and score on the held-out one. Objective: most matches with aggregate precision ≥ 0.24 and ≤ 6 false proposals per minute (each one costs the receptionist a reject tap). Held-out totals on the 5 videos (29 GT damages):

| Selection | Predicted | Matched | Recall | Precision | F1 | FP/min |
|---|---|---|---|---|---|---|
| Current defaults (`DefaultFuse`, hack-26 floor 0.25) | 29 | 7 | 0.24 | 0.24 | 0.24 | 5.9 |
| LOVO, full grid (30,720 configs) | 30 | 4 | 0.14 | 0.13 | 0.14 | 6.9 |
| LOVO, coarse grid (`MinScore` × `MinFrames`) | 31 | 6 | 0.21 | 0.19 | 0.20 | 6.7 |
| LOVO, coarse grid, limits relaxed to P ≥ 0.20, ≤ 8 FP/min | 32 | 8 | 0.28 | 0.25 | 0.26 | 6.4 |
| LOVO, no limits (recall only) | 67 | 13 | 0.45 | 0.19 | 0.27 | 14.4 |

The defaults stay. Within the FP budget, no configuration finds more than 7 matches even in-sample, and choosing on 4 videos does worse on the 5th. The detector limits recall, not the fusion. Recall roughly doubles only when the receptionist accepts about 14 false proposals per minute (`MinScore` 0.1, `MinFrames` 1, `LinkIoU` 0.5; those params are stable across folds). Re-run it on new videos:

```bash
RODI_REPLAY=1 RODI_HACK26_URL=http://127.0.0.1:8000 RODI_HACK26_CAPS=damage RODI_HACK26_DAMAGE_MIN=0.1 \
RODI_YOLO_DUMP_DIR=/tmp/l5cache go run ./cmd/rodi-l5 run --in VIDEOS --out /tmp/l5run --proposer yolo --worker http://127.0.0.1:8091
go run ./cmd/rodi-l5 sweep --cache /tmp/l5cache --gt testdata/l5 [--grid grid.json] [--min-precision 0.24] [--max-fpm 6] [--objective recall|f1]
```

`RODI_REPLAY=1` still replays the cues, but with `RODI_YOLO_DUMP_DIR` set the damage boxes always come from the backend, never from `data/replay/*.l5b.*.json` (those were fetched at the production 0.25 floor). Each dump records `detect_floor`, the confidence the damage backend was actually queried with; `sweep` warns on stderr when a cache's floor is above the lowest `MinScore` in the grid and drops the configs below it (they cannot be measured on that cache).

The dump (`<video>.l5cache.json`: detections, part masks, views and crop embeddings) is derived from the videos. Keep it out of git (`*.l5cache.json` is in `.gitignore`).

## Environment variables

| Variable | Default | Effect |
|---|---|---|
| `DATABASE_URL` | `postgres://rodi:rodi@127.0.0.1:5432/rodi?sslmode=disable` | API database |
| `RODI_NO_DB` | – | `1`: run the API without Postgres |
| `RODI_ADDR` | `127.0.0.1:8080` | API listen address |
| `RODI_DATA` | `./data/media` | content-addressed media store |
| `RODI_CALIB_DIR` | `./data/calib` | calibration bench captures (`/calibracion`, `/api/v1/calib/*`); see «Sesión de calibración» |
| `RODI_STATIC` | `./web/dist` | built SPA served by the API |
| `RODI_WORKER_URL` | `http://127.0.0.1:8090` | Python worker (Makefile; `--worker` flag in the CLIs) |
| `RODI_HACK26_URL` | – | hack-26 backend root (e.g. `http://127.0.0.1:8000`); unset = our worker only |
| `RODI_HACK26_CAPS` | `ocr,damage` | which calls go to hack-26 (`ocr`, `tread`, `damage`). Tread is opt-in. Damage views/parts still come from our worker. Logged once at startup |
| `RODI_HACK26_DAMAGE_MIN` | `0.25` | confidence floor for hack-26 damage boxes (their default is 0.40; 0.25 measured 3× the recall on the RODI videos, every proposal stays PENDING for review) |
| `RODI_YOLO_DUMP_DIR` | – | L5 YOLO proposer: also write `<video>.l5cache.json` there (raw answer even with warnings, queried at the backend floor only and recorded as `detect_floor`; never read from the replay cache) for `rodi-l5 sweep` |
| `RODI_HACK26_MARKER_MM` | – | ArUco marker side sent to hack-26 `/depth/tires`. **Required for `tread`**: without it hack-26 returns no mm, so tread stays on our worker (logged once) |
| `RODI_AGE_MODE` | `completed` | L1/L2 tyre age: `completed` years from the DOT week, or `calendar` (year difference) |
| `RODI_L2_VLM_MODE` | `fallback` | L2 VLM use: `fallback` (missing/amber fields only) \| `always` \| `off` |
| `RODI_L2_REQUIRE_SUPPORT`, `RODI_L2_ON_DISAGREE`, `RODI_L2_MAX_IMAGES`, `RODI_L2_SUPPORT_FULL` | – | L2 VLM guard policies (e.g. `REQUIRE_SUPPORT=load_speed` blocks VLM-only load/speed) |
| `RODI_L2_OCR_CACHE` | on | L2: the API reuses each sidewall photo's worker OCR across a wheel's jobs (worker backend only, never hack-26). The cache lives for the API process: restart the API after changing the worker's OCR settings, or set `0` to disable |
| `RODI_L2_REPAIR` | off | L2: also vote L1 `Candidates` repairs (measured worse on OCR) |
| `RODI_L2_MODE`, `RODI_L2_MIN_WHEEL_SCORE`, `RODI_L2_UNWRAP_VARIANTS`, `RODI_L2_WHEEL_DIRECT` (worker) | `auto`, `0.6`, `flat,inv`, `all` | L2 direct vs. wheel-unwrap path |
| `RODI_OCR_MAX_SIDE`, `RODI_OCR_TILE_KINDS`, `RODI_WHEEL_SEG_MODEL`, `RODI_L2_ORACLE_GEOMETRY` (worker) | `1600`, `flat,inv`, –, – | OCR input max side (px); tile kinds; optional wheel-segmentation YOLO model path; eval-only oracle wheel geometry |
| `RODI_OCR_VARIANTS`, `RODI_OCR_ROTATIONS`, `RODI_OCR_TILES`, `RODI_OCR_MIN_SCORE`, `RODI_OCR_CUDA`, `RODI_L2_DEBUG_DIR` (worker) | ensemble on | OCR ensemble size (rotations default to 0° only since 2026-11-29: half the time at no measured cost; `RODI_OCR_ROTATIONS=-4,0,4` restores the ±4° passes) |
| `RODI_L3_CALIB` | `calib/l3.json` | L3 calibration file (`rodi-grade --calib`) |
| `RODI_L3_ORDER` (worker) / `VITE_L3_ORDER` (web build) | `aruco_stick,eur1_coin,profile_card` / `stick,coin,card` | L3 method order; set from the `rodi-l3-calib` bake-off |
| `RODI_L3C_DEPTH` | off | L3 option C (Depth Anything) on |
| `RODI_DEPTH_MODEL` | `depth-anything/Depth-Anything-V2-Small-hf` | model for L3 option C |
| `RODI_L3_FOCAL_PX`, `RODI_L3_FOCAL_REF_W` | – | demo-phone focal length (from `tools/l3/focal.py`) |
| `RODI_L3_ASSUMED_ELEV_DEG` | `12` | coin lean when the photo has no IMU gravity |
| `RODI_COIN_DARK_RATIO` | `0.7` | router: dark-rubber guard around a €1 coin |
| `RODI_COIN_EUR2`, `RODI_ARUCO_DICT` | –, `DICT_4X4_50` | router tweaks |
| `RODI_L4_RENDER` | on | `0`: `rodi-grade l4` writes JSON only |
| `RODI_GOTENBERG_URL` | – | Gotenberg for PDFs (L4 falls back to local Chrome; the L5 sheet needs Gotenberg) |
| `RODI_CHROME` | auto-detect | Chrome/Chromium binary for the L4 PDF fallback |
| `RODI_PUBLIC_URL` | request host | base of the customer link in the QR (e.g. the cloudflared hostname) |
| `RODI_DEMO_DIR` | – | serve `rodi.report-input.v1` files as `/r/demo-<name>` |
| `RODI_LLM_URL`, `RODI_LLM_MODEL`, `RODI_LLM_KEY` | – | optional guarded L4 rephrase at finalize (OpenAI-compatible) |
| `RODI_USE_CLOUD` | off | `1` allows hosted providers (Anthropic). Without it, no hosted call is ever made |
| `ANTHROPIC_API_KEY` | – | key for the hosted VLM |
| `RODI_VLM_PROVIDER` | `anthropic` if `RODI_USE_CLOUD=1`, else none | `anthropic` \| `openai-compat` \| `replay` \| `none` |
| `RODI_VLM_MODEL` | `claude-sonnet-5-5` (anthropic) | VLM model id. Check it against `GET /v1/models` on the day |
| `RODI_VLM_URL`, `RODI_VLM_API_KEY`, `RODI_VLM_API_VERSION` | –, –, `2026-10-21` | VLM endpoint override, OpenAI-compatible key, `anthropic-version` header |
| `RODI_VLM_RECORD` / `RODI_VLM_REPLAY` | – | record VLM exchanges into DIR / answer only from DIR (offline demo) |
| `RODI_L5_PROPOSER` | `vlm` if a VLM is configured, else none | `vlm` \| `yolo` \| `vlm,yolo` |
| `RODI_L5_OUT` | `out/l5` | directory served by the no-DB `/api/v1/l5/*` routes and used for sheet images |
| `RODI_REPLAY`, `RODI_REPLAY_DIR` | –, `testdata/l5/cues` | L5: use cached cues, no worker |
| `RODI_YOLO_REPLAY_DIR` | `data/replay` | L5 YOLO replay cache |
| `RODI_PARTS_WEIGHTS`, `RODI_DAMAGE_WEIGHTS` | `worker/models/{parts,damage}.pt` | worker YOLO weights (not committed; parts: see "L5 parts model" above) |
| `RODI_L5_IMGSZ`, `RODI_L5_DEVICE`, `RODI_DINOV2`, `RODI_DINOV2_REPO` | – | worker YOLO / embedding tuning |
| `RODI_TEST_DATABASE_URL` | – | enables the Postgres integration tests (jobs, store) |
| `RODI_L1_EVAL` | – | `1`: run the slow L1 candidate-ranking evaluation test |

## Conventions

- **Left/right** means the vehicle's own sides, as seen from the driver's seat (`side_convention: VEHICLE_DRIVER_SEAT`). RODI's sample `bea.txt` and `sergi.txt` are mirrored relative to their PDFs; `testdata/l5` uses the PDF (vehicle) frame.
- **AI never confirms.** Every machine-proposed damage stays `PENDING` ("Pendiente de verificar") until a human taps Confirmar.
- **Traffic light** (from the rounded `min_mm`): `<1.6` ILLEGAL · `[1.6,3.0)` CHANGE · `[3.0,4.0]` PLAN · `>4.0` OK.
- **Plate reading** (`POST /api/v1/plate/read`, multipart `file`) answers `{"candidates":[{"plate","confidence","format"}],"raw_lines","elapsed_ms"}`, best first, nothing stored. One fast pass of the same RapidOCR via the worker's `/ocr/plate` (about 2 s on CPU; an older worker without it falls back to `/ocr/sidewall`, about 30 s), then `internal/plate` applies the Spanish grammar: `1234 BCD` (no vowels, Ñ or Q, so O/0, I/1, B/8, S/5... are fixed by position) and, read literally, the old provincial `B 1234 XY`. On the new-inspection screen it is the camera button inside the plate field; typing is never blocked.
- **Finalize** (`POST /api/v1/inspections/{id}/finalize`) freezes the customer report (kind CUSTOMER). With an optional body `{"intake": <rodi.intake.v1>}` it also freezes the intake sheet (kind INTAKE), served to staff at `/api/v1/inspections/{id}/intake(.html|.pdf)`.

## Tests

```bash
make test                                    # go vet + go test + tsc (+ worker pytest if the venv exists)
cd worker && uv sync --extra dev --extra ocr --extra sim && uv run pytest -q
RODI_TEST_DATABASE_URL=postgres://rodi:rodi@127.0.0.1:5432/rodi?sslmode=disable go test -p 1 ./...   # + Postgres integration
```
