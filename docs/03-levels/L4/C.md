# L4 — Option C: "Explainer with constrained language"

Code: `/home/claude/rodi/work/L4-C/` (a copy of `repo/`). `go build ./... && go vet ./... && go test ./...` all pass.

## Approach

The content comes from deterministic Go rules. The wording comes from bilingual templates. An LLM may only polish the wording, and a post-filter decides whether the polish is kept.

1. **Rule engine** (`internal/report/rules.go`) builds `rodi.report.v1` from the per-wheel tread and tyre data. Every rule code is stable. It is the same engine for the app and for `rodi-grade l4`.
2. **es/ca sentence templates** (`text.go`), one per rule code. These templates are the only source of claims the customer sees. Every number in a sentence is filled from the input (or from a documented constant such as 1.6 mm or 3 mm). Numbers use the decimal comma ("2,7 mm").
3. **Optional LLM rephrase** goes through the `Rephraser` interface (`rephrase.go`):
   - The real client is OpenAI-compatible (Ollama, llama.cpp or vLLM on the laptop, or a hosted API). It is enabled only when `RODI_LLM_URL` is set.
   - Mocks: `MapRephraser` and `FuncRephraser`.
   - `ConstrainedRephrase` runs every candidate through `Check` (`guard.go`). On any violation, or on any LLM error or timeout (20 s), the template sentence is kept. It never fails.
   - `rodi-grade` never uses the LLM, so graded output is reproducible.
4. **Post-filter** (`guard.go`) is fail-closed. A candidate is rejected if any of these hold:

   | Reason | Rule |
   |---|---|
   | `NUMBER_ADDED` / `NUMBER_DROPPED` | The set of numeric values must equal the source's. `2,7` and `2.7` count as the same value. `1.000` vs `1000` is rejected. |
   | `UNIT_CHANGED` | A number with a unit must keep the same unit. Aliases are normalised (milímetros→mm, años/anys→year, %, €, …). |
   | `NUMBER_WORD` | A spelled-out number (cuatro, quatre, mitad, doble…) that is not in the source. |
   | `CONCEPT_ADDED` / `CONCEPT_DROPPED` | 35 concept classes made of es+ca stems must match exactly. They cover actions and claims (REPLACE, ALIGN, PRESSURE, ROTATE, URGENT, DRIVE, LEGAL, SAFETY, MONEY, WARRANTY, ESTIMATE, HEDGE, CERTAIN, OBLIGATION, ALL, ONLY, …) and positions (FRONT/REAR/LEFT/RIGHT/INNER/OUTER/CENTER). This is how "invented recommendations", a dropped "Estimación" label and a removed "puede indicar" hedge are caught. |
   | `NEGATION` | The number of negations must match ("No circule" → "Circule"). |
   | `POSITION_COUNT` | Each position word must occur the same number of times. This catches "por el lado interior" → "exterior". |
   | `NUMBER_REBOUND` | A number may not be re-labelled with another zone, e.g. "3,1 mm interior" → "3,1 mm exterior". |
   | `BRAND` | Deny-list of tyre, car and shop brands. |
   | `PROPER_NOUN` | Any capitalised word not at a sentence start, or any ALL-CAPS word, that is not in the source. This catches unknown brands and "ITV". |
   | `LINK` | URL, e-mail or phone number. |
   | `LANGUAGE` | Two or more function words of the other language. |
   | `LENGTH` | The candidate is shorter than 0.5× the source or longer than 2×+40 characters. |

   The filter compares the candidate with the templated sentence. Since that sentence contains only input-derived numbers, "a number not in the input" means rejection. `BuildAudited` returns one audit row per attempt: template, candidate, accepted, reasons.
5. **Wear-pattern diagram** (`render.go: WearDiagramSVG`) is an inline SVG cross-section per wheel:
   - inner / centre / outer bars on a 0–8 mm scale;
   - each bar coloured with that zone's traffic light;
   - dashed lines at 1.6 mm (legal) and 3 mm (change);
   - a pattern caption (uniforme / más por dentro (alineación) / más por el centro (presión alta) / más por los lados (presión baja) / sin datos de 3 zonas).

   There is also a top-view car (`CarSVG`) with the front at the top, x=0 as the vehicle's LEFT side, and the label "IZQ = lado del conductor". The four tyre chips are coloured and show min mm.
