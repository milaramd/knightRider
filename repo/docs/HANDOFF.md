# knightRider / Rodi Vision — full hand-off (Sat 2026-11-28, ~20:30)

Everything produced in this session, for continuing on Marcel's Arch laptop (by hand or with a Claude Code session).

**Start here:**
- **Backend / overall:** this file → `repo/README.md` → `repo/docs/INTEGRATION.md` §6 (prioritized TODO).
- **Frontend:** `repo/docs/FRONTEND-HANDOFF.md`. Marcel is building the frontend himself; agents did not touch his screens.
- **Challenge itself:** `docs/00-context.md`. The source brief is `_input/brief.pdf` (Catalan).

## 1. Folder map
```
knightRider/
  HANDOFF.md            ← this file
  PROGRESS.md           status snapshot (superseded by this file + INTEGRATION.md)
  FRONTEND-HANDOFF.md   same as repo/docs/FRONTEND-HANDOFF.md (pre-integration copy; prefer the repo one)
  _input/               RODI material — PRIVATE, never publish ("no publiqueu ni reutilitzeu les dades")
    brief.pdf/.txt
    videos-360/*.mp4    5 walk-around videos
    videos-360/*.txt    ground-truth damage sheets ("ficha de entrada")
    videos-360/*.pdf    RODI's example customer reports
  repo/                 ★ THE PROJECT — git repo, 8 commits (scaffold, L1, L4, L3, L5, L2, docs×2)
  docs/
    00-context.md       challenge summary + constraints
    01-ideation/        A classical CV · B ML/GPU · C product/platform
    02-unified/         ARCHITECTURE.md (binding decisions, API, risks, RODI questions) · LEVEL-BRIEFS.md
    03-levels/L1..L5/   A.md B.md C.md (3 options each) · REVIEW.md (decision + measured numbers) · merged.patch
    04-integration/     INTEGRATION.md (merge log, test results, prioritized TODO)
  work/                 every agent's working copy: Lx-A/B/C (options), Lx-REVIEW (merged per level),
                        *-data (synthetic test sets, cached OCR, sim renders), L1-XTEST (decoder cross-test)
  integ/merge_level.sh  the integrator's merge script
```
`work/` is history and evidence. You don't need it to run anything; `repo/` is self-contained.

## 2. How this was built (process)
1. **3 ideation agents** with different lenses: classical CV on CPU, ML on the RTX 5070, product/UX/platform. Each ranked methods per level.
2. **Unifier.** Merged the three into ARCHITECTURE.md, resolved the conflicts, and scaffolded a compiling repo.
3. **Per level, 3 option agents.** Each built a different solution in its own copy, with measured results.
4. **Per level, 1 reviewer.** Re-ran all three options on the same inputs and merged the best into a hybrid.
5. **Integrator.** Applied the 5 reviewed patches into `repo/`, one commit per level, testing after each.
6. Two agents were interrupted by a usage limit at ~18:00 and resumed at 20:00. No work was lost.

## 3. Owner decisions (binding)
- **Backend:** Go wherever possible. Python only as a stateless inference worker (no DB, no business logic).
- **Frontend:** TypeScript (Vite + React).
- **DB:** Postgres 17 in Docker. SQLite could handle the load (~11k rows/day at 200 cars); Postgres was chosen for JSONB, the job queue (SKIP LOCKED), concurrent writers and multi-site later.
- **Capture, most → least important:** (1) mobile web taking photos/videos, (2) uploading existing photos/videos, (3) optional Android APK via Capacitor wrapping the same TS app.
- **GPU:** the RTX 5070 Laptop (8 GB, Blackwell sm_120, needs CUDA ≥ 12.8 / cu128 wheels) is optional. Nothing graded depends on it.
- **Frontend ownership:** Marcel. No frontend agent was run after 17:53.

## 4. Key technical rulings
- **Process layout:** one Go binary (`cmd/rodi-api`) for REST + SSE + uploads + job queue, also serving the built web app. A Python worker on its own port. Postgres. Gotenberg is optional for PDFs (L4 falls back to local Chrome; the L5 sheet does not yet).
- **Grading CLI:** `rodi-grade l1|l2|l3|l4|l5 --in --out [--ref-date] [--age-mode] [--calib]`.
  - Writes one JSON per element plus `_summary.json`; every numeric key is always present (null if unknown); exits 0 even if an element fails.
  - It runs no hosted AI on the L1/L3 graded paths.
- **Left/right is the vehicle's own sides, from the driver's seat.** Video rule: front of the car on screen-left ⇒ you're seeing its LEFT side.
  - **`bea.txt` and `sergi.txt` are mirrored** compared with their PDFs; 3 agents checked this independently on frames.
  - `repo/testdata/l5/*.gt.json` uses the corrected sides from the PDFs.
- "Seguridad" in RODI's sheets = annotator certainty, not damage severity. It is stored as `confidence`.
- **Honesty rules:**
  - AI never auto-confirms damage: proposals are PENDING until a receptionist taps "Confirmado".
  - Every value carries `source` and `confidence`; low confidence shows amber.
  - Methods return null, never a guessed number, when unsure.
  - Manual entry is a first-class path (the brief allows it).
- **AI model ID:** `claude-sonnet-5-5` (`RODI_VLM_MODEL`). Hosted AI calls only with `RODI_USE_CLOUD=1` + `ANTHROPIC_API_KEY`. `RODI_VLM_RECORD` / `RODI_REPLAY` record and replay answers for an offline demo.

