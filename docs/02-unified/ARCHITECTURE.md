# Rodi Vision — unified architecture

This document replaces the three ideation proposals: A (classical CV), B (ML/GPU) and C (product/platform). It is binding for the level work packages in `LEVEL-BRIEFS.md`. The scaffold that implements it is in `/home/claude/rodi/repo`. It builds, vets and tests green, and the API has been run end-to-end against Postgres 16.

## 1. Agreement across A, B and C

All three proposals converge on these points. They are not reopened.

- **L1 is pure Go**: a tolerant tokenizer/regex plus ETRTO load and speed tables. The L1 grammar is also the L2 validator, so it is built first and built carefully. An LLM parser is rejected because it is non-deterministic and can hallucinate a load index.
- **L3 is a metrology problem, not an ML problem.** Monocular depth networks give relative depth with cm-level error. Phone LiDAR cannot be reached from a mobile browser and is too coarse anyway. The only route to ±0.5 mm is a **reference object in the measurement plane** plus classical edge geometry, calibrated against RODI's depth gauge on Saturday.
- **L4 is a deterministic rule engine** with stable rule IDs and a templated report. An LLM may at most rephrase sentences. It never decides content or numbers ("informe clar i honest").
- **The human stays in the loop.** Every machine damage is "Pendiente de verificar" (`PENDING`). Only a receptionist tap makes it "Confirmado". This mirrors RODI's own PDFs.
- **Every level has a manual fallback.** The FAQ allows it: "if a level fails, enter the data by hand; the next levels still score". Every value carries `source: AUTO | CORRECTED | MANUAL | GAUGE`.
- **Capture is controlled on the phone.** Overlays and quality gates (blur, clipping, fill) run before the models see anything. A failed gate never blocks: "Usar igualmente" tags the media `quality.forced`.
- **Python is one isolated, stateless worker** behind Go. It never touches the DB.
- **Postgres is chosen for its features, not its load.** 200 cars/day is about 11k rows/day, which SQLite could also handle. Postgres gives JSONB, `SKIP LOCKED`, multi-writer access and a future multi-centre rollout. Media stays on disk, content-addressed.
- **Side detection must not depend on walk direction.** Rule: on a side view, front of the car on screen-left ⇒ the vehicle's LEFT side.
- **Ask RODI on Saturday morning** how the private L2/L3 test photos are taken. This decides L3.

## 2. Conflicts and rulings

