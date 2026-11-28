# L4 — Option A: "RODI document clone"

Code: `/home/claude/rodi/work/L4-A/` (a private copy of `repo/`). `go build ./... && go vet ./... && go test ./...` passes, and `tsc --noEmit` on `web/` is clean.

## 1. Approach

There are three parts:

- **A deterministic rule engine** in pure Go (`internal/report/rules.go`):
  - It turns per-wheel tread data (plus optional tyre data) into `rodi.report.v1`.
  - Every recommendation has a stable `code`, a `priority`, a `scope`, Spanish and Catalan text, and only numbers taken from the input.
  - No LLM is involved.
- **One `html/template`** (`internal/report/templates/customer.html`) that copies the layout of RODI's own sample PDFs:
  - We rasterised `_input/videos-360/*.pdf` with `pdftoppm` and studied the pages.
  - Header bar "RODI MOTOR SERVICES | Informe de … · PLATE".
  - Large title and a light subtitle.
  - A key/value table with blank lines to fill in (Matrícula / Fecha del informe / Vehículo / Nº de orden / Color / Kilómetros / Cliente / Centro).
  - "Resumen" with a grey-header table, and a figure column on the right. RODI shows a car photo there; we show a top-view car SVG.
  - A thin rule above the footer, and "Página N".
  - A "Conformidad del cliente" page with two signature boxes (Cliente | Recepción · Rodi Motor Services).
  - **Fira Sans** in weights 300/400/600. This is the face `pdffonts` reports in RODI's PDFs. The fonts are embedded as base64 `@font-face` (OFL, 72 KB), so every renderer gives the same look offline.
- **PDF output:**
  - Gotenberg 8 is used when `RODI_GOTENBERG_URL` is set.
  - Otherwise, and also when Gotenberg is down, it falls back automatically to **local headless Chrome/Chromium** (`RODI_CHROME`, or the first match on `PATH`).
  - With no backend at all, `PDF()` returns `ErrNoPDFBackend`. The HTML page has a "PDF / Imprimir" button, and its print CSS produces the same A4 layout.
  - The **same HTML** serves the phone page `/r/{token}`. Media queries turn the A4 pages into a single column at ≤820 px, and the signature page is hidden on phones.

Report pages:

1. **Resumen**:
   - vehicle table;
   - overall status pill;
   - a 1–3 sentence summary, built per axle from numbers only;
   - a per-wheel table (Int./Centro/Ext./Mínimo/Estado), with a **source badge under every wheel**: "medido por IA · confianza alta/media/baja", "medido con profundímetro", "introducido en recepción", "IA corregido en recepción" or "sin medir";
   - a top-view car with **4 tyre chips coloured by the traffic light**, showing min mm and the per-axle difference. The front is at the top and the vehicle's left is on the left: "IZQ = lado del conductor", as in ARCHITECTURE §3;
   - the recommendations, sorted URGENT → ACTION → ADVICE → INFO.
2. **(only if needed) Recomendaciones (continuación)**:
   - Page 1 holds recommendations up to a 50 mm height budget. The estimate is 100 characters per line, 5 mm per line and 4.6 mm padding.
   - The rest go to a continuation page, and the page numbers shift.
3. **Detalle por rueda**:
   - 4 cards, each with a 3-zone bar chart showing reference lines at 3 mm and 1.6 mm;
   - the wear-pattern sentence;
   - tyre data: size, load index, speed code, DOT and age;
   - "Cómo leer este informe", a 4-colour legend with the 1.6 mm legal minimum and ≈8 mm for a new tyre.
4. **Conformidad del cliente** (print only):
   - The two boxes "Acepto la sustitución recomendada" / "No deseo realizar la sustitución por ahora" appear only when there is an URGENT or ACTION recommendation. A customer who declines is then on record, which protects the workshop.
   - Observations lines and two signature boxes.

## 2. Hand-over protocol (receptionist)

L4 needs no capture of its own. It runs on L1–L3 output, or on manual or gauge entries, so **L4 always works**.

1. **Review** screen: the receptionist corrects any amber value, or types gauge readings.
2. **Entregar** (`web/src/screens/Deliver.tsx`) offers three things:
   - **WhatsApp** (a `wa.me` link holding the customer URL `/r/{public_token}`);
   - **Copy link**;
   - **PDF to print and sign** (`/api/v1/inspections/{id}/report.pdf`).

   Each takes one tap. Estimated hand-over time: under 10 s (not measured).
3. The customer opens `/r/{token}` on their phone and sees the same document (single column), with a "PDF / Imprimir" button.

## 3. Algorithm (`internal/report/rules.go`)

