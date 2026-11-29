# Integration of L1–L5 into `repo/` (2026-11-28)

Canonical repo: `/home/claude/rodi/repo`, which is now a git repo on branch `main`. Each level is one commit, so the history can be reviewed step by step:

```
92c0614  integration: README, FRONTEND-HANDOFF, docs
bb45993  L2: sidewall OCR (A ensemble + B unwrap + C gated VLM), judged by the L1 grammar
f37d18b  L5: 360 video intake; finalize also freezes the INTAKE sheet next to the L4 report
6ba257a  L3: tread depth (router + stick/coin/card), zones/calibration, rodi-l3-calib
b75b024  L4: customer report (A rules/document, B page/QR/finalize, C estimate/rephrase)
72aba08  L1: tyre code decoder (B parser + C candidate search), age modes, L1 discovery
dad3020  scaffold   (tag: scaffold)
```

## 1. Method

**Merge script:** `/home/claude/rodi/integ/merge_level.sh <L> [base]`. For every file in a level's `merged.patch` it does a 3-way merge:
- **base:** the commit the reviewer diffed against. That is `scaffold` for L1/L3/L4/L5. For L2 it is `f37d18b`, because the L2 reviewer rebased onto HEAD.
- **theirs:** base + `patch -p0`. Binaries are copied from `work/<L>-REVIEW`.
- **ours:** the current repo.
- The merge itself is `git merge-file`.

**Patch check:** the script also compares each patched file with `work/<L>-REVIEW`. No file differed for any level, so the patches and the reviewed trees agree.

**L4 fonts:** the three `.woff2` files were copied from `work/L4-REVIEW/internal/report/assets/fonts/`, as the review asked.

**Ignore rules:** `.gitignore` was extended before the scaffold commit. It now covers `node_modules/`, `.venv/`, `dist/`, `bin/`, `out/`, `data/media/`, `*.mp4|mov|webm`, and model weights (`*.pt|pth|onnx|safetensors|ckpt|engine`, `models/`, `runs/`). It also covers `calib-data/`.
- Nothing tracked is ignored, and no tracked file is media or weights.
- The tracked tree is 3.5 MB.

**Permissions:** no read-only files or directories exist in the working tree. The git object store is 0444 by git's design.

**Postgres:** I created a dedicated `rodi_integ` role and database on the local PG16 cluster. The L4 reviewer's `rodi_l4review` was left untouched. The cluster went down once while I was rate-limited and was restarted with `pg_ctlcluster 16 main start`.

**DB tests:** run with `RODI_TEST_DATABASE_URL=postgres://rodi_integ:rodi_integ@127.0.0.1:5432/rodi_integ?sslmode=disable go test -p 1 ./...`. That runs the jobs, store and api integration tests unskipped.

## 2. Conflicts and how they were resolved

| Step | File | Conflict / issue | Resolution |
|---|---|---|---|
| L1 | – | none (`grade.go`, `rodi-grade` applied cleanly) | – |
| L4 | `cmd/rodi-grade/main.go`, `internal/grade/grade.go` | auto-merged with L1's hunks | checked by hand: L1's `--age-mode` and L4's renderer are both present |
| L3 | `cmd/rodi-grade/main.go` | L1 `--age-mode` + `NewDecoderWithAge` vs L3 `--calib`, `--l3-fill-missing` and measurer | kept all flags; the L3 measurer uses L1's age-aware decoder (L3's `NewDecoder()` line dropped). The usage line now lists the L3 flags and `RODI_L4_RENDER` |
| L5 | `Makefile` | `.PHONY` lists of L3 and L5 | union. Also added `rodi-l5` (and later `rodi-l2bench`) to `make build`, and widened the `make help` column |
| L5 | `worker/pyproject.toml` | `gpu` extra: L3 added `transformers`, L5 added `lap` | both kept |
| L5 | `worker/uv.lock` | both re-locked | took HEAD's lock and ran `uv lock` (+`lap` 0.5.14 only) |
| L5 | `internal/api/server.go` | auto-merged (`s.registerL5(mux)`) | – |
| L5 | `internal/infer/client.go` | auto-merged (L3 tread fields + L5 cues/embed fields) | – |
| L5 | worker `pytest` | `train/test_prepare.py` failed to import: `train/train.py` shadows the `train` package under pytest's default `prepend` import mode | added `[tool.pytest.ini_options]` with `testpaths=["tests","train"]`, `pythonpath=["."]` and `--import-mode=importlib` |
| L5 | **L4 `TODO(L5)` in finalize** | finalize only produced the CUSTOMER report | **implemented** (see §3) |
| L5 | `internal/api/server.go` | scaffold stubs `GET …/intake` and `…/intake.pdf` (501) clashed with the new real routes (mux panic) | removed those two stubs |
| L2 | – | none: the patch was rebuilt on `f37d18b`. `internal/vlm` is byte-identical between L2-REVIEW and L5's copy, so L5 compiles against L2's version unchanged | – |