| # | Topic | Positions | Ruling | Why |
|---|---|---|---|---|
| 1 | **L3 primary method** | A: ArUco *tangent-profile card* (silhouette of all grooves in one shot). B: ArUco *depth stick* pushed into each groove. C: UI built around a *€1 coin* target. | **Bake-off on Saturday at 15:00** on ≥ 30 gauge-labelled grooves. The lowest MAE wins. **Default: tangent-profile card**, with the depth stick as a variant inside the same option (shared ArUco code). **Coin = automatic fallback** when no ArUco marker is found. **No-reference method = third option**, in case RODI shoots the test photos without our object. | The card gives all three zones in one photo (fits "1 a 3 fotos"). It measures geometry in a single plane, so one scale factor applies and there is no parallax. It doesn't depend on a stick bottoming out. The stick works on mounted rear wheels, where the card does not. The coin needs nothing printed and is the brief's own hint. Its error, ±0.5–1 mm, is the reason it isn't the primary. |
| 2 | Where the L3 pixel code runs | B: Go + gocv. A: Python. | **Python worker** (`/tread/measure`). Go owns zone assignment, calibration, rounding and status. | `cv2.aruco` and sub-pixel edge fitting are mature in Python. gocv means cgo plus an OpenCV build on Arch, which is a weekend risk. The owner's constraint allows Python as an inference worker. |
| 3 | L2 OCR engine | A: PaddleOCR PP-OCRv4 (Paddle runtime). B: PP-OCR via ONNX/RapidOCR. | **RapidOCR (PP-OCR models on ONNX Runtime), CPU.** A CUDA execution provider is optional. | It avoids PaddlePaddle on Blackwell and on new Python versions. CPU at about 150–300 ms per crop is fast enough, since processing time isn't scored. |
| 4 | Where candidate selection happens | A: in the worker. B: in Go. | The worker returns **raw lines with scores**. **Go** applies the L1 grammar (`tyrecode.Scorer`) and votes. | There is one grammar. L1 and L2 can't drift apart. |
| 5 | Job queue | A: own Postgres table with `SKIP LOCKED`. C: River. | **Own `jobs` table** (`internal/jobs`, ~150 lines, integration-tested). River is the documented upgrade path. | It's one dependency and one migration set fewer. We only need transactional enqueue and retry with backoff. |
| 6 | Upload protocol | C: tus (resumable). A: resumable, unspecified. | **Plain multipart (P0).** Switch to tus only if drops are observed on venue Wi-Fi. | A 60 s 1080p video is about 45 MB. That fits the cloudflared 100 MB cap, and Tailscale has no cap. One less moving part. |
| 7 | Realtime | B: WebSocket. C: SSE. | **SSE** with `Last-Event-ID` replay from the `events` table. | Traffic is one-way. EventSource reconnects by itself, and SSE passes through both tunnels. |
| 8 | Router | A: chi/echo. C: stdlib. | **stdlib `net/http`** with Go 1.22 patterns. | It's enough, and it adds no dependency. |
| 9 | PDF | A: chromedp. B/C: Gotenberg. | **Gotenberg** (optional compose profile), with browser print CSS as the fallback. | Chromium stays out of the Go binary. The customer page and the PDF share one template. |
| 10 | Process topology | C: River workers in the API. B: separate services. | **One Go process** (API + SSE + job runners + SPA) plus one Python worker. Two in-process runners: `cpu-1` (light: L2/L3 photo jobs) and `gpu-1` (heavy: the walk-around video), so a video never delays the tyre results. Only one video job runs at a time; an L2/L3 photo job can overlap it on the worker. | The fewest moving parts on one laptop. The in-process broker means no LISTEN/NOTIFY. |
| 11 | Grading CLI | A: Python `rodi-eval`. B/C: Go `rodi-grade`. | **Go `rodi-grade`**. It calls the worker over HTTP for L2/L3/L5 and runs L1/L4 in-process. It needs no DB and no API. | The owner wants Go wherever possible. Demo and grader share the same code path. Only a thin I/O shell changes if RODI wants a different layout. |
| 12 | HTTPS | A: Caddy `tls internal` / cloudflared. C: Tailscale first. | **Tailscale serve** as primary. **cloudflared** for jury phones. **Hotspot + Caddy `tls internal`** offline (§8). | Tailscale gives a real certificate and survives Wi-Fi client isolation via DERP. |
| 13 | Walk-around protocol | B: enforce clockwise from front-left. A: infer it. C: gyro coverage ring. | **No forced direction.** We suggest "start at the front". Side comes from the vehicle-frame rule (§3). The gyro ring is P1. | RODI's own five videos use four different routes. A receptionist won't follow an arrow reliably. |
| 14 | Tread key spelling | C: `centre_mm`. | **`center_mm`** (plus `inner_mm`, `outer_mm`). | US spelling, the JSON norm. Confirm with RODI (§10). |
| 15 | L4 alignment threshold | A/B: inner−outer > 1.0 mm. C: > 1.5 mm. | **1.5 mm** (ADVICE). The per-axle difference > 2 mm is also ADVICE. | At 1.0 mm, L3 noise (target ±0.5 mm per zone) would trigger false alignment advice. |
| 16 | Hosted VLM | B: core of L5. A: avoid. | **Allowed only behind `RODI_USE_CLOUD=1`**, declared in the README. Uses: L2 low-confidence fallback and L5 proposals. **Never on the L1/L3 graded path.** | Graded output must be reproducible offline. L5 is jury-graded and needs recall. |
| 17 | Damage zone model | C: about 32-value `ZONE_SIDE` enum. B: part + side. | **`part` (23 values) + `side` (LEFT/RIGHT/CENTER/BOTH) + free `position`.** These live in `schemas/zones.json`, shared by Go and TS, with top-view anchors. | GT items like "Portón, a la izquierda del logo" or "Capó, zona central derecha" need a sub-position. The matching rules then stay simple. |
| 18 | Severity vs confidence | C mapped the GT column to `severity`. | **Separate fields.** The GT column "Seguridad" is **annotator certainty** → `confidence`. `severity` (LOW/MEDIUM/HIGH) is impact. | Evidence: jordi's sun-burnt roof is "Alta" and bea #3 is "Baja: puede ser solo el diseño". Those are certainties, not damage sizes. |

## 3. Left/right convention and the dataset finding

**Convention (everywhere: DB, JSON, UI, reports):** LEFT/RIGHT are the **vehicle's own sides as seen from the driver's seat**. On a Spanish car, *izquierda* is the driver's side. JSON carries `"side_convention": "VEHICLE_DRIVER_SEAT"`. Every screen shows "IZQ = lado conductor". The top-view diagram has the front at the top, and x=0 is the vehicle's left.

