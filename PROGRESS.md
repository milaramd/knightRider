# Rodi Vision — progress snapshot (Sat 2026-11-28 17:10)

Hand-off for continuing on the Arch laptop (you or a Claude Code session there). Read this first, then `docs/02-unified/ARCHITECTURE.md`.

## Folder map
```
rodi/
  PROGRESS.md                 ← this file
  _input/                     RODI material (private, never commit to a public repo)
    brief.pdf / brief.txt     challenge deck (Catalan)
    videos-360/*.mp4|.txt|.pdf  5 walk-around videos + GT sheets + example reports
  docs/
    00-context.md             challenge summary + constraints (start here)
    01-ideation/              A classical CV · B ML/GPU · C product/platform
    02-unified/ARCHITECTURE.md  binding decisions, API, schemas, build order, RODI questions, risks
    02-unified/LEVEL-BRIEFS.md  work package per level, 3 option directions each
    03-levels/AGENT-RULES.md, REVIEWER-RULES.md
    03-levels/L1..L5/{A,B,C}.md  option write-ups (+ REVIEW.md, merged.patch when done)
  repo/                       canonical scaffold (compiles, all levels still stubs)
  work/Lx-{A,B,C}/            each option's full working copy of the repo (code lives here until merged)
```

## Pipeline status
| Phase | Status |
|---|---|
| 3 ideation agents | ✅ done |
| Unifier + base scaffold | ✅ done |
| 15 level options (3 per level) | ✅ all done — write-ups in docs/03-levels/Lx/{A,B,C}.md |
| L1 review | ✅ merged in work/L1-REVIEW — 100% on 154 cases, 8 µs/decode, age-mode flag |
| L4 review | ✅ merged in work/L4-REVIEW — A's engine + B's mobile page/QR + A's RODI-style PDF + C's estimate; 25/25 in rodi-grade |
| L5 review | ✅ merged in work/L5-REVIEW — C side engine (0.83, 0 L/R swaps) + VLM proposer (PENDING) + optional YOLO; real recall unmeasured |
| L2 review | ⏳ running (builds on merged L1) |
| L3 review | ⏳ running (stick / coin / card behind the router) |
| Final integrator (apply 5 patches into repo/) | not started |