**How depths are handled:**
- Depths are rounded to 0.1 mm.
- Every threshold is compared as **integer tenths**, which avoids float-edge bugs such as 4.0 − 2.5.
- Values outside [0, 12] mm are discarded and trigger `TREAD_IMPLAUSIBLE`.
- Wheel status comes from `min_mm` via `tread.Classify`:
  - `<1.6` ILLEGAL;
  - `[1.6, 3.0)` CHANGE;
  - `[3.0, 4.0]` PLAN;
  - `>4.0` OK.
- Axle status and overall status are the **worst** of their wheels. An **UNKNOWN wheel never lets an axle or the vehicle read "OK"**: a lone OK next to a missing wheel becomes UNKNOWN.

| Code | Priority | Scope | Trigger |
|---|---|---|---|
| `AXLE_{FRONT,REAR}_REPLACE_NOW` | URGENT | axle | a wheel on the axle is ILLEGAL. Text: "Cambiar el eje … de inmediato … No circular" |
| `AXLE_{FRONT,REAR}_REPLACE` | ACTION | axle | a wheel is CHANGE. Text: "Cambiar el eje trasero: mínimo medido 2,7 mm …" |
| `AXLE_{FRONT,REAR}_PLAN` | ADVICE | axle | a wheel is PLAN. No months estimate, because there is no wear-rate input, so `estimate` stays false |
| `AXLE_{FRONT,REAR}_UNEVEN` | ADVICE | axle | \|left min − right min\| > 2.0 mm |
| `AXLE_{FRONT,REAR}_MISMATCH` | ADVICE | axle | size, load index or speed symbol differ, compared only when both are known |
| `ALIGNMENT_CHECK` | ADVICE | wheel | \|inner − outer\| > 1.5 mm. This takes precedence over the inflation patterns |
| `OVERINFLATION` | ADVICE | wheel | centre < both shoulders by > 1.0 mm |
| `UNDERINFLATION` | ADVICE | wheel | both shoulders < centre by > 1.0 mm |
| `TYRE_AGE_WARN` | ADVICE | grouped | DOT age ≥ 6 years. Age = completed years since the Monday of the DOT ISO week. Grouped as: all 4 wheels with the same age → `VEHICLE`; both wheels of an axle → `AXLE_*`; otherwise per wheel |
| `TYRE_AGE_REPLACE` | ACTION | grouped | DOT age ≥ 10 years |
| `NEW_TYRES_TO_REAR` | ADVICE | VEHICLE | the front axle needs REPLACE or REPLACE_NOW, the rear does not, and the rear is known |
| `TREAD_MISSING` | INFO | wheel | no usable depth |
| `TREAD_IMPLAUSIBLE` | INFO | wheel | a value outside [0, 12] mm was discarded |
| `TREAD_LOW_CONFIDENCE` | INFO | wheel | source AUTO and confidence < 0.5: "confirmar con profundímetro" |
| `ALL_OK` | INFO | VEHICLE | overall OK and **no other recommendation at all**, so a "todo bien" never sits next to a caveat |

**Other output fields:**
- `wear_pattern` takes one of `EVEN | INNER | OUTER | CENTER | SHOULDERS | UNKNOWN`. It needs all 3 zones; a single gauge value gives UNKNOWN.
- The source of a tyre (`text|ocr|ocr+vlm|vlm|manual`) is mapped onto the report enum `AUTO|CORRECTED|MANUAL|GAUGE`.
- The brief's example (FL 4.8 / FR 4.5 / RL 2.7 / RR 2.9) gives exactly `AXLE_REAR_REPLACE`, and its text starts with "Cambiar el eje trasero".

## 4. Files changed

**L4-owned (new or replaced):**
- `internal/report/report.go`: stubs removed; the interfaces are unchanged.
- `internal/report/rules.go`: the engine, the codes and `AllCodes`.
- `internal/report/rules_test.go`: 28 table cases, plus coverage, order, wear-pattern, combine, age, tyre-summary and Catalan tests.
- `internal/report/render.go`: the view model and the es/ca labels; `NewRenderer(gotenbergURL)` and `NewRendererWith(conv)`.
- `internal/report/pdf.go`: `Gotenberg`, `Chrome`, `DefaultConverter` (a fallback chain), `FindChrome` and `ErrNoPDFBackend`.
- `internal/report/render_test.go`:
  - HTML content and escaping (no `ZgotmplZ`, `<no value>` or `%!`);
  - Catalan;
  - the overflow page;
  - the missing wheel;
  - PDF print view;
  - the Gotenberg multipart contract against `httptest`, plus the fallback chain;
  - a real Chrome PDF (skipped if there is no Chrome);
  - a benchmark.