**Rule for video:** take a side view, upright frame. If the car's front (headlights, front wheel, mirror ahead of the doors) is on **screen-left**, the camera sees the vehicle's **LEFT** side. If it is on screen-right, the camera sees the RIGHT side. The camera is always outside looking in, so this holds for any walk direction. Do **not** trust left/right labels from public datasets (Carparts-seg etc.). Keep only the part *type*.

**Dataset finding:**
- `bea.txt` and `sergi.txt` are **mirrored relative to their PDFs**, and the PDFs are correct in the vehicle frame. Checked at bea 0:25 and sergi 0:08: the front is on screen-left, so the camera sees the vehicle's left side.
- The mirroring is **consistent over the whole sheet**: zones, route and notes. Under the mirrored route, every timestamp lands on the right sector:
  - sergi: left side 0:05–0:10, front 0:13–0:20, right side 0:23–0:27, rear-right corner 0:29–0:31.
  - bea: right-front corner 0:07, left side 0:22–0:27.
- `angel`, `elisenda` and `jordi` agree between `.txt` and `.pdf`.

Other mismatches between the TXT and PDF sheets:
- elisenda txt #3 (centre bumper fold) is folded into the "same blow" in the PDF and isn't listed there.
- sergi txt #2 is absent from the PDF.
- The PDF renames sergi #5 from *estribo* to *bajo de puerta trasera*, and #6 from *aleta delantera* to *puerta delantera, bajo el retrovisor*.

`testdata/l5/*.gt.json` encodes all of this:
- `sides_source`, `side_corrected` and `n_pdf`/`pdf_status`;
- `alt_parts`, so these naming differences don't count as misses;
- `t_ranges_s`;
- `group_id` for elisenda's single incident;
- `gt_confidence`, mapped from Seguridad: Baja 0.2 … Alta 1.0.

We present this mirroring finding to the jury as evidence of rigour.

## 4. Final ranked methods per level

| Level | Primary | Automatic fallback | Manual fallback |
|---|---|---|---|
| **L1** (100) | Go normaliser + tokenizer/regex + ETRTO tables, deterministic, with `warnings[]` and `Scorer` for L2 | The same parser in "tolerant" mode: OCR-confusion repair (`O→0`, `I→1`, `S→5`, `B→8` in digit slots) and field-wise partial results | Masked input `___/__ R__ ___X DOT ____`, decoded live as the receptionist types |
| **L2** (200) | Guided close-up (flash raking 30–45°) → 5 contrast kinds at 0° (±4° opt-in via `RODI_OCR_ROTATIONS`) + tiles → RapidOCR → grammar-scored voting in Go | (a) Polar unwrap for whole-wheel photos we didn't frame. (b) Hosted VLM with JSON schema when the grammar score is below threshold (`RODI_USE_CLOUD=1`), re-validated by the L1 grammar | Grammar-prefilled keypad. Low-confidence fields shown in amber (~5 s) |
| **L3** (300 + tie-break) | Printed ArUco reference: tangent-profile card by default (depth-stick variant), with Saturday bench calibration (gain/bias) | €1 coin-in-groove when no marker is found. Then the no-reference wear-bar/relative-depth estimate, flagged `confidence ≤ 0.3` | Three ±0.1 mm steppers, or one "profundímetro" value (`source: GAUGE`) |
| **L4** (200) | Go rules engine → `rodi.report.v1` → `html/template` (customer page `/r/{token}`) + Gotenberg PDF in RODI's layout | Browser print CSS of the same page | Rules run on manual inputs, so L4 always works |
| **L5** (400) | Keyframes + vehicle-frame sector/side + **AI proposals (PENDING)** + fast confirm UI + RODI-style intake sheet with numbered pins on a top-view diagram | Without AI: keyframe sector strip + "tap to add damage" (≤ 90 s per car) | Tap on the diagram → part/side auto-filled → pick type |
| L5 extra | Check-in vs check-out: match by (part, side) + crop-embedding similarity. Three classes: new, existing, not seen | Side-by-side keyframes per sector for a human decision | — |

## 5. Weekend build order and time budget

Assumption: work runs Sat 09:00 → Sun 10:00 (code freeze), with about 5 h of sleep. That's about 20 h of the owner's productive time, plus agents in parallel. Verify the real schedule.

