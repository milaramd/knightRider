# L4 — Review and merge (customer report)

Merged code: `/home/claude/rodi/work/L4-REVIEW/`. Patch against `repo/`: `docs/03-levels/L4/merged.patch` (62 files).
**The patch cannot carry the 3 binary `.woff2` fonts.** Copy `work/L4-REVIEW/internal/report/assets/fonts/` by hand, or regenerate the patch with `git diff --no-index --binary`.

**Decision: a hybrid.**
- **Option A** supplies the rule engine and the RODI-style HTML/PDF document.
- **Option B** supplies the React customer page `/r/{token}`, the public token endpoint, finalize, the QR code and the Deliver screen.
- **Option C** supplies the labelled months-to-change estimate on `AXLE_*_PLAN`, plus the optional LLM rephrase. The rephrase sits behind C's fail-closed post-filter and is off by default.

## 1. What I re-ran (measured on this box: 2 CPUs, no GPU, no LLM, no Docker)

All three options pass `go build`, `go vet` and `go test ./...` in their own copies. I then built each option's `rodi-grade` and ran it on **all 25 test inputs together** (A 8 + B 8 + C 9), on 10 edge inputs that I wrote, and through `schemas/report.v1.json` with jsonschema (Draft 2020-12).

Rule codes were normalised before comparing:
- A `UNEVEN`, B `SIDE_DIFF` and C `DIFF` are the same rule;
- `TREAD_NOT_MEASURED` = `TREAD_MISSING`;
- `LOW_CONFIDENCE_MEASUREMENT` = `VERIFY_WITH_GAUGE` = `TREAD_LOW_CONFIDENCE`.

