# Using our frontend on the hack-26 backend: feasibility

Colleague's repo: `gitlab.com/iagoprietolamas/hack-26` (read on 2026-11-29, commit `f730cb1`). It is a FastAPI + PostgreSQL backend with a separate private "vision" FastAPI service (local ONNX Runtime on CPU), and its own React frontend.

## Verdict

**Feasible, but not as a drop-in swap.** Pointing our web app at their backend would mean rewriting most of the app's data layer. Their **processing**, though, plugs in cleanly behind our Go API. This branch does that: our Go API keeps owning storage, jobs, SSE, reports and the customer link, and sends the vision calls to their backend. It is switchable per capability (`RODI_HACK26_URL`, `RODI_HACK26_CAPS`).

## Why the frontend cannot talk to their API directly

| What our web app needs | Ours (`/api/v1`) | hack-26 |
|---|---|---|
| Create an inspection by plate | `POST /inspections {plate}` | Vehicle first: `POST /vehicles`, then `POST /inspections {vehicle_id}` (root paths, no `/api/v1`) |
| Upload media and keep it | `POST /inspections/{id}/media` (multipart, stored content-addressed, `/blobs/...` URLs) | **No media storage.** Images are analysed in memory and discarded. Damage evidence comes back as base64 |
| Async results | Job queue + SSE `GET /inspections/{id}/events` (`tyre.decoded`, `tread.measured`, `intake.ready`, ...) | **All synchronous.** The request blocks until the model answers. No jobs, no events |
| Aggregate for the wheel map | `GET /inspections/{id}` with tyres, tread, damages, media | `Inspection` holds `tires[]` / `damages[]` written by the client through `PATCH` |
| Customer report and link | `POST /finalize` → public token, `/r/{token}`, HTML + PDF, QR | `GET /inspections/{id}/report` + ReportLab PDF. No public token or customer page |
| L5 walkaround intake and diagram | Intake JSON, keyframes, zones, check-in/out compare | Per-image/per-video boxes; location is only the `zone` capture hint (no part locator) |
| Auth / CORS | none (same origin) | none (same origin through Caddy) |

Porting the frontend would mean rewriting `web/src/api/client.ts`, dropping SSE for blocking calls (a 30–300 s wait on a phone), building a media store on their side, and re-creating the public report and the L5 intake. That is our whole Go API again.

## What maps cleanly: the vision calls

Our Go API already calls a stateless Python worker over HTTP for exactly three things. Their backend exposes the same three:

| Capability | Our worker | hack-26 route | Adapter mapping |
|---|---|---|---|
| L2 sidewall OCR | `/ocr/sidewall` → lines | `POST /api/v1/tires/ocr` (field `image`, one per call) | regions → `OCRLine` (normalised polygon → pixel box). Our L1 grammar, voting and VLM fallback still run on the lines |
| L3 tread | `/tread/measure` → zones | `POST /api/v1/depth/tires` (1–4 `files`, `view=auto`) | `measured`/`estimated` zones → `TreadZone` (`INNER/CENTER/OUTER`); `experimental`/`unknown` are dropped (no mm). Own method `hack26_aruco` (or `hack26_manual_reference`): **no native calibration** from `calib/l3.json` applies, and `rodi-l3-calib` fits it separately. Marker-scaled → reference `ARUCO_GAUGE` (metric, no cap); unscaled → `NONE` (our 0.3 confidence cap applies). A photo with a zone hint keeps only that hack-26 zone. `zone_layout` stays `unknown`, and their `orientacion_interior_exterior_no_determinada` warning is copied onto each zone. Only used when `RODI_HACK26_MARKER_MM` is set |
| L5 damage boxes | `/damage/detect` → detections | `POST /api/v1/damage/image` (raw body, one per frame) | `confidence` = max(our min score, floor). The floor is 0.25 by default (their own default is 0.40; 0.25 tripled recall on the 5 RODI videos at equal precision) and is set with `RODI_HACK26_DAMAGE_MIN` (a value between 0 and 1). Detections → `Detection` with `Class` = their class. ColCar uses the same six CarDD classes our fuser already maps. **Views and car-part masks still come from our worker**, because hack-26 has no part locator, and those place the damage on the diagram |