- `internal/report/templates/customer.html`.
- `internal/report/assets/fonts/fira-sans-latin-{300,400,600}-normal.woff2` and `OFL.txt` (from npm `@fontsource/fira-sans` 5.3.0).
- `testdata/l4/inputs/*.json`: 8 invented `rodi.report-input.v1` vehicles. Plates are `000x TST`; this is not RODI data.
- `testdata/l4/expected.json`: the exact expected `CODE@SCOPE` multiset and `overall_status` for each vehicle.
- `internal/api/report.go` and `internal/api/report_test.go` (new files in the api package).
- `web/src/screens/CustomerReport.tsx`: an iframe of `/api/v1/public/{token}/report.html`, needed for Vite dev only.
- `web/src/screens/Deliver.tsx`: WhatsApp, copy link, PDF and preview.

**Shared-file changes (all minimal):**
- `internal/grade/grade.go`:
  - `Deps.ReportRenderer` (optional);
  - `LoadReportInput` now also reads `tyre` (a `rodi.tyre.v1` object, or a raw code string decoded via `Deps.Decoder` when L1 lands), `confidence` and a top-level `lang`;
  - a new `ParseReportInput([]byte, ref)` that the API reuses;
  - writes `<element>.html` and `<element>.pdf` and sets `html_path`/`pdf_path`.
- `internal/grade/grade_test.go`: `TestL4Testdata` runs `testdata/l4` through `grade.Run`.
- `internal/api/server.go`:
  - fields `ReportEngine` and `ReportRenderer`;
  - `s.registerReport(mux)`;
  - removed the 501 stubs for `GET …/report` and `…/report.pdf`.
- `cmd/rodi-api/main.go`: wires the engine and the renderer (`RODI_GOTENBERG_URL`).
- `cmd/rodi-grade/main.go`: the renderer for `l4` (`RODI_GOTENBERG_URL`; `RODI_L4_RENDER=0` gives JSON only).

There are **no schema changes**. The report output uses only existing `report.v1` keys. The input keys `confidence`, `lang` and object-form `tyre` are allowed by `report-input.v1`, whose wheel objects have no `additionalProperties: false`.

**New routes:**
- `POST /api/v1/report/render?format=json|html|pdf&lang=&ref_date=&element=`: stateless; the body is `rodi.report-input.v1`. It works without the DB, which makes it the demo path.
- `GET /api/v1/inspections/{id}/report[.html|.pdf]`
- `GET /api/v1/public/{token}/report[.html|.pdf]`
- `GET /r/{token}`: served by Go before the SPA fallback.

## 5. How to run

```bash
cd work/L4-A
go test ./internal/report ./internal/grade ./internal/api
go build -o bin/rodi-grade ./cmd/rodi-grade
bin/rodi-grade l4 --in testdata/l4/inputs --out out/l4 --ref-date 2026-11-28
#  -> out/l4/<id>.json + <id>.html + <id>.pdf + _summary.json
RODI_GOTENBERG_URL=http://127.0.0.1:3000 bin/rodi-grade l4 …   # Gotenberg first, Chrome fallback
RODI_L4_RENDER=0 bin/rodi-grade l4 …                           # JSON only

# API without DB (demo):
RODI_NO_DB=1 go run ./cmd/rodi-api &
curl -s -X POST 'localhost:8080/api/v1/report/render?format=pdf&ref_date=2026-11-28' \
     --data-binary @testdata/l4/inputs/01-brief-example.json -o brief.pdf
```

## 6. Measured results (this build box)

| What | Result |
|---|---|
| Rule tests | 28/28 table cases pass, plus 7 other test functions. **All 20 codes in `AllCodes` are covered** (`TestEveryCodeCovered`). Boundaries are tested: 1.6, 3.0 and 4.0 mm; diff exactly 2.0 / 1.5 / 1.0 mm (not flagged); age 10 y vs 9 y and 6 y vs 5 y (ISO-week Monday) |
| Brief example | FL 4.8 / FR 4.5 / RL 2.7 / RR 2.9 → `AXLE_REAR_REPLACE` only: "Cambiar el eje trasero: mínimo medido 2,7 mm…". Rear CHANGE, front OK |
| `rodi-grade l4` on `testdata/l4/inputs` | 8/8 ok. All 8 match `expected.json` exactly (`TestL4Testdata`) |
| Engine + HTML render | **1.7 ms/op** (`BenchmarkBuildAndHTML`, 2 CPUs). Engine alone: 0–2 ms per element |
| PDF via local Chrome | 1.7 s per element when the box was quiet (8 elements in 13.8 s). 4–7 s per element under load average 25 (other agents running). The output is 3 A4 pages, or 4 with the overflow page, with Fira Sans embedded |
| HTML size | ≈120 KB self-contained, of which ≈96 KB is the base64 fonts |
| Visual check | We rasterised the PDFs for 01 (brief), 03 (urgent front), 04 (alignment + age, before grouping it overflowed and so the continuation page was added), 05 (missing wheel + low confidence) and 08 (Catalan), plus a 390 px phone screenshot of 03. All were inspected by eye. Samples are in `work/L4-A/out/l4/` (PDF, HTML, `png/`) |