| When | Hours | Deliverable | Gate |
|---|---|---|---|
| **Fri night (prep)** | 3 | Arch setup (`deploy/arch-setup.md`). Models pre-downloaded. **Print 20 ArUco cards** and laminate 2 depth sticks. Buy €1 coins. HTTPS tested with the demo phone. | The camera opens on the phone over `*.ts.net` |
| Sat 09:00 | 1 | **Ask RODI the §10 questions.** Start the L3 dataset: room tyres × 3 zones × gauge reading (median of 3). | The answers decide the L3 option ranking |
| Sat 10:00 | 2 | L1 merged, `rodi-grade l1` green on `testdata/l1/cases.json` | 100 pts secured |
| Sat 10:00 (parallel) | 3 | Platform: upload → job → SSE → review screen with manual entry for all levels | End-to-end demo with manual data |
| Sat 12:00 | 3 | L3 options A/B/C produce numbers on the bench set | — |
| **Sat 15:00** | 0.5 | **L3 decision**: lowest MAE wins, then fit gain/bias, write `calib/l3.json` | MAE ≤ 0.5 mm, or iterate until 19:00 |
| Sat 15:00 | 3 | L4 rules + customer page + PDF | Report from manual data |
| Sat 18:00 | 3 | L2: RapidOCR + grammar voting, then VLM fallback | Size code ≥ 75% on our sidewall set |
| Sat 21:00 | 4 | L5: keyframes + side/sector + confirm UI + intake sheet. Then proposals (VLM or YOLO) | All 5 sample videos processed and evaluated against GT |
| Sun 01:00–06:00 | — | Sleep (an agent re-runs evals) | — |
| Sun 06:00 | 2 | L3 re-calibration with more data. L5 compare (P1). APK only if everything else is green. | — |
| Sun 08:00 | 2 | README (services, MAE table), demo seed, backup screen recording, rehearsal ×2 | **Freeze 10:00** |

**Cut order if late** (last item cut first): APK → L5 compare → L5 AI proposals → L2 VLM fallback. **Never cut** L3 calibration, the grading CLI or the manual fallbacks.

## 6. System architecture

```
 Phone (mobile web, Vite+React+TS)                         Laptop (Arch, RTX 5070 8 GB)
 ┌────────────────────────────────┐   HTTPS (tailscale serve │ cloudflared │ caddy tls internal)
 │ screens: plate→wheels→sidewall │ ───────────────────────────────┐
 │ ×4→tread ×4→360°→review→deliver│                                 ▼
 │ CaptureProvider: web | native  │        ┌─────────────────────── rodi-api (Go, :8080) ──────────────────────┐
 │ quality gates (blur/clip)      │ ◀─SSE─ │ net/http mux: /api/v1/*  /api/v1/inspections/{id}/events  SPA     │
 │ EventSource, XHR upload        │        │ media.FSStore (data/media/sha[0:2]/sha.ext)                       │
 └────────────────────────────────┘        │ events.Broker (in-proc) ──persist──▶ events table (replay)        │
   (tier 3: same app in Capacitor APK)     │ jobs.Runner cpu-1 ┐   claim (FOR UPDATE SKIP LOCKED)              │
                                           │ jobs.Runner gpu-1 ┘◀────────────────┐                             │
                                           │ tyrecode · tread · report · intake (level packages)               │
                                           └──────┬───────────────────────┬──────┴───────────┬───────────────────┘
                                                  │ pgx v5                │ HTTP multipart   │ HTTP (HTML→PDF)
                                                  ▼                       ▼                  ▼
                                      Postgres 17 (docker :5432)   rodi-worker (Python,   Gotenberg 8
                                      vehicles inspections media   uv, FastAPI :8090)     (docker :3000,
                                      tyres tread_readings damages /ocr/sidewall          optional)
                                      reports jobs events          /tread/measure
                                                                   /damage/detect  stateless, no DB
                                                                   (opt. hosted VLM if RODI_USE_CLOUD=1)

 rodi-grade (Go CLI) ── same level packages ── HTTP ──▶ rodi-worker      (no DB, no API)
```

Process boundaries:
- **rodi-api** is one Go binary. It holds every piece of business logic.
- **rodi-worker** is pixels in, JSON out. It decides nothing: no status, no recommendations, no left/right naming.
- **Postgres** and **Gotenberg** run in Docker. The API and worker run natively, so the worker gets the GPU without nvidia-container-toolkit.

## 7. Data, API, events, jobs, storage