## 3. Integration code written by me (L4 × L5)

**`POST /api/v1/inspections/{id}/finalize`** (`internal/api/finalize_intake.go`, plus small edits in `report.go`) now accepts an optional body `{"intake": <rodi.intake.v1>}`. It freezes an INTAKE version next to the CUSTOMER report. The intake source is chosen in this order:
1. the reviewed intake in the body (only sent when the device holds unsynced review edits; reconciled with the DB);
2. the damage review stored in the DB (`agg.Damages` plus the raw analysis; the normal case);
3. otherwise nothing new is saved and the last stored INTAKE, if any, is returned unchanged.

The server **never invents an empty "sin daños" sheet without an analysis**: if an analysis ran and found nothing, finalize freezes a "sin daños" sheet.

What finalize does with the intake:
- It runs `intake.Finalize` (renumber, `no_damage_parts`, `summary_es`).
- It fills the plate from the inspection.
- It saves the intake with `SaveReport(INTAKE)`, as L4 asked (no duplicate), and emits `report.ready {kind: "INTAKE", version, html_url}`.
- The response gains `intake`, `intake_version` and `intake_url`.

**New staff routes:**
- `GET /api/v1/inspections/{id}/intake`: JSON.
- `GET /api/v1/inspections/{id}/intake.html`: C's RODI-style sheet.
- `GET /api/v1/inspections/{id}/intake.pdf`: Gotenberg; 503 without it.

**Tests:**
- New: `internal/api/finalize_intake_test.go` (no input → no intake; posted intake → frozen, renumbered, plate filled, HTML served; re-finalize → no new INTAKE version; bad body → 400).
- The L4 fake store now records reports by `kind`.

**End to end on real Postgres** (`rodi-api` on :8492):
- create inspection → finalize with `out/l5/sergi.json` as the body → CUSTOMER v1 + INTAKE v1;
- `intake.html` 200;
- `intake.pdf` 503 (no Gotenberg here);
- re-finalize → CUSTOMER v2, INTAKE unchanged.

**Web (additive only):** `FinalizeResult` gained optional `intake`/`intake_version`/`intake_url`, and `api.finalize(id, intake?)` posts the body when an intake is given. **No screen was changed**: per the owner, `Deliver.tsx` keeps its `TODO(L5)`. The protected files (`Home`, `NewInspection`, `WheelMap`, `Walkaround`, `UploadExisting`, `src/capture/*`) are identical to the scaffold.

## 4. Test results per step

All Go checks ran with the DB URL set, so the store, jobs and api integration tests were not skipped. "worker" means `uv run pytest -q` with extras `dev`, `sim` and `ocr`. `--all-extras` was not used: the `gpu` extra pulls the cu128 torch wheels (several GB); none of the tests need it.

| Step | go build/vet/test | tsc + vite build | worker pytest | `rodi-grade` end to end (schema validation with python `jsonschema`, Draft 2020-12) |
|---|---|---|---|---|
| scaffold | green | green | 1 passed | – |
| + L1 | green | (untouched) | (untouched) | `l1 --in testdata/l1`: 159 elements (153 ok, 6 intended failures: garbage/empty), **159/159 schema-valid** |
| + L4 | green | green (JS 291.8 kB) | – | `l4 --in testdata/l4/inputs`: 25/25 ok, 25 HTML + 25 PDF (local Chrome) in 25 s, **25/25 valid**. `TestL4Testdata` exact vs `expected.json` |
| + L3 | green | green | **22 passed** | `l3` on `work/L3-B-data/grade-demo/in-imu` (synthetic €1-coin renders with IMU, 4 tyres): 4/4 ok, `reference: EUR1_COIN`, debug overlays written, **4/4 valid**. Warns "uncalibrated" (no `calib/l3.json`, as expected) |
| + L5 | green (+ `internal/vlm`) | green (JS 316 kB) | **32 passed** after the pytest-config fix | `l5` on the 5 RODI videos with `RODI_REPLAY=1`: 5/5 ok, 9 s, **5/5 valid**. `rodi-l5 eval`: **side accuracy 0.831, 0 flips** (= REVIEW). Live worker run on sergi: sectors byte-identical to replay. Damage recall 0 (no VLM configured, expected) |
| + L2 | green (+ `l2eval`) | green (JS 319.8 kB) | **41 passed** | `l2` on 6 synthetic tyres from `make l2-synth` (2 A close-ups, 2 B whole wheels, 2 C embossed): 6/6 ok, **all fields 6/6 exact**, 0 confident-wrong (`rodi-l2bench score`), 6/6 valid, ~21 s per image on this box. Re-ran l1/l3/l4/l5: unchanged |