**Could not be measured here:**
- **Gotenberg** itself: there is no Docker daemon on this box. The multipart contract (`/forms/chromium/convert/html`, `index.html`, `preferCssPageSize`, `printBackground`, zero margins) is tested only against an `httptest` server.
- The **DB-backed routes** with real data: no Postgres here. They are tested only for routing (503 without a store).
- The real hand-over time and the customer's comprehension. These need people. "<10 s per hand-over" is an **estimate**.
- Real L1–L3 output: L1 and L3 are still stubs in `repo/`. The sample inputs are invented values.

## 7. Failure modes and mitigations

- **Missing data**:
  - A wheel with no depth gets `TREAD_MISSING`.
  - The affected axle is UNKNOWN unless it is already worse than OK.
  - `ALL_OK` is suppressed.
  - The table and chips show "—" or "Sin medir" in grey.
- **AI noise near thresholds**:
  - The source badge shows "confianza baja" in orange, and `TREAD_LOW_CONFIDENCE` asks for a gauge.
  - The 1.5 mm alignment threshold follows ruling #15, to avoid false alignment advice from ±0.5 mm L3 noise.
- **Garbage values** (OCR or typo, e.g. 25 mm or −1) are discarded with `TREAD_IMPLAUSIBLE`. We do not clamp them.
- **Long recommendation lists** move to a continuation page. The height estimate is heuristic: a very long custom text could still crowd page 1, but 50 mm is conservative. Same-age tyre warnings are grouped, so 4 wheels give 1 line.
- **No PDF backend**: the API answers 503 with a clear message, and the HTML page still prints to the same A4 layout from the phone or laptop browser.
- **The Chrome sandbox** is disabled (`--no-sandbox`), because this box runs as root. The input is our own template, but on the laptop you could drop the flag.
- The **aggregate lacks the `source` column** for tread and tyres. `InputFromAggregate` infers it from `tread.method`. TODO: expose `source` in `store.GetAggregate`.
- **`summary_es` is Spanish only.** The schema has no `summary_ca`. The renderer regenerates the summary in Catalan from the same numbers when `lang=ca`.

## 8. Effort remaining (estimates)

| Item | h |
|---|---|
| Expose `source` and the vehicle fields (make/model/colour/order/km) in `store.GetAggregate`, and pass `?lang` from the Deliver screen | 1 |
| `POST /inspections/{id}/finalize`: persist the `reports` row and emit `report.ready` (SSE), shared with L5 | 1.5 |
| QR code of `/r/{token}` on Deliver (TS lib such as `qrcode`), and optionally on the PDF | 0.5 |
| Swap the right-hand figure for the real car keyframe once L5 frames exist, keeping the diagram on page 2 | 1 |
| Real Gotenberg run plus tuning of the page-1 budget on real recommendation mixes | 0.5 |
| Ask RODI whether they want a months-to-change estimate (needs a km/year input; `estimate:true`) | 0.5 |
| **Total** | **≈5 h** |

## 9. What the owner must do on the laptop

1. `docker compose --profile pdf up -d gotenberg`, then `export RODI_GOTENBERG_URL=http://127.0.0.1:3000`. Alternatively, `pacman -S chromium` and the fallback is used automatically (`RODI_CHROME=/usr/bin/chromium` if it isn't on `PATH`).
2. `go test ./internal/report -run TestChromePDF -v` checks that local PDF works. Then open `out/l4/01-brief-example.pdf` and compare it side by side with `_input/videos-360/bea.pdf`.
3. Open `/r/{token}` on the demo phone over `tailscale serve` and check the single-column layout and the print button.
4. Saturday: show one generated PDF to RODI. Ask about the wording ("Recomendado / Consejo"), whether they want the signature page, and whether "IZQ = lado del conductor" matches their convention.
5. When L1 lands, the raw `tyre` strings in report inputs are decoded automatically through `Deps.Decoder`. No L4 change is needed.