**Data model** (`db/migrations/0001_init.sql`). Enums are `TEXT CHECK`. Full level outputs are kept as JSONB `result` next to the indexed columns.
- `vehicles(plate UNIQUE)`.
- `inspections(kind CHECKIN|CHECKOUT, checkin_id, status CAPTURING|PROCESSING|REVIEW|DONE, public_token)`.
- `media(kind, wheel_pos, zone_hint, sha256, ext, t_ms, parent_media_id, quality JSONB)`.
- `tyres` and `tread_readings`: primary key `(inspection_id, wheel_pos)`, plus `source`.
- `damages(seq, part, side, position, type, confidence, severity, status PENDING|CONFIRMED|REJECTED, source AI|MANUAL, t_start_ms, t_end_ms, overview/crop media, bbox, diag_x/y, group_id, checkin_damage_id)`.
- `reports(kind CUSTOMER|INTAKE|COMPARE, version, data JSONB)`.
- `jobs` (queue).
- `events` (audit trail + SSE replay).

Queries are hand-written pgx for the scaffold. They move to sqlc once the shapes settle.

**REST** (`/api/v1`, JSON). Since 2026-11-29 every route below is implemented and none returns 501 (manual entry, damages, finalize, reports and compare included). Extra routes beyond this list: `PATCH /inspections/{id}`, `GET /inspections`, `POST /inspections/{id}/dismiss`, `GET /reports`, `POST /plate/read`, `POST /report/render`, `GET /public/{token}/report.html|.pdf`, `/l5/*` (no-DB review helpers) and `/calib/*` (staff bench). See `repo/docs/FRONTEND-HANDOFF.md` §6 for the full list.

```
POST  /inspections                       {"plate":"6494 MGP","kind":"CHECKIN"} → 201 Inspection
GET   /inspections/{id}                  aggregate: media, tyres, tread, damages, reports
POST  /inspections/{id}/media            multipart: kind, wheel_pos?, zone_hint?, quality?, file → {media, job_id, url}
GET   /inspections/{id}/events           SSE
POST  /decode/tyre                       {"text":"…","ref_date?":"YYYY-MM-DD"} → rodi.tyre.v1 (sync L1)
PUT   /inspections/{id}/tyres/{pos}      manual/corrected L1/L2 → rodi.tyre.v1
PUT   /inspections/{id}/tread/{pos}      {"inner_mm","center_mm","outer_mm","source"} → rodi.tread.v1
POST  /inspections/{id}/damages          manual damage {part, side, position, type, diag_x, diag_y}
PATCH /inspections/{id}/damages/{did}    {"status":"CONFIRMED"} | edits | {"merge_into":"…"}
POST  /inspections/{id}/finalize         render customer report + intake sheet
GET   /inspections/{id}/report[.pdf]     rodi.report.v1 / PDF
GET   /inspections/{id}/intake[.pdf]     rodi.intake.v1 / PDF
GET   /inspections/{id}/compare          rodi.compare.v1 (CHECKOUT only)
GET   /vehicles/{plate}/inspections      check-out lookup
GET   /public/{token}                    customer page data (SPA route /r/{token})
GET   /blobs/{sha}.{ext}                 media
```

**SSE events.** The wire format is `id: <events.id>` / `event: <type>` / `data: <json>`, with a heartbeat comment every 15 s.

| Event | Data (keys as sent by the code) |
|---|---|
| `media.stored` | the stored media row (`id`, `kind`, `wheel_pos`, `sha256`, `ext`, …) |
| `job.queued` | `{job_id, kind, media_id}` |
| `job.progress` | `{job_id, kind, media_id, progress}` with `progress` 0..1; also `wheel_pos` and `kept: true` when a processed photo did not replace a stored (manual or better) result; the walk-around job adds `stage` (`cues`, `keyframes`, `proposals`, `saving`) as each analysis step starts |
| `job.failed` | `{job_id, kind, media_id, error}`; emitted only when the job gives up for good, never for a superseded job |
| `tyre.decoded` | `rodi.tyre.v1` + `wheel_pos`; from a job also `media_id`, `job_id`. Also emitted by manual `PUT …/tyres/{pos}` |
| `tread.measured` | `rodi.tread.v1` + `wheel_pos`; from a job also `media_id`, `job_id`. Also emitted by manual `PUT …/tread/{pos}` |
| `damage.proposed` | the stored damage object (AI proposal from the walk-around job, or a hand-added `POST …/damages`) |
| `damage.updated` | `{id, patch, damage}` on `PATCH …/damages/{did}`, or `{damage_video}` when the damage video is set or removed |
| `intake.ready` | `{element, job_id, media_id, damages, direction, keyframes}` (`damages` and `keyframes` are counts); emitted by the walk-around job |
| `report.ready` | `{kind, version, html_url}` with `kind` CUSTOMER, INTAKE or COMPARE (finalize emits CUSTOMER and, when frozen, INTAKE; `GET …/compare` emits COMPARE); no `pdf_url` |
| `inspection.status` | declared in `internal/events/events.go`, never emitted |