## Key decisions (from ARCHITECTURE.md)
- **One Go binary** (`cmd/rodi-api`): REST + SSE + uploads + job queue (own Postgres table, `SKIP LOCKED`; River is the upgrade path) + serves the built React app.
- **Python worker** (`worker/`, uv, FastAPI): stateless, images in → JSON out. No DB, no business logic.
- **Postgres 17** in Docker. Honest note: SQLite would handle the load (~11k rows/day at 200 cars); Postgres is chosen for JSONB, the queue, LISTEN/NOTIFY, concurrent writers and multi-site later.
- **Frontend**: Vite + React + TS, embedded in the Go binary. `CaptureProvider` (web | native) so the optional Capacitor APK reuses 100% of the UI.
- **Capture ranking**: (1) mobile web camera photo/video, (2) upload of existing files, (3) optional Android APK (Capacitor), built only after L1–L3 and the web flow work.
- **HTTPS for the camera**: `tailscale serve` → `cloudflared` (for the jury's phones) → laptop hotspot + Caddy local CA.
- **Grading CLI** `rodi-grade l1|l2|l3|l4|l5 --in --out --ref-date`: one JSON per element + `_summary.json`, every numeric key always present (`null` if unknown), exit 0 even if an element fails.
- **Left/right = the vehicle's own sides, from the driver's seat.** Video rule: front of the car on screen-left ⇒ you're looking at its LEFT side. **`bea.txt` and `sergi.txt` are mirrored** vs their PDFs (checked on frames by 3 independent agents); `repo/testdata/l5/*.gt.json` uses the corrected (PDF) sides.
- "Seguridad" in RODI's sheets = annotator certainty, not damage severity → stored as `confidence`.
- AI never auto-confirms damage: everything AI-proposed is `PENDING` until the receptionist taps "Confirmado".

## Per-level methods (primary → fallback → manual)
- **L1 (100)**: Go normaliser + parser + ETRTO load/speed tables → tolerant OCR-repair mode → masked keypad.
- **L2 (200)**: guided close-up with flash at 30–45° → contrast variants × rotations → RapidOCR (ONNX, CPU) → Go votes using the L1 grammar → polar unwrap for whole-wheel photos / hosted VLM if the grammar score is low → prefilled keypad.
- **L3 (300 + tie-break)**: printed ArUco tangent-profile card (or depth stick) + gain/bias calibration from gauge readings → €1 coin in the groove → no-reference estimate flagged `confidence ≤ 0.3` → steppers / manual gauge value. **Monocular depth and LiDAR rejected for ±0.5 mm.**
- **L4 (200)**: Go rule engine with stable rule codes → RODI-style HTML + Gotenberg PDF + mobile page `/r/{token}` + QR. An LLM may only rephrase sentences, and a post-filter rejects any new number or claim.
- **L5 (400)**: keyframes + side/sector in the vehicle frame + AI proposals (VLM or local YOLO) + fast confirm UI + intake sheet with numbered pins on a top-view car. Extra: check-in vs check-out compare.

## Results so far (measured on this box; no real tyre photos, no GPU, no API key here)
- **L1-A (regex)**: 20/20 repo cases, 46/46 own hard cases (ZR, LT/C, 104/102, XL, 3-digit DOT…); 97.7% of single-character OCR-swap variants still decode correctly.
- **L1-B (tokenizer)**: 20/20 + 48/48 adversarial; 99.7% on in-model noise (optimistic by design: the generator and the repair tables share the same confusion model); 28 µs per decode. Digit↔digit swaps that still form a valid code (205/55 → 205/65) can't be caught by L1 → L2 must vote across several OCR readings.
- **L4-A (RODI clone)**: 20 rule codes, 28 tests, layout copied from RODI's PDFs (Fira Sans), PDFs rendered through local Chrome; Gotenberg tested only against a mock.
- **L4-B (mobile page)**: 20 rule codes, public token endpoint (128-bit, same 404 for every bad token), React page + home-made QR (decodes 5/5), screenshots in `docs/03-levels/L4/B-shots/`.
- **L4-C (constrained language)**: es/ca templates; the post-filter rejected 42/42 adversarial LLM rewrites and accepted 6/6 faithful ones; months-to-change is a labelled estimate built on assumed constants.
- **L5-A (VLM-first)**: real keyframe + side runs on all 5 videos (24–57 keyframes, 2.6–5.8 CPU-s per video); the side rule matched the corrected GT on every checked frame; with a GT-oracle mock VLM: recall 0.93, precision 1.00 (this tests the plumbing, not the model). **Real VLM accuracy not measured yet.**
  - ⚠️ Its default model id is `claude-sonnet-4-5` → change it to **`claude-sonnet-5-5`** (or `claude-opus-5-5`) via `RODI_VLM_MODEL`.

## Do next on the laptop
1. **Check the real event timeline.** ARCHITECTURE §5 assumes Fri-night prep → Sat 09:00 start → Sun 10:00 freeze. RODI's files are dated 27/11, so the event may already be running; shift the plan accordingly.
2. Unzip, then follow `repo/deploy/arch-setup.md`:
   - `nvidia-open` driver; uv venv with PyTorch cu128 wheels (not Arch's `python-pytorch-cuda`)
   - `docker compose -f repo/deploy/docker-compose.yml up -d`
   - `cd repo && make dev`
   - `cd repo/web && npm ci`
   - `cd repo/worker && uv sync`
3. **Ask RODI ARCHITECTURE §10 Q1–Q3 first:**
   - Q1: Will the private L3 test photos contain our reference object?
   - Q2: How is the L3 ground truth measured?
   - Q3: What is the exact input layout of the grading script?

   These answers decide the L3 ranking and whether `rodi-grade` scores at all.
4. Print the ArUco cards (the generator comes with L3-A), get €1 coins, and build the L3 bench set: room tyres × 3 zones × gauge reading (median of 3).
5. Until the integrator runs, the latest code per level is in `work/Lx-*`. The merged result per level will be in `work/Lx-REVIEW` with `docs/03-levels/Lx/merged.patch`.
6. **Cut order if late:** APK → L5 compare → L5 AI proposals → L2 VLM fallback. **Never cut** L3 calibration, the grading CLI or the manual fallbacks.

## Rebuild deps (excluded from zips)
`cd repo/web && npm ci` · `cd repo/worker && uv sync` (add `--extra gpu` etc. per pyproject) · Go deps via `go mod download`.