## 5. Per-level result (all in repo; details in docs/03-levels/Lx/REVIEW.md)
| Level | What's merged | Measured (where) | Real-world status |
|---|---|---|---|
| L1 code (100) | B's tokenizer parser + C's candidate search for L2; `--age-mode completed\|calendar` | 100% on 154 cases; 99.4% in-model OCR noise; 8 µs/decode (synthetic test sets) | Ready. Ask RODI how age is counted. |
| L2 sidewall (200) | A's OCR ensemble (11 views: 5 contrast kinds at 0° + 6 tiles; the vote weights each kind as the old 3 angles) + B's wheel unwrap + C's VLM fallback (gated), all checked by L1's grammar; `rodi-l2bench` | 86% all-fields exact vs 70% best single option; 2 confident-wrong DOTs on hard images (66 **synthetic** tyres) | No real photos yet. Run `make l2-bench` on venue tyres. |
| L3 tread (300 + tie-break) | Router → depth stick / €1 coin / ArUco card; Go zones + calibration; `rodi-l3-calib` picks the method order; no-reference path OFF (returns null) | Stick 0.16 mm MAE (0.21 degraded), coin 0.19 (0.35), card 0.29 (0.52) (**synthetic**); 0 false numbers on 226 real coin-less frames | **Needs the real bench**: tyres + depth gauge → calibrate. Printables in `repo/assets/l3/`. |
| L4 report (200) | A's rule engine (20 codes) + RODI-style PDF + B's React page `/r/{token}` + QR + C's months estimate and guarded rephrase (off by default) | 25/25 exact on test inputs | Works on manual or measured data. |
| L5 360° (400) | C's side engine + A's VLM proposer (PENDING) + optional B YOLO; review UI with pins; RODI-style intake sheet; compare | Side accuracy 0.83, 0 L/R flips on the 5 RODI videos | Damage recall measured 2026-11-29 with the parts model + hack-26 ColCar boxes: recall 0.24, precision 0.24, side correct 0.80 (`repo/README.md`). CarDD licence is gated; ask before training. |

## 6. Questions for RODI (ask first)
ARCHITECTURE.md §10 has the full list; the top four:
1. **L3 test photos:** will the private L3 photos contain our reference object (stick/coin/card)? Loose or mounted tyres? Which groove counts as "centre"? This decides whether L3 can score at all.
2. **Grading input:** the exact input layout for the grading script, and one expected-JSON example.
3. **L1 age:** completed years, or year difference?
4. **L2 photos and AI:** close-ups or whole wheels? May images go to a hosted AI API?

## 7. ⚠️ Timeline check
ARCHITECTURE §5 and INTEGRATION §6 were written assuming Friday-night prep and a Saturday 09:00 start. RODI's files are dated 27/11, so the event is likely already underway. Re-plan from INTEGRATION.md §6: P0 ≈ 11 h, P1 ≈ 18–21 h, P2 ≈ 17–22 h, which is more than is left.
- **Cut order:** APK → L5 compare → L5 AI proposals → L2 VLM fallback.
- **Never cut:** L3 calibration, the grading CLI, the manual fallbacks.

## 8. Biggest open backend gaps (INTEGRATION §5–6)
- Resolved since this was written: the upload jobs (`l2.sidewall`, `l3.tread`, the walk-around job) run via `internal/api/pipeline.go`, and `PUT /tyres/{pos}`, `PUT /tread/{pos}`, `POST/PATCH /damages`, `GET /compare` and `GET /vehicles/{plate}/inspections` are implemented. The `/l5/*` demo routes still work without a DB.
- The intake PDF needs Gotenberg: there is no Chrome fallback yet (0.5 h).
- The Deliver screen calls `api.finalize(id, intake?)`: finalize builds the intake sheet from the stored damage review, and Deliver sends the device draft only when it holds unsynced edits (`draftToSend`, `web/src/l5/sync.ts`).
- `rodi-grade l5` writes sidecar JSONs into `--out`; move them to `--out/debug` before grading (0.3 h).

## 9. Run it (Arch)
```bash
cd ~/prj/knightRider/repo
cat deploy/arch-setup.md                      # nvidia-open, uv, tailscale serve, etc.
docker compose -f deploy/docker-compose.yml up -d   # postgres 17 (+ gotenberg if enabled)
(cd web && npm ci) && (cd worker && uv sync --extra dev --extra ocr --extra sim)   # gpu extra optional
make dev                                      # api :8080 + worker + vite :5173 (see Makefile)
go test ./... && (cd worker && uv run pytest -q) && (cd web && npm run build)
./bin/rodi-grade l1 --in testdata/l1 --out out/l1     # or: go run ./cmd/rodi-grade ...
```
- The phone camera needs HTTPS: `tailscale serve --bg 5173`, then open `https://<laptop>.<tailnet>.ts.net`.
- `repo/README.md` lists every env var and the services and licences used (the Anthropic API is optional; also RapidOCR, OpenCV, optional Ultralytics (AGPL) and DINOv2, Gotenberg or Chrome).

## 10. Not in the zip
- `node_modules` and `.venv`: platform-specific; rebuild with `npm ci` / `uv sync`.
- Model weights: downloaded on first use. RapidOCR ships its models inside the wheel.