**Job flow.** The upload inserts the media row and its first job **in one transaction**.

```
SIDEWALL ─▶ l2.sidewall  (light runner cpu-1)  worker /ocr/sidewall → Go grammar vote → tyres row → tyre.decoded
TREAD    ─▶ l3.tread     (light runner cpu-1)  every photo enqueues a job at once (no batching wait); it measures the
                                               newest photos of the wheel (≤ 3, one per zone) and a newer queued job
                                               supersedes it → worker /tread/measure
                                               → calibration → Finalize → tread_readings → tread.measured
WALKAROUND ▶ media.probe (heavy runner gpu-1)  ONE job (runWalkaround in internal/api/pipeline.go): intake analysis
                                               (keyframes, detection, dedup) → damages (PENDING) → damage.proposed … intake.ready
```

There are no separate `l5.frames`, `l5.damage`, `l4.report`, `l5.intake_pdf` or `l5.compare` jobs in the running pipeline (the kinds exist in `internal/jobs` but no handler is registered). Finalize and compare are synchronous HTTP calls: `POST …/finalize` freezes the CUSTOMER report (and the INTAKE sheet) and emits `report.ready`; `GET …/compare` (CHECKOUT only) builds the comparison and emits `report.ready {kind: COMPARE}`.

A job gets 3 attempts in total (2 retries with exponential backoff), then emits `job.failed`. The UI then shows the manual-entry field for that item.

**Storage layout:**
- `data/media/<sha[0:2]>/<sha>.<ext>`: originals, frames, crops and debug overlays, all blobs, with lineage in `media.parent_media_id`.
- `calib/l3.json`: gain, bias, MAE and n per method.
- `out/<level>/`: grading output.
- `../_input/`: RODI data, never inside the repo.

## 8. Deployment, HTTPS, APK

Processes on the laptop:

| Process | How | Port |
|---|---|---|
| Postgres 17 | `make db` (Docker) | 5432 |
| rodi-api | `make api` / `bin/rodi-api` | 8080 |
| rodi-worker | `make worker` (`uv`, add the `--extra ocr --extra gpu` extras) | 8090 |
| Gotenberg | compose profile `pdf` | 3000 |
| Vite (dev only) | `make web-dev` | 5173 |
| TLS front | `tailscale serve` | 443 |

The GPU path is cu128 PyTorch wheels in the `uv` venv. Never use Arch's `python-pytorch-cuda`. Check that `torch.cuda.get_arch_list()` contains `sm_120`. Stay on AC power, with `nvidia-smi -pm 1`. The GPU is never required for L1–L4.

**HTTPS for the camera** (`getUserMedia` needs a secure context):
1. **`tailscale serve --https=443 http://127.0.0.1:5173`** (or `:8080` for the built app) with the phone on the tailnet. It gives a real certificate, survives client isolation, and has no body cap.
2. **`cloudflared tunnel --url http://127.0.0.1:8080`** for jury phones and the QR code to the customer page. It caps requests at 100 MB and needs Internet.
3. **Offline**: `nmcli dev wifi hotspot` + `deploy/Caddyfile.example` (`tls internal`), with Caddy's root CA installed on the Android demo phone.

All three are tested Friday night.

**APK (tier 3, optional).** Capacitor wraps the *same* Vite build. All camera code goes through `CaptureProvider` (`web/src/capture/`), and `NativeCapture` is chosen at runtime when `Capacitor.isNativePlatform()` is true. No screen is forked. The APK adds native torch, full-resolution stills on every engine, camera access without a secure context, and a cleartext/LAN config. Budget 4–6 h. Start no earlier than Saturday evening, and only when L1–L3 and the PWA flow are green. The build steps are in `deploy/arch-setup.md` §5.

## 9. Grading CLI contract

`rodi-grade <l1|l2|l3|l4|l5> --in PATH --out DIR [--ref-date YYYY-MM-DD] [--worker URL] [--jsonl] [--debug]`