Code: `repo/internal/infer/hack26.go`, wired in `infer.New` (logs once which URL and capabilities are active). Every consumer (L2 reader, L3 measurer, L5 YOLO proposer, grading CLIs) picks it up without changes. Per-image calls stop at the first failure.

**Content types and sizes.** The adapter sniffs the bytes (not the extension). Tread takes JPEG/PNG; OCR and damage take JPEG/PNG/WebP. Limits: OCR and tread 10 MB, damage 12 MB; OCR and damage 24 MP. Anything else (GIF, an oversized photo) is re-encoded as JPEG and downscaled when Go's standard library can decode it; otherwise (HEIC/HEIF, BMP, TIFF, oversized WebP) that image is skipped with a warning and the rest of the call goes on.

**Caches are keyed by backend.** `infer.Client.Backend(capability)` returns `worker` or `hack26`. The L5 replay file becomes `<stem>.l5b.<fps>fps.hack26.json` and the `rodi-l2bench` raw cache key gets a `.hack26` suffix, so worker and hack-26 answers never mix. Worker caches keep their old names.

## Which of their processing is worth taking

| Level | Ours (README, 2026-11-28) | Theirs | Suggestion |
|---|---|---|---|
| L2 OCR | RapidOCR 11-view ensemble (21 with `RODI_OCR_ROTATIONS=-4,0,4`) + wheel unwrap + VLM fallback, 86 % all-fields on synthetic | RapidOCR PP-OCRv5 mobile, up to 6 passes, ONNX | **A/B on real photos** with `rodi-l2bench`. Same engine family, so expect similar results |
| L3 depth | Stick 0.16 mm / coin 0.19 / card 0.29 MAE (synthetic) | mm only from a **cross-section view with an ArUco marker** (DICT_4X4_50). Top-down, neural and TWI give no mm. Their STATUS says not validated on real tyres | **Keep ours.** Their protocol needs a different photo than our capture screens ask for |
| L5 damage | Recall **not measured**: no damage model trained (CarDD licence) | Trained ColCar **YOLO11m-seg ONNX**, CPU | **Take theirs.** Run with `RODI_L5_PROPOSER=yolo RODI_HACK26_CAPS=damage` (or `ocr,damage`) |

## How to run

1. Their backend: `cp .env.example .env`, fetch the weights (`scripts/Get-MvpModels.ps1`, or the same Hugging Face files into `weights/`), then `docker compose --profile vision up -d --build --wait`. It serves on `127.0.0.1:8000`, and Compose sets `INFERENCE_PROVIDER` so the backend forwards to the vision container.
2. Ours, as usual, plus:
   ```sh
   export RODI_HACK26_URL=http://127.0.0.1:8000
   export RODI_HACK26_CAPS=ocr,damage   # the default; add ",tread" to try their tread
   export RODI_HACK26_MARKER_MM=20      # only for tread: the printed ArUco side, required
   export RODI_HACK26_DAMAGE_MIN=0.25   # optional: damage confidence floor (default 0.25)
   export RODI_L5_PROPOSER=yolo         # the damage boxes are used on the YOLO path
   make -o db dev
   ```
   Tread without `RODI_HACK26_MARKER_MM` stays on our worker (hack-26 has no metric scale without it), and the API logs why once.
   Our worker should still run (`RODI_WORKER_URL`) for views and parts. Without it, damages get no part or side.

## Open points

- **Licence:** their damage model (`beaunix/colcar-vision`) is **AGPL-3.0**, like the Ultralytics path we already declare. Fine for a hackathon demo, but the README must list it (done).
- **Formats:** their routes accept JPEG, PNG and WebP (tread: JPEG and PNG). The adapter converts what Go can decode and skips the rest with a warning (see above). A HEIC photo is skipped, not converted; the web app uploads camera JPEGs, so the normal flow is fine.
- **Speed:** damage is one HTTP call per sampled frame (4 in parallel). Speed is not scored.
- **Not tested end to end** against a live hack-26 instance here: the weights were not downloaded. The adapter is covered by unit tests against a fake server built from their pydantic schemas (`internal/infer/hack26_test.go`).
- If we want their **report rules** (zone imbalance > 2 mm, axle difference > 3 mm, DOT age 6/10 years), port them into `internal/report`. They are deterministic and small.