## 5. Left broken / caveats (nothing fails)

- **The intake PDF needs Gotenberg.** The L4 report falls back to local Chrome, but the L5 sheet's `PDF()` does not, so `intake.pdf` returns 503 here. HTML plus browser print works.
- **Update 2026-11-29:** the points marked as open in this list were true when the integration was written; the lines below say what is done since. Finalize now builds the intake sheet from the damages stored in the DB (the normal case, no body); the Deliver screen posts the reviewed draft to `api.finalize(id, intake)` only when the device holds unsynced edits or damages without an id (`draftToSend`, `web/src/l5/sync.ts`; `web/src/screens/Deliver.tsx`). `intake.ready` is emitted by the walk-around job (`runWalkaround`, `internal/api/pipeline.go`), next to `report.ready{kind:"INTAKE"}` at finalize.
- **No route is 501 any more.** `PUT /tyres/{pos}`, `PUT /tread/{pos}`, `POST/PATCH /damages`, `GET /compare` (CHECKOUT with a linked check-in only, else 422) and `GET /vehicles/{plate}/inspections` are implemented (`internal/api/server.go`). The upload jobs run through `JobHandlers` in `internal/api/pipeline.go`: `l2.sidewall` (sidewall photos), `l3.tread` (tread photos) and the walk-around job (`media.probe` on a WALKAROUND video, which stores the AI damage proposals). Also new: `POST /api/v1/plate/read` (plate OCR, no DB) and the staff calibration routes `/api/v1/calib/*`.
- `rodi-grade l5` writes `*.cues.json` and `*.timings.json` sidecars into `--out`. They are not `rodi.intake.v1` documents. Graders that validate every `*.json` in the folder would flag them, so consider moving them to `--out/debug/` (TODO P1).
- **All L2/L3 accuracy numbers are synthetic.** L5 damage recall was measured on 2026-11-29 with the parts model plus the hack-26 ColCar boxes: recall 0.24, precision 0.24 (see `repo/README.md`).
- `testdata/l5/*` is derived from RODI data, and the README warning is kept. Make sure the repo stays private.

## 6. Prioritised TODO for the owner (merged from all REVIEW.md "remaining work" + integration)

Hours are the reviewers' estimates; the ones marked (int) are mine.

**P0: before or at the venue. These decide graded points.**

| # | Item | Level | h |
|---|---|---|---|
| 1 | Saturday 09:00, ask RODI: Q4 (age definition → `RODI_AGE_MODE`, input layout), Q1/Q2 (our object in their photos? mounted tyres → `--mounted-only`; CENTER groove; three zones scored?), Q5 (close-ups or whole wheels; which fields), Q9 (may images go to a hosted API?) | all | 0.5 |
| 2 | Friday at home: first real tread photos (stick + coin + card, €5 gauge); tune `_edge_down` and the HSV gold thresholds; check the router on real coins (`RODI_COIN_DARK_RATIO`) | L3 | 3 |
| 3 | Venue L3 bake-off (≥ 10 tyres, 2 operators) → `make l3-calib DATA=calib-data` → set `RODI_L3_ORDER`/`VITE_L3_ORDER`, commit `calib/l3.json`; re-fit Sunday 06:00 | L3 | 2.5 |
| 4 | Venue L2 bench on real tyres (`make l2-bench IN=photos`); set OCR variants/rotations and the VLM policy (`RODI_L2_REQUIRE_SUPPORT`) from the tables | L2 | 1.5 |
| 5 | Run `rodi-grade l1` on RODI's sample as soon as it exists; add every mismatch to `testdata/l1/hard_cases.json` before touching the parser | L1 | 0.5 |
| 6 | First real VLM run with a key (if Q9 allows): read 20 answers, tune the prompt, `--min-conf` sweep at ≥ 0.3 precision, measure the `front_direction` tie-breaker; record fixtures (`RODI_VLM_RECORD`) for the offline demo | L5 | 2.5 |
| 7 | If the key is allowed: L2 invention probe (`rodi-l2bench probe`) → `REQUIRE_SUPPORT` decision; keep `RODI_VLM_RECORD` on during grading | L2 | 0.5 |
| 8 | Move L5 sidecars (`*.cues.json`, `*.timings.json`) out of `--out` into `--out/debug` (int) | L5 | 0.3 |

**P1: the app flow for the demo and the "real usefulness" score**