- **One JSON per element** at `DIR/<element>.json`, plus `DIR/_summary.json` (`{level, total, ok, failed, failures[], ref_date}`).
- The element ID is the file stem or sub-directory name; for L1 it is `line-NNNN`, or the CSV/JSON `id`. IDs are sanitised to `[A-Za-z0-9._-]`. Clashes get `__2`.
- Exit code 0 when the run completes. A failed element still gets its file, with `"ok": false, "error": "…"`. Exit code 2 on usage or I/O errors.
- **Every numeric key is always present**, with `null` when unknown. Units are in the key names. Depths are rounded to 0.1 mm.
- `--ref-date` fixes the tyre age. `age_years` = completed years from the Monday of the DOT ISO week. 3423 at 2026-11-28 gives 3, which matches the brief.

**Input discovery:**

| Level | One element is | Accepted input |
|---|---|---|
| L1 | one code | `.txt` line, `.csv` row, `.json` item, or a single-code `.txt` file |
| L2 | one tyre | an image, or a sub-directory of images |
| L3 | one tyre | a sub-directory, or flat files grouped by zone suffix (`_inner/_center/_outer`, `_int/_c/_ext`, `_1/_2/_3`) |
| L4 | one vehicle | a `rodi.report-input.v1` file |
| L5 | one video | a video file |

**Schemas** (JSON Schema 2020-12 in `repo/schemas/`, mirrored in Go in `internal/schema`):

| File | Level | Key fields |
|---|---|---|
| `tyre.v1.json` | L1, L2 | `schema, level, element, ok, error, source, raw_text, normalized, tyre_class, width_mm, aspect_pct, construction, zr, rim_in, load_index, load_index_dual, load_kg, load_kg_dual, speed_symbol, speed_kmh, speed_open_ended, dot_raw, dot_week, dot_year, manufactured_on, age_years, age_months, flags[], warnings[], confidence, fields_confidence, candidates[]` (L2) |
| `tread.v1.json` | L3 | `element, images[], inner_mm, center_mm, outer_mm, mean_mm, min_mm, status (ILLEGAL\|CHANGE\|PLAN\|OK), method, reference, confidence, zones[{zone, mm, confidence, image, zone_assigned_by}], warnings[], debug_images[]` |
| `report-input.v1.json` | L4 input | `vehicle`, `wheels{FL..RR: {inner_mm, center_mm, outer_mm} \| {mm} \| tread.v1, tyre?}` |
| `report.v1.json` | L4 | `ref_date, vehicle, wheels{FL,FR,RL,RR: {inner/center/outer/min_mm, status, tread_source, wear_pattern, tyre{size, load_index, speed_symbol, dot, age}}}, axles{front,rear:{status, action, diff_mm}}, overall_status, recommendations[{code, priority, scope, text_es, text_ca, estimate}], summary_es` |
| `intake.v1.json` | L5 | `side_convention, vehicle, video{file, duration_s, fps, width, height}, walk{direction, sectors[]}, damages[{n, part, side, position, zone_label_es, type, description_es, severity, confidence, status, source, t_start_s, t_end_s, evidence{frame_t_s, overview_path, crop_path, bbox}, diagram{x,y}, group_id}], no_damage_parts[], summary_es` |
| `compare.v1.json` | L5 extra | `checkin, checkout, new[], existing[], not_seen[]`; only real check-in damages are matched; proposals rejected at check-in never appear in `existing` or `not_seen` and never move a damage out of `new`. A `new` item of the same part, side and type as a rejected check-in proposal carries the optional `similar_rejected: {checkin_n, part, type}` (closest on the diagram if several), shown as "Parecido a una propuesta descartada en la entrada" |
| `zones.json` | shared | 23 parts with `label_es` and top-view anchors per side, plus damage types |

**Example L1** (also the first case of `testdata/l1/cases.json`): `205/55 R16 91V DOT XXXX XXXX 3423` decodes to:
- `width_mm` 205, `aspect_pct` 55, `construction` "R", `rim_in` 16;
- `load_index` 91, `load_kg` 615;
- `speed_symbol` "V", `speed_kmh` 240;
- `dot_week` 34, `dot_year` 2023, `manufactured_on` "2023-08-21", `age_years` 3.

**Traffic light** (from `min_mm`): `<1.6` ILLEGAL · `[1.6, 3.0)` CHANGE · `[3.0, 4.0]` PLAN · `>4.0` OK.

## 10. Questions for RODI (Saturday 09:00, in this order)

1. **Private L3 test photos.** Who takes them, and when?
   - Can our protocol and reference object (printed card / coin / stick) be in the photo?
   - Will we shoot them ourselves on their tyres, or receive fixed images?
   - Loose tyres or mounted? How many photos per tyre?
   - *This decides the L3 ranking.*