| Criterion | A (RODI document) | B (mobile page) | C (constrained language) |
|---|---|---|---|
| Brief example 4.8/4.5/2.7/2.9 | `AXLE_REAR_REPLACE` only, "Cambiar el eje trasero…" | same | same, plus `NEW_TYRES_TO_REAR` (redundant: the rear is the axle being replaced) and `AXLE_FRONT_OK` |
| Agreement on 25 shared inputs (tread rules: replace, plan, diff, alignment, inflation, mismatch, missing, low confidence) | 25/25 | 25/25 | 25/25. The only extras are its INFO `AXLE_*_OK` lines with an estimate, and it has no `ALL_OK` |
| Own expected sets | 8/8 | 8/8 | 9/9 |
| **Schema-valid output (25 shared + 10 edge)** | **35/35** | **35/35** | **28/35**. On 6 inputs it passes tyre `source:"text"/"ocr"` through instead of mapping it to the report enum. On empty `wheels` it returns an error, which writes an invalid stub |
| **Garbage values** (FL 25 mm, FR −1 mm) | **discarded, `TREAD_IMPLAUSIBLE`, wheel UNKNOWN** | treated as real: −1 gives **ILLEGAL, "no circular"**; 25 gives OK | same as B |
| Empty `wheels` | 4× `TREAD_MISSING`, UNKNOWN | same | **error** (element failed) |
| Same-age tyres | grouped: 1 line "Los cuatro neumáticos tienen 8 años" | 4 lines | 4 lines |
| AI reading near a threshold | – | `STATUS_BORDERLINE` (AUTO within 0.5 mm of 1.6/3/4) | – |
| Months-to-change estimate | none | none | range with "Estimación … supone 1000 km al mes; no es una medida" |
| Float-safe thresholds | integer tenths | float | float. All 3 gave the same results on my edge set at 1.6/3.0/4.0, diff exactly 2.0 / 1.5 / 1.0 |
| Customer surface | one HTML page that is both the A4 document and the phone page (single column ≤820 px) | React: interactive car, zone bars, "¿Qué significa para mí?", legend. **Print CSS overflows: the Estado column is cut** (B-shots/customer-print.png) | HTML page with wear diagrams; no Deliver screen |
| Hand-over (QR / WhatsApp / print) | WhatsApp, copy link, PDF. **No QR** | **QR (own encoder, decodes 5/5 per B's OpenCV test), WhatsApp, copy link, print**; finalize stores a frozen version | none built |
| PDF | Gotenberg, then **automatic fallback to local Chrome**; Fira Sans embedded; signature page | Gotenberg only, otherwise 501 | Gotenberg only |
| API / DB | stateless `POST /report/render`, plus report routes from the aggregate. Source is *inferred* from `method` | public token endpoint (regex before the DB, identical 404s, no-store/noindex/no-referrer), finalize with versioning, store exposes the row `source` | none |
| LLM guard | – | – | 42/42 adversarial outputs rejected, 6/6 faithful outputs accepted (re-run here) |
| Code (Go L4 + api) | 2 179 lines | 1 545 lines | 2 066 lines |
| New dependencies | none (fonts embedded) | none (QR in-house) | none |

**Engine choice: A.**
- It is the only engine that is robust to garbage input (criterion 2).
- It is schema-valid everywhere.
- Its sentences group same-age tyres.
- Its `ALL_OK` is never shown next to a caveat.
- B's `STATUS_BORDERLINE` and C's estimate were small, self-contained rules, so I ported them into A. I did not keep three engines.

## 2. Merged result (measured)

| Check | Result |
|---|---|
| `go build ./... && go vet ./...` | green |
| `go test ./...` | green. Store, jobs and api also pass against a real PostgreSQL 16 (`RODI_TEST_DATABASE_URL`, B's store test not skipped) |
| `tsc --noEmit` + `vite build` | green. JS 291.8 kB (94.5 kB gzip), CSS 6.1 kB |
| `rodi-grade l4` on `testdata/l4/inputs` (25) | 25/25 ok, exact match with `expected.json` (`TestL4Testdata`). A's original 8 expectations are unchanged |
| Schema | 25/25 + 10/10 edge inputs valid against `report.v1.json` |
| Rendering | 25 HTML + 25 PDF (Chrome fallback) in 96 s, about 3.9 s per PDF on this loaded 2-CPU box. Engine alone: 8 ms for 25 |
| Guard on A's sentences | all **104** engine sentences (es+ca, 25 inputs) pass `Check(s, s)`, so a faithful rewrite is possible. C's 42 adversarial + 6 faithful tests pass unchanged in the `explain` subpackage |
| End to end (real API + Postgres) | create inspection, insert 4 tread rows (GAUGE/AUTO/AUTO/CORRECTED), `/api/v1/public/{token}` (draft), finalize (v1, `report.ready`), headers checked, bad token 404, `report.pdf` 200 (3 pages), `report.html?lang=ca` Catalan. Screenshots: `docs/03-levels/L4/REVIEW-customer-page.png` (React, 390 px) and `REVIEW-pdf-page1.png` |
| Finalize + adversarial mock LLM | the rephrase is rejected, the audit is returned, nothing leaks (`TestFinalizeGuardedRephrase`) |

**Finding: the guard is strict.**
- "Le recomendamos cambiar…" is rejected as `CONCEPT_ADDED RECOMMEND`.
- The false-reject rate on a real model is therefore likely high. The cost is fluency only, because the template is kept.
- Measure it on the laptop before showing the rephrase to the jury.

## 3. What was taken from each option

- **From A:**
  - `rules.go` (engine, codes, integer-tenths thresholds, implausible-value discard, age grouping);
  - `render.go` and `templates/customer.html` (RODI header, key/value table, summary, car chips, per-wheel cards, legend, signature page; Fira Sans embedded);
  - `pdf.go` (Gotenberg, then Chrome);
  - `grade.go` changes (`ParseReportInput`, raw tyre strings through L1, html/pdf beside the JSON);
  - stateless `POST /api/v1/report/render`;
  - 8 test inputs.
- **From B:**
  - the whole React customer page and the Deliver screen (`web/src/report/*`, `CustomerReport.tsx`, `Deliver.tsx`), the in-house QR, and `types.ts`/`client.ts`/`App.tsx`/`index.html`;
  - the public token endpoint rules, demo tokens (`RODI_DEMO_DIR`) and `RODI_PUBLIC_URL`;
  - finalize with versioned `reports` rows and `report.ready`;
  - the store change exposing the per-row `source`;
  - `report/input.go`;
  - the `STATUS_BORDERLINE` rule;
  - 8 test inputs.
- **From C:**
  - `estimate.go`. The estimate goes **only on `AXLE_*_PLAN`**, with `estimate:true` and an "Estimación" badge in both the PDF and the React page. Below about 3.2 mm the wording is "menos de N meses" instead of "entre 0 y N". C's `AXLE_*_OK` INFO lines were dropped as noise next to the brief example;
  - `guard.go`, `rephrase.go` and `guard_test.go`, moved into the subpackage `internal/report/explain`. I added `explain.Report(ctx, r, rep)`;
  - 9 test inputs.
  - The LLM runs **once, at finalize**, only when `RODI_LLM_URL` is set. It never runs in `rodi-grade` or on page views.
- **Hybrid behaviour I added:**
  - The React page stays the phone view. "Descargar PDF" / "Informe para imprimir" and "Informe en català" open A's RODI document (`/api/v1/public/{token}/report.(html|pdf)`) instead of B's overflowing print CSS.
  - Deliver's print button opens that document, whose own print button gives the signature page.
  - `pdf_url` is advertised only when `report.PDFAvailable` finds Gotenberg or Chrome.
- **Dropped:**
  - A's Go-served `/r/{token}`: `/r/` is now the SPA;
  - B's `html/template` twin;
  - C's engine, `text.go`, C's renderer and `cmd/rodi-report`.

## 4. Files

**L4-owned:**
- `internal/report/`: `report.go`, `rules.go`, `rules_test.go`, `estimate.go`, `input.go`, `render.go`, `render_test.go`, `pdf.go`, `templates/customer.html`, `assets/fonts/*`;
- `internal/report/explain/`: `explain.go`, `explain_test.go`, `guard.go`, `guard_test.go`, `rephrase.go`;
- `internal/api/report.go`, `internal/api/report_test.go`;
- `testdata/l4/inputs/*.json` (25 files, invented values), `testdata/l4/expected.json`;
- `web/src/report/*`, `web/src/screens/CustomerReport.tsx`, `web/src/screens/Deliver.tsx`.

**Shared files (keep minimal; the integrator must merge these):**
- `internal/api/server.go`:
  - fields `ReportEngine`, `ReportRenderer`, `ReportPDF`, `PublicBaseURL`, `DemoDir`, `Rephraser`;
  - `s.registerReport(mux)`;
  - removed stub entries for `GET …/report`, `…/report.pdf`, `POST …/finalize` and `GET /api/v1/public/{token}`.
  - **Conflict risk with L5:** finalize has a `TODO(L5)` for INTAKE.
- `cmd/rodi-api/main.go`: wiring plus env vars `RODI_GOTENBERG_URL`, `RODI_CHROME`, `RODI_PUBLIC_URL`, `RODI_DEMO_DIR`, `RODI_LLM_URL`/`_MODEL`/`_KEY`.
- `cmd/rodi-grade/main.go`: the L4 renderer. `RODI_L4_RENDER=0` gives JSON only.
- `internal/grade/grade.go`:
  - `ParseReportInput`;
  - `LoadReportInput` reads `confidence`, `tyre` and `lang`;
  - exported `DecodeRawTyres`;
  - `Deps.ReportRenderer` writes html/pdf.
- `internal/grade/grade_test.go`: `TestL4Testdata`.
- `internal/store/store.go`:
  - `Aggregate.TyreSource`/`TreadSource`;
  - `GetAggregate` reads `source` and the latest report per kind;
  - new `Store.SaveReport`.
  - **L5 will also want `SaveReport`** (INTAKE/COMPARE): reuse it, do not duplicate it.
- `internal/store/report_test.go`: a Postgres integration test that skips without a DB.
- `web/src/api/types.ts` (L4 types, no schema change), `web/src/api/client.ts` (`getPublicReport`, `finalize`), `web/src/App.tsx` (no top bar on `/r/*`), `web/index.html` (referrer meta).
- **No changes** to `schemas/*.json` or `schema.go`.

## 5. Remaining work (estimates)

| Item | h |
|---|---|
| Finalize idempotency: skip the insert when the data is unchanged (each Deliver load adds a version) | 0.5 |
| Vehicle fields (make/model/colour/order/km/centre) from the aggregate into `report.Input`; the PDF shows blanks today | 0.5 |
| Real Gotenberg run plus tuning the page-1 recommendation budget with estimate texts | 0.5 |
| Measure the LLM false-reject rate (Ollama, 25 inputs × es/ca). Then loosen the stems or leave it off | 1.5 |
| React page in Catalan (today only the document is in Catalan; the page uses `text_es`) | 1 |
| Token expiry/revocation | 0.5 |
| L5 integration in finalize (INTAKE) | owned by L5 |
| **Total L4** | **≈4.5 h** |

## 6. Owner's to-do (laptop / venue)

1. `pacman -S chromium`: PDFs work with no Docker. Optionally run Gotenberg: `docker compose --profile pdf up -d` and `RODI_GOTENBERG_URL=http://127.0.0.1:3000`.
2. Start the API for rehearsal: `make web && RODI_DEMO_DIR=testdata/l4/inputs RODI_PUBLIC_URL=https://<cloudflared-host> go run ./cmd/rodi-api`.
   - Open `/r/demo-01-brief-example` on the phone.
   - Open `/i/demo-01-brief-example/entregar` for the QR, and scan it with a second phone **outside the tailnet**.
3. Time the Deliver step for one real car once L3 writes `tread_readings`.
4. Optional LLM: `ollama pull qwen2.5:7b-instruct`, `RODI_LLM_URL=http://127.0.0.1:11434/v1`, finalize a few inspections, and read `rephrase_audit` in the response. Keep it off if fewer than about half of the rephrases are accepted. Declare it in the README if used.
5. On Saturday, ask RODI:
   - wording ("Recomendado / Consejo");
   - whether they want the signature page;
   - the age thresholds (6/10 years);
   - typical km per month (sets `EstimateParams.KmPerMonth`);
   - whether "IZQ = lado del conductor" matches their convention.

## 7. Open risks

- **Inflation and alignment advice on noisy AI zones.** The 1.0/1.5 mm thresholds against about ±0.5 mm L3 noise can produce false advice.
  - `STATUS_BORDERLINE` and `TREAD_LOW_CONFIDENCE` cover the traffic light, but not the wear-pattern rules.
  - Consider requiring GAUGE/MANUAL, or confidence ≥ 0.8, for `OVERINFLATION`/`UNDERINFLATION`.
- **The estimate constants are assumptions** (1000 km/month, 0.08–0.21 mm/1000 km). They are labelled as such in every sentence; disable with `report.NewEngineWith(report.EstimateParams{})` if RODI objects.
- **Summary wording.** A's `summary_es` is longer than B's one-liner, and it is used as the React headline. It reads fine at 390 px but is wordier.
- **Chrome runs with `--no-sandbox`** (root on this box). Drop the flag on the laptop if Chrome runs as a normal user.
- **The patch format** loses the binary fonts (see the top of this file).
- **A local Postgres cluster was started on this build box** for the integration tests, with role `rodi_rev` and database `rodi_l4review`. It has nothing to do with the owner's setup.