| # | Item | Level | h |
|---|---|---|---|
| 9 | **DONE** (merged: `l2.sidewall` job in `pipeline.go`, `PUT /tyres/{pos}`): ~~Wire the `l2.sidewall` job (SIDEWALL media → `NewSidewallReader().Read` → `tyres` row → SSE `tyre.decoded`) + `PUT /tyres/{pos}`~~ | L2 | 1.5 |
| 10 | **DONE** (merged: `l3.tread` job in `pipeline.go`, `PUT /tread/{pos}`): ~~Wire the `l3.tread` job (TREAD media + quality/captures → `Measure` → `tread_readings` + SSE) + `PUT /tread/{pos}`~~ | L3 | 1.5 |
| 11 | **DONE** (merged: `POST/PATCH /damages`, `damage.proposed`; the walk-around runs as `media.probe`, not `l5.frames`/`l5.damage`): ~~L5 DB wiring: `store.AddDamage`/`PatchDamage`, `POST/PATCH /damages`, `l5.frames`/`l5.damage` jobs, SSE `damage.proposed`, `demo-seed` → DB. Then finalize picks the damages up automatically (§3)~~ | L5 | 5 |
| 12 | **DONE** except the link (merged: finalize reads the stored review; Deliver sends its draft only when unsynced; finalize once per inspection). Still open: show `intake_url` on Deliver (`TODO(L5)` in `Deliver.tsx`). ~~Frontend (owner): Deliver passes the reviewed intake to `api.finalize(id, intake)`; finalize only via a button~~ | L4/L5 | 0.5 |
| 13 | L4 finalize idempotency (skip the insert if unchanged); vehicle fields (make/model/colour/order/km/centre) into `report.Input` | L4 | 1 |
| 14 | Local-Chrome fallback for the L5 intake PDF (reuse `report`'s Chrome path) (int) | L5 | 0.5 |
| 15 | Real Gotenberg run; tune the page-1 recommendation budget; L5 sheet page breaks | L4/L5 | 1.5 |
| 16 | Capture screen: show worker warnings/retake reasons, overlay and traffic light; open manual entry on `MANUAL_ENTRY_REQUIRED` (owner, frontend) | L3 | 1.5 |
| 17 | On-phone tests: `SidewallCapture` (torch, `BLUR_MIN`), time 2–3 L5 reviews and one Deliver | L2/L5 | 2–4 |
| 18 | Re-tune the L1 `Candidates` search on real RapidOCR strings (only matters if `RODI_L2_REPAIR` is turned on) | L1 | 1–2 |

**P2: if time allows**

| # | Item | Level | h |
|---|---|---|---|
| 19 | L5 view refinement for "flank → end" errors (bea/elisenda): piecewise k or a local HMM; "invertir lados" button | L5 | 3 |
| 20 | L5 diagram tap → attach keyframe; edit part on existing items | L5 | 1 |
| 21 | L5 compare on a real recorded check-in/out pair (ORB/ECC + SSIM per sector); `GET /compare`, `GET /vehicles/{plate}/inspections` | L5 | 4–5 |
| 22 | L3 coin hull-chord vs fitted-chord gate; flag a zone < 0.6 × its neighbours | L3 | 1.5 |
| 23 | L4: measure the LLM rephrase false-reject rate (keep it off if < ~50 % accepted); React page in Catalan; token expiry/revocation | L4 | 3 |
| 24 | L2: tread-shoulder vs rim in `find_wheel` (only if RODI sends whole wheels); local Qwen-VL `json_schema` check | L2 | 3–4 |
| 25 | L1: LI > 126 with a cited ETRTO table, flotation sizes; optional `web/src/lib/tyrecode.ts` | L1 | 1–3 |
| 26 | L5 YOLO path: train parts + damage on the GPU (CarDD licence first) and compare against the VLM with `rodi-l5 eval` | L5 | 0.5 + 2–3 GPU |

**Totals:** P0 ≈ 11 h, P1 ≈ 18–21 h, P2 ≈ 17–22 h. That is more than the weekend allows, so cut from the bottom. ARCHITECTURE §5 cut order: APK → L5 compare → L5 AI proposals → L2 VLM fallback. **Never cut** L3 calibration, the grading CLI or the manual fallbacks.

## 7. Notes for whoever continues

- The reviewer's L2 scratch (`work/L2-REVIEW-data`, replay proxy, VLM simulator) and the L1 cross-test (`work/L1-XTEST`) are **not** in the repo, on purpose.
- A worker started by me on `:8491` (logs in `/tmp/worker_integ.log`) may still be running; kill it with `pkill -f 'port 8491'`.
- The frontend hand-off is `repo/docs/FRONTEND-HANDOFF.md`, updated for the new finalize body/response, the intake routes, `report.ready` kinds and `RODI_L3_ORDER` vs `VITE_L3_ORDER`.