2. **How the L3 ground truth is measured.**
   - Which groove is "interior / centre / exterior" on a loose tyre?
   - Is it one gauge reading per zone, or a min/mean?
   - Is the score the mean absolute error over all zones, or per tyre?
   - Rounding?
3. **Grading-script I/O.**
   - The exact input layout: folder per tyre? file naming? zone order?
   - Expected JSON key names and the file per element (per image or per tyre)?
   - Can they share one expected JSON example?
   - Will it run on our laptop (with our worker running) or on their machine?
4. **L1 input.** One code per line or per file? Is the full DOT (`DOT XXXX XXXX 3423`) included? For **age**, do they expect completed years at grading date, or the year difference ("2023 → 3 anys")?
5. **L2 photos.** Close-ups or whole wheels? Mounted? Is the DOT always on the photographed side? Which fields are scored: size only, or also load/speed/DOT?
6. **Side convention.** Confirm left/right = the vehicle's, from the driver's seat. Tell them about the bea/sergi `.txt` mirroring, and ask which sheet the jury uses.
7. Confirm that "Seguridad" in the sheets means annotator certainty, not damage severity.
8. Is there a car available for a live walk-around, and a second (check-out) video of the same car for the "compare" extra?
9. May RODI images be sent to a hosted AI API (declared in the README), given "no publiqueu ni reutilitzeu les dades"?
10. **(Organisers)** Is code prepared before the event allowed (this scaffold)? What are the exact submission deadline and the format of the repository delivery?

## 11. Risks register

| # | Risk | Likelihood | Impact | Mitigation / fallback | Trigger |
|---|---|---|---|---|---|
| R1 | Private L3 photos are taken without our reference object | Medium | L3 primary unusable (−300, tie-break) | Ask first (Q1). Ship option C (no-reference, flagged low confidence). Hand printed cards to RODI. | Q1 answer |
| R2 | L3 MAE > 0.5 mm on the bench | Medium | Partial L3 score | Bias/gain calibration. Two photos per tyre with max-per-groove (avoids TWI). Switch method at the 15:00 gate. | Sat 15:00 bench |
| R3 | A wear bar or a stone under the tangent line reads as ~1.6 mm | Medium | One zone wrong by 2+ mm | Two tangents. Outlier check against neighbouring grooves. UI hint "evita el ▲TWI". | Zone < 0.6 × neighbours |
| R4 | Grader input layout differs from ours | Medium | L1–L3 scored 0 despite working code | Thin I/O shell in `internal/grade`. Ask Q3. Several layouts accepted already. | Q3 answer |
| R5 | OCR fails on worn or dirty sidewalls; DOT on the inner face | High | L2 fields missing | Grammar voting + VLM fallback + keypad. Mark "DOT no accesible". | Grammar score < threshold |
| R6 | No camera, because there's no HTTPS on the venue network | Medium | No live demo | Three HTTPS paths tested Friday. Upload tier 2. Recorded backup video. | Friday test |
| R7 | Venue Wi-Fi blocks phone↔laptop or the Internet | Medium | Demo or VLM dead | Tailscale DERP, laptop hotspot. The VLM is optional, never on graded paths. | — |
| R8 | L5 false positives embarrass us (reflections, water on white paint) | High | Usefulness score | Never auto-confirm. Persistence across ≥ 2 frames. Show precision and recall against GT honestly. | Eval |
| R9 | Left/right errors in L5 | Medium | Wrong intake sheet | Vehicle-frame rule, HMM smoothing over views, glyph on every screen, GT with corrected sides. | Side accuracy < 90% on samples |
| R10 | Blackwell/CUDA wheel trouble | Medium | No local GPU models | GPU optional. OCR on CPU via ONNX. VLM for L5. | Friday `torch` check |
| R11 | The scope eats the time (APK, compare) | High | Unfinished core | Cut order in §5. APK last. | Sat 21:00 status |
| R12 | Publishing RODI data | Low | Disqualification / trust | Inputs outside the repo. `.gitignore` for videos. `testdata/l5` flagged private. | Before any push |
| R13 | Pre-event code not allowed | Low–Medium | Rules issue | Ask organisers (Q10). Keep the scaffold generic and disclose it. | Q10 answer |
| R14 | Laptop GPU throttles on battery during the demo | Medium | Slow demo | AC power. `RODI_REPLAY` cached results (L5 package). | — |