6. **Labelled months-to-change estimate** (`estimate.go`):
   - It gives a range, never a single point, for the months until min tread reaches 3 mm.
   - Assumptions (constants, not data): 1000 km/month, and wear of 0.08–0.21 mm per 1000 km, i.e. 8→1.6 mm over 80 000…30 000 km. The upper bound is capped at 60 months.
   - The sentence always says "Estimación … (supone 1000 km al mes; no es una medida)". It carries `estimate: true`, and the HTML adds an "Estimación" badge.
   - It appears on PLAN axles (`AXLE_*_PLAN`) and as INFO on OK axles (`AXLE_*_OK`).
   - The post-filter's ESTIMATE concept and its number checks mean an LLM can neither drop the label nor change the range.
7. **Rendering**:
   - `html/template` customer page (`templates/report.html`): mobile-first, with print CSS. The same HTML feeds the PDF.
   - A Gotenberg 8 client (`pdf.go`, `POST /forms/chromium/convert/html`) is used when `GOTENBERG_URL` is set. Otherwise the user prints from the browser.
   - Every number has a source badge: "medido por IA · confianza media/alta/baja", "medido con profundímetro", "introducido a mano", "corregido en recepción" or "no medido".

## Rules (codes, priority)

| Code | Trigger | Priority |
|---|---|---|
| `AXLE_{FRONT,REAR}_REPLACE_NOW` | any wheel on the axle < 1.6 mm | URGENT ("No circule…") |
| `AXLE_*_REPLACE` | worst wheel in [1.6, 3.0) | ACTION (in pairs) |
| `AXLE_*_PLAN` | worst wheel in [3.0, 4.0] | ADVICE, `estimate=true` when months > 0 can be computed (not at exactly 3.0) |
| `AXLE_*_OK` | both wheels > 4.0 | INFO, `estimate=true` |
| `AXLE_*_DIFF` | \|L−R\| of min_mm > 2.0 | ADVICE |
| `ALIGNMENT_CHECK` | \|inner−outer\| > 1.5 (needs all 3 zones) | ADVICE |
| `OVERINFLATION` | centre < min(shoulders) − 1.0 | ADVICE |
| `UNDERINFLATION` | max(shoulders) < centre − 1.0 | ADVICE |
| `TYRE_AGE_WARN` / `TYRE_AGE_REPLACE` | DOT age ≥ 6 / ≥ 10 years, from `age_years` or the DOT week/year + ref date | ADVICE / ACTION |
| `AXLE_MISMATCH` | size, load or speed differ on one axle | ADVICE |
| `NEW_TYRES_TO_REAR` | exactly one axle being replaced | INFO |
| `TREAD_MISSING` | no depth for a wheel | INFO |
| `VERIFY_WITH_GAUGE` | source AUTO with confidence < 0.5 | ADVICE |

Honesty rules:
- An axle with one wheel unknown is UNKNOWN, never OK. The same holds for the overall status.
- An unknown wheel never hides an actionable one (CHANGE + UNKNOWN stays CHANGE).
- Recommendations are sorted URGENT > ACTION > ADVICE > INFO, then by scope.
- `summary_es` = "Estado general: X. " + the first recommendation.

## Capture protocol (receptionist)

L4 adds no capture. It runs on whatever L1–L3 produced, or on manual or gauge values (four steppers), so it always works.

Receptionist handover:
1. Open the report.
2. Pick es/ca.
3. Show the QR code or print it.

The QR/WhatsApp Deliver screen is not built (see below).

## Files changed (all in `work/L4-C/`)

New:
- `internal/report/rules.go`: engine, rules, wear pattern, tyre summary.
- `internal/report/text.go`: es/ca templates, number formatting.
- `internal/report/estimate.go`: months-to-change range.
- `internal/report/guard.go`: post-filter.
- `internal/report/rephrase.go`: `Rephraser`, `ConstrainedRephrase`, OpenAI-compatible client, mocks.
- `internal/report/render.go`: HTML, wear SVG, car SVG.
- `internal/report/templates/report.html`
- `internal/report/pdf.go`: Gotenberg client.
- Tests:
  - `internal/report/rules_test.go`
  - `internal/report/guard_test.go`
  - `internal/report/l4cases_test.go`
