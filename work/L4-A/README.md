# Rodi Vision

HackEPS 2026 — RODI Motor Services challenge. A receptionist captures the 4 tyres and one 360° walk-around with a phone in under 3 minutes. The app reads the tyre code (L1/L2), measures tread depth (L3), writes the customer report (L4) and the shop intake sheet with located damage (L5).

Architecture and decisions: `../docs/02-unified/ARCHITECTURE.md` · Work packages: `../docs/02-unified/LEVEL-BRIEFS.md`.

> **RODI data is not in this repo and must not be published.** The sample videos and report PDFs live in `../_input/` (outside the repo). `testdata/l5/*.gt.json` is derived from RODI's sheets. It is for local evaluation only: keep the repo private, or delete `testdata/l5/` before publishing anything.

## Layout

```
cmd/rodi-api/        Go: REST + SSE + SPA + uploads + in-process job runners (one binary)
cmd/rodi-grade/      Go: correction script, one JSON per element (no DB, no API)
internal/schema      Go mirror of schemas/*.json + enums + zone catalogue
internal/tyrecode    L1 decoder, L2 sidewall reader (grammar shared)
internal/tread       L3 measurer, zone assignment, calibration, traffic light
internal/report      L4 rules engine + renderer (HTML / Gotenberg PDF)
internal/intake      L5 analyzer, compare, GT loader/evaluation
internal/{store,jobs,events,media,infer,api,grade}   platform
schemas/             JSON Schemas of every output (grading contract) + zones.json
db/migrations/       Postgres schema (applied at API start)
worker/              Python inference worker (FastAPI, uv). Stateless, never touches the DB
web/                 Vite + React + TS mobile web app (CaptureProvider: web | native)
deploy/              docker-compose (Postgres 17, optional Gotenberg), Caddyfile, arch-setup.md
testdata/            l1/cases.json (expected decodes), l5/*.gt.json (corrected ground truth)
```

## Run

Requirements: Go ≥ 1.24, Node ≥ 20.19, Docker, `uv`. On Arch, see `deploy/arch-setup.md`.

```bash
make db                      # Postgres 17 on 127.0.0.1:5432 (rodi/rodi)
make worker                  # inference worker on :8090  (EXTRAS="--extra ocr --extra gpu" for models)
make dev                     # rodi-api :8080 + vite :5173
tailscale serve --bg --https=443 http://127.0.0.1:5173   # phone opens https://<laptop>.<tailnet>.ts.net
```

To run without Postgres (health, SPA and L1 decode only): `RODI_NO_DB=1 go run ./cmd/rodi-api`.

Production-style: `make build` builds `web/dist` plus `bin/rodi-api` and `bin/rodi-grade`. Then run `RODI_STATIC=web/dist bin/rodi-api`.

## Correction script (graded L1–L3; L4/L5 provided too)

```bash
make worker &                                   # L2/L3/L5 call the worker; L1/L4 are pure Go
go run ./cmd/rodi-grade l1 --in codes.txt --out out/l1 --ref-date 2026-11-28
go run ./cmd/rodi-grade l2 --in sidewall_photos/ --out out/l2
go run ./cmd/rodi-grade l3 --in tread_photos/ --out out/l3
go run ./cmd/rodi-grade l4 --in vehicles/ --out out/l4
go run ./cmd/rodi-grade l5 --in ../_input/videos-360 --out out/l5
```

Input layout:

| Level | One element is | Accepted input |
|---|---|---|
| L1 | one code | `.txt` (one per line, `#` comments), `.csv` (`id,text`), `.json` (array of strings or `{id,text}`), or a directory of these |
| L2 | one tyre | each image in `--in`, or each sub-directory (all its images = one tyre, e.g. size + DOT close-up) |
| L3 | one tyre (1–3 photos) | each sub-directory, or flat files grouped by suffix `<id>_inner/_center/_outer` (also `_int/_c/_ext`, `_1/_2/_3`) |
| L4 | one vehicle | `rodi.report-input.v1` JSON files |
| L5 | one video | `.mp4/.mov/.webm` files |

Output:
- `--out/<element>.json` per element, validated by `schemas/<level>.v1.json`.
- `--out/_summary.json` for the whole run.

Behaviour:
- A failed element still gets its file, with `"ok": false, "error": "..."`. Every numeric key is present (`null` when unknown).
- The exit code is 0 when the run completes and 2 on usage errors.
- `--ref-date` fixes the tyre age so the output is reproducible.

## Services used (declared as required by the FAQ)

| Service | Where | Required? |
|---|---|---|
| PostgreSQL 17 (Docker) | API persistence, job queue | yes for the app; not for `rodi-grade` |
| Gotenberg 8 (Docker, Chromium) | HTML → PDF of reports | optional; browser print otherwise |
| RapidOCR (PP-OCR models on ONNX Runtime), OpenCV | L2 OCR, L3 measurement — local, CPU | yes for L2/L3 |
| PyTorch + Ultralytics YOLO (local, RTX 5070 optional) | L5 damage/part detection | optional |
| Hosted VLM API (Anthropic Claude) | L2 low-confidence fallback, L5 damage proposals | optional, only with `RODI_USE_CLOUD=1` + `ANTHROPIC_API_KEY` |
| Tailscale serve / cloudflared | HTTPS for the phone camera | demo only |

Update this table when a level package merges a new model or API.

## Conventions

- **Left/right** means the vehicle's own sides, as seen from the driver's seat (`side_convention: VEHICLE_DRIVER_SEAT`). RODI's sample `bea.txt` and `sergi.txt` are mirrored relative to their PDFs. `testdata/l5` uses the PDF (vehicle) frame.
- **AI never confirms.** Every machine-proposed damage is `PENDING` ("Pendiente de verificar") until a human taps Confirmar.
- **Traffic light** (from `min_mm`): `<1.6` ILLEGAL · `[1.6,3.0)` CHANGE · `[3.0,4.0]` PLAN · `>4.0` OK.

## Tests

```bash
make test                                                         # go vet + go test + tsc (+ worker pytest)
RODI_TEST_DATABASE_URL=postgres://rodi:rodi@127.0.0.1:5432/rodi go test ./internal/jobs   # queue integration
```