- `testdata/l4/inputs/*.json`: 9 inputs. Values are invented, except `brief_example` (the brief's slide: 4.8/4.5/2.7/2.9).
- `testdata/l4/expected.json`: expected code set and overall status per input.
- `cmd/rodi-report/main.go`: demo tool that writes report JSON + HTML (+ PDF) + rephrase audit.

Modified:
- `internal/report/report.go`: stubs removed. `WheelInput.TyreRaw` added. Interfaces unchanged.

### Shared-file changes
- `internal/grade/grade.go` (`LoadReportInput` only):
  - now also reads `wheels.*.confidence`;
  - reads `wheels.*.tyre` as either a `rodi.tyre.v1` object or a raw code string (`TyreRaw`, decoded by L1 when available);
  - a wheel with no depth values is now `Tread=nil, source MISSING` instead of an empty tread.
- `cmd/rodi-grade/main.go`: one line. `report.NewEngine()` → `report.NewEngineWith(report.Options{Decoder: dec})`, so raw tyre codes are decoded by L1. The LLM stays off on the graded path.
- No schema, migration, route or `client.go` changes. `rodi.report.v1` is used as is.

## How to run

```bash
cd work/L4-C
go test ./internal/report -v                       # rules, 9 cases, 42 adversarial + 6 faithful guard cases, render, PDF client, LLM client
go run ./cmd/rodi-grade l4 --in testdata/l4/inputs --out out/l4 --ref-date 2026-11-28
go run ./cmd/rodi-report --in testdata/l4/inputs/brief_example.json --out out/l4demo --lang ca --ref-date 2026-11-28
# optional, on the laptop:
RODI_LLM_URL=http://127.0.0.1:11434/v1 RODI_LLM_MODEL=qwen2.5:7b-instruct go run ./cmd/rodi-report --in … # writes *.rephrase-audit.json
GOTENBERG_URL=http://127.0.0.1:3000 go run ./cmd/rodi-report --in …                                     # writes PDF
```

## Measured results (this box, CPU only, no LLM, no Gotenberg)

**Rules:**
- 9/9 test inputs produce exactly the expected code set and overall status (`TestL4Cases`).
- The brief example gives `AXLE_REAR_REPLACE`: "Cambiar el eje trasero: el neumático trasero izquierdo tiene 2,7 mm…" / "Canviar l'eix posterior: …". It also gives `NEW_TYRES_TO_REAR` and `AXLE_FRONT_OK` (estimate 7–19 months).
- `rodi-grade l4`: 9 elements, 9 ok, 0 failed, 2–17 ms in total.

**Post-filter:**
- **42/42 adversarial mock-LLM outputs rejected**, each for the expected reason (`TestCheckRejectsAdversarial`). The cases:
  - changed, rounded or spelled-out numbers;
  - changed thresholds, units, months→years, DOT year;
  - "1.000" thousand separator;
  - an added percentage;
  - an unlabelled estimate;
  - invented alignment, rotation, pressure, "los cuatro", "todos", legal claim, fear, price, offer and warranty;
  - urgency added or removed;
  - a flipped negation;
  - a removed hedge;
  - a dropped recommendation;
  - swapped axle, side or inner/outer;
  - swapped zone values;
  - brands (Michelin, pirelli, Continental EcoContact 6, Bridgestone in ca, Norauto);
  - an unknown capitalised brand;
  - "ITV";
  - a URL;
  - empty, too long, or the wrong language.
- **6/6 hand-written faithful rephrases accepted** (es and ca).
- Every template sentence in both languages passes its own filter (identity check over all 9 cases).

**Other:**
- The LLM path works end-to-end with a mock: a good rephrase is used, an adversarial one is dropped, the template is kept, and the audit records why. With an erroring LLM the output is byte-identical to LLM-off.
- HTML renders in es and ca. It was checked visually with headless Chrome: car chips, 4 wear diagrams, Estimación badges and source badges all show.
- The Gotenberg client was tested only against a fake `httptest` server.

**Could NOT be measured here:**
- **False-reject rate on a real LLM.** There is no model or API key on this box. The 6 "faithful" cases were written by hand, not sampled from a model. The concept lexicon is strict, so expect a real model to be rejected often: synonyms outside the stems, or repeating a position word. A rejection only means the template is shown, so this costs fluency, not correctness. Measure it on the laptop: run `rodi-report` over the 9 inputs × 2 languages with Ollama and count `accepted` in the audit files.
- **Real PDF output** (needs the Gotenberg container).
- **Jury and customer clarity.**
- **Whether the estimate constants match RODI's experience.** 1000 km/month and 0.08–0.21 mm/1000 km are assumptions, not data.

## Failure modes

- **Lexicon gaps (false accept).**
  - A paraphrase that adds a claim using a word outside every stem passes. Examples: "sustancialmente", "le saldrá caro" (MONEY only knows precio/coste…).
  - A lowercase unknown brand passes.
  - Mitigation: keep the deny-list growing, and add a "no new content words" ratio check if a real model abuses it.
  - Rule: never run the rephrase on the graded path (already the case).
- **False rejects** (above): the template is shown, so the cost is fluency only.
- **Single-value inputs (`{mm}`).** They are stored as `center_mm`, so the wear pattern is UNKNOWN and no alignment or inflation advice is possible. This is honest, but less advice.
- **"entre 0 y 2 meses"** appears at 3.1 mm. It is correct but reads oddly. Could become "menos de 2 meses".
- **`NEW_TYRES_TO_REAR`** is also emitted when the rear is the axle being replaced. It is harmless and consistent, but redundant.
- **Wear thresholds at L3 noise.** At ±0.5 mm per zone, `OVERINFLATION`/`UNDERINFLATION` (1.0 mm) can fire on noise from AUTO readings. Consider requiring GAUGE/MANUAL, or confidence ≥ 0.8, for the inflation rules.
- **Inner/outer naming.** The rules trust L3's zone assignment. If L3 mislabels inner and outer, the alignment sentence names the wrong side, while the numbers stay correct.

## Effort remaining (owner, hours)

| Item | h |
|---|---|
| API wiring: `POST /inspections/{id}/finalize` builds `report.Input` from the DB aggregate, stores `reports` row, emits `report.ready`; `GET /report`, `/report.pdf`, `/public/{token}` serve JSON/HTML/PDF | 2.5 |
| Deliver screen (`web/src/screens/Deliver.tsx`): QR to `/r/{token}`, WhatsApp share link, print button, es/ca toggle | 1.5 |
| Measure LLM false-reject rate with Ollama; tune lexicon/prompt; decide whether rephrase is worth showing in the demo (audit view is a good jury moment) | 1.5 |
| Gotenberg PDF check + print CSS polish to RODI's header/signature look | 1 |
| Confirm estimate constants and age thresholds with RODI; rule tweaks | 0.5 |
| **Total** | **≈ 7 h** |

## What the owner must do on the laptop

1. `docker compose -f deploy/docker-compose.yml --profile pdf up -d`, then `GOTENBERG_URL=http://127.0.0.1:3000 go run ./cmd/rodi-report --in testdata/l4/inputs/brief_example.json --out out/l4demo` and open the PDF.
2. Optional LLM:
   - `ollama pull qwen2.5:7b-instruct` (fits in 8 GB VRAM).
   - Run `rodi-report` for every input with `RODI_LLM_URL=http://127.0.0.1:11434/v1`, in `--lang es` and `--lang ca`.
   - Read the `*.rephrase-audit.json` files. If the acceptance rate is < ~50%, either loosen the stems for the most common harmless synonyms, or leave the LLM off. The report is complete without it.
   - If a hosted API is used, declare it in the README.
3. Wire `finalize` and the Deliver screen (table above).
4. On Saturday, ask RODI:
   - whether "Cambiar el eje trasero" phrasing and the 6- and 10-year age thresholds match their practice;
   - what typical km/month their customers drive (this sets `EstimateParams.KmPerMonth`).
