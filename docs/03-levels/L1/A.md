# L1 — Option A: normaliser + one big anchored regex + table lookups

Code is in `/home/claude/rodi/work/L1-A/` (a private copy of `repo/`). The package is `internal/tyrecode`.

## Approach

The pipeline is deterministic, pure Go and offline. It has five stages:

1. **Normalise** (`normalize.go`): a fixed, ordered list of rewrites that never changes a digit:
   - full-width to ASCII, upper-case, decimal comma to dot, junk characters to spaces;
   - `EXTRA LOAD`→`XL`, `RUN FLAT`→`RFT`, `M S|M&S|M/S|MS`→`M+S`, `3 PMSF`→`3PMSF`;
   - remove spaces around `/` and inside `( 95Y )`;
   - `Z R17`→`ZR17` and `205-55-R16`→`205/55 R16`;
   - `DOT3423` / `D0T 3423`→`DOT 3423`;
   - split glued flags (`94VXL`→`94V XL`).
2. **DOT block**: the `DOT` token, then up to 5 plant/type tokens. The date is the last pure 3–4-digit token, so `DOT EX2T 4B3T 1525` and `DOT XXXX XXXX 3423` both work. The DOT block may appear before the size. Its tokens are blanked before the size regex runs, so they can't be mistaken for a size.
3. **One regex** (`reSize` in `decoder.go`) for size plus service description. It is anchored to a token boundary (not `^`), so leading brand or model text is skipped and the leftmost match wins:
   ```
   (?:^|[^A-Z0-9.]) (?:(P|LT|ST)\s*)? (\d{3}) (?:/|\s)? (\d{2})? (?:\s*(ZR|R|D|B|-)\s*|\s+)
   (\d{2}(?:\.5)?) (?:\s*(C|LT)\b)? (?:\s*(\()?(\d{2,3})(?:/(\d{2,3}))?\s*(\()?([A-Z])(?:(\))|\b))?
   ```
4. **Table lookups**: `LoadIndexKG` (60–126) and `SpeedKMH` from `tables.go`, unchanged. An index or symbol outside the tables gives `null` plus `LOAD_INDEX_UNKNOWN` / `SPEED_SYMBOL_UNKNOWN`. Nothing is ever guessed.
5. **Leftover tokens**: flags come from an alias table:

   | Input tokens | Flags emitted |
   |---|---|
   | `XL`, `REINF`, `REINFORCED`, `EXTRA LOAD` | `XL` |
   | `RF` | `XL` + `RF` (ETRTO "reinforced") |
   | `RFT`, `ROF`, `SSR`, `ZP`, `ZPS`, `RSC`, `EMT`, `DSST`, `HRS` | `RFT` |
   | `M+S` | `M+S` |
   | `3PMSF` | `3PMSF` |
   | `C` suffix | `C` |

   Other leftover tokens:
   - `TL`/`TUBELESS` are ignored.
   - A second service description such as `(118N)` is ignored with `ALT_SERVICE_DESC_IGNORED`.
   - Anything else gives `UNRECOGNIZED_TEXT` and confidence ×0.9.
   - Without a `DOT` keyword, a lone trailing 4-digit group is taken as the date code, with `DOT_KEYWORD_MISSING` and confidence ×0.7.

**OCR repair is part of the regex.** `reSizeLoose` is the same pattern with every `\d` replaced by `[0-9OQILSBZGT]`. Letters are mapped to digits **only inside the captured digit groups** (width, aspect, rim, LI, LI2, DOT date). As a result:
- `116S` keeps its speed symbol `S`;
- `11ST` becomes LI 115 + `T`;
- `R1G` becomes rim 16;
- `ZR`, `DOT` and `XL` are never touched.

`best()` runs the strict parse first. The loose parse runs only when the strict parse is not complete and clean. The higher `plausibility` score wins. A repaired result carries `OCR_REPAIRED` and confidence ×0.8, so it always loses to an equally complete clean reading.

**Scorer for L2**: `NewScorer().Score(text, ref)`. `plausibility` adds up partial credit, then multiplies the sum by the parse confidence:

| Component | Weight |
|---|---|
| Size | 0.45 |
| LI in table | 0.15 |
| Speed in table | 0.15 |
| Valid, non-future DOT | 0.15 (0.05 for a bare week) |
| LI consistent with width | 0.10 |

"LI consistent with width" is a loose band, `LI ∈ [0.3·w+20, 0.3·w+65]`. It is a bonus only and never rejects. Size-only and DOT-only strings get partial scores, as the brief asks.

**Rulings and assumptions taken here** (the reviewer should check them):
- `205 55 16` without a construction letter is decoded as `R` with `CONSTRUCTION_ASSUMED` and confidence 0.8. Nearly all car tyres are radial; returning `null` is the alternative.
- `RF` emits both `XL` and `RF`. Schema `flags` already allows both. ETRTO uses RF/REINFORCED for extra-load.
- A pre-2000 3-digit DOT (`345`) gives `dot_week` 34, `dot_year` null and `PRE_2000_DOT`. The decade isn't encoded. `fields_confidence.dot` is 0.5, but overall confidence isn't lowered because it is a clean parse.
- `DOT_IN_FUTURE` and `DOT_WEEK_INVALID` lower the overall confidence to 0.3, since they most likely come from a mis-transcription.
- A bare `ZR` with no service description gives `speed_kmh` 240, `speed_open_ended` true and `speed_symbol` null, as the schema description says. Parentheses (`(95Y)`, `95(Y)`, `(95W)`) set `speed_open_ended` true.
- `185R14C` (aspect omitted) gives `aspect_pct` null and `ASPECT_OMITTED`. The nominal 80/82 isn't inferred.
- `ok` = width and rim decoded. DOT-only input gives `ok:false` but keeps the DOT fields, which is the partial result L2 needs.

## Capture protocol (receptionist)

L1 is text input, so there is no camera step. The intended UI is the masked field from ARCHITECTURE §4: `___/__ R__ ___X DOT ____`, decoded live through `POST /api/v1/decode/tyre`. The receptionist types what is on the sidewall, and spaces, case and a missing slash don't matter. Amber marks any field whose `warnings[]` is non-empty. **Not built here**: `web/src/lib/tyrecode.ts` (optional per the brief). The endpoint already works because `rodi-api` uses `tyrecode.NewDecoder()`. I checked this with a throwaway `httptest` call: HTTP 200 and the full `rodi.tyre.v1` for the brief example. That test was not kept, and the endpoint was not run against a live `rodi-api` with Postgres.

## Files changed

| File | Change |
|---|---|
| `internal/tyrecode/normalize.go` | **new**: normaliser and OCR look-alike table |
| `internal/tyrecode/decoder.go` | **new**: big regex, DOT block, flags, `NewDecoder`, `NewScorer` |
| `internal/tyrecode/scorer.go` | **new**: `plausibility` |
| `internal/tyrecode/scorer_test.go` | **new**: score ladder, near-miss ranking, determinism |
| `internal/tyrecode/measure_test.go` | **new**: OCR-confusion measurement (runs only with `L1_MEASURE=1`) |
| `internal/tyrecode/tyrecode.go` | stub `NewDecoder` removed (the interfaces are unchanged) |
| `internal/tyrecode/tyrecode_test.go` | `TestL1Cases` refactored into `runCaseFile`, plus `TestL1HardCases` |
| `testdata/l1/hard_cases.json` | **new**: 46 adversarial cases in the `cases.json` format |

**Shared-file changes:**
- `internal/grade/grade.go` → `l1FromJSON` now also accepts the `{"cases":[{"id","input"}]}` layout and an `input` key. Before this change, `rodi-grade l1 --in testdata/l1` (the directory) **failed with exit 2**, because `cases.json` is an object and not an array. The change is minimal and the existing grade tests stay green.
- No schema, API, `types.ts` or Makefile changes. No new Go dependencies.

## How to run

```bash
cd /home/claude/rodi/work/L1-A
go build ./... && go vet ./... && go test ./...          # all green
go run ./cmd/rodi-grade l1 --in testdata/l1 --out out/l1 --ref-date 2026-11-28
L1_MEASURE=1 go test -run TestMeasureOCRConfusion -v ./internal/tyrecode/   # robustness number
curl -s localhost:8080/api/v1/decode/tyre -d '{"text":"205/55 R16 91V DOT XXXX XXXX 3423","ref_date":"2026-11-28"}'
```

## Measured results (this build box, 2026-11-28)

| Measurement | Result |
|---|---|
| `testdata/l1/cases.json` (repo, 20 cases, 109 exact fields + 8 flag/warning checks) | **20/20 cases, 109/109 fields** |
| `testdata/l1/hard_cases.json` (own, 46 cases, 206 fields + 37 flag/warning checks) | **46/46 cases, 206/206 fields** |
| End-to-end through `rodi-grade l1 --in testdata/l1` (71 elements: cases + hard + codes.txt) | 69 ok, 2 `ok:false` (`garbage`, `dot-only`), **both intended**. 7 ms total |
| Grader output files vs JSON Schema `schemas/tyre.v1.json` (Draft 2020-12, python `jsonschema`) | 66/66 valid |
| Field check on the grader output files (independent Python checker) | 315/315 |
| Single-digit OCR confusion: every digit of every `cases.json` input replaced by its look-alike (`0→O 1→I 5→S 8→B 2→Z 6→G 7→T`) | **168/172 = 97.7 % decoded identically. 0 wrong answers with confidence 1.0.** |

The 4 OCR misses all fall on the two cases whose DOT is invalid by design (`DOT 3427` future, `DOT 5323` week 53). Repairing them gives a DOT that is still invalid, and that scores below "DOT unread". The size and service fields are still correct.

The hard set covers:
- **ZR**: bare, lower-case, `(95W)`, `Z R` split.
- **LT**: glued, spaced, dual 120/116, `LT 265/70 R17 121/118 R`.
- **C**: `104/102`, `R16 C` spaced, `185R14C` with no aspect, an alternative service description `(118N)`.
- **Reinforced**: `REINFORCED`, `REINF`, `Extra Load`, `RF`.
- **Glued tokens**: `94VXL`, `205/55R1691V`.
- **DOT dates**:
  - 3-digit pre-2000 DOT, also with an invalid week 54;
  - week 00;
  - `DOT3423`, `D0T`;
  - DOT before the size;
  - plant codes with digits;
  - DOT without the keyword.
- **Formatting**: no slash, no construction letter, dash separators, full-width digits, lower-case P-metric.
- **OCR look-alikes**: `2O5/5S R1G 9IV DOT 34Z3`, `116S` speed kept, `11ST`.
- **Extra text**: a brand prefix with digits (`Turanza T005`), trailing junk, garbage.
- **Out-of-table values**: LI 154/150, speed symbol `B`, a dual LI that isn't lower.

**Not measurable here:**
- The **private RODI L1 test set**. Its exact field names and expected values aren't known; for example, whether `age_years` is completed years or a year difference (ARCHITECTURE §10 Q4).
- **Real L2 OCR output.** No sidewall photos and no RapidOCR run here, so the Scorer's ranking power on real OCR noise is unmeasured. The only evidence is the synthetic confusion test and the near-miss ranking unit test.
- My expected values in `hard_cases.json` are **my reading of ETRTO**, not RODI ground truth. Example: whether a bare `ZR` should expose `speed_symbol: null`.

## Failure modes

- **Leftmost-match risk**: brand or model text containing three digit-like characters plus a gap and two more could match before the real size. Example: a hypothetical `T005 20 …`. The strict regex is preferred and a clean strict parse is never overridden, so the risk is mostly theoretical in the loose pass. It is untested on real brand lists.
- **Unsupported sizes**:
  - flotation sizes (`31x10.50R15LT`);
  - inch-width bias sizes (`6.00-16`);
  - motorcycle and agricultural markings;
  - old `VR`/`HR` in the size slot.

  These give `SIZE_UNPARSED` or a partial parse, never a wrong number with confidence 1.0.
- **Load index tables**: LI < 60 or > 126 gives `null` by design (the table rule). Truck tyres (`154/150L`) therefore lose kg.
- **Unusual speed symbols**: `A1–A8`, `B`–`G` and `Z` give `null` + `SPEED_SYMBOL_UNKNOWN`.
- **Unknown tokens**: any unknown trailing word lowers confidence to 0.9. Brand names *before* the size are skipped silently, but brand names *after* it are not.
- **DOT date selection**: the date is the last pure 3–4-digit token within 5 tokens after `DOT`. A 3-digit plant code followed by nothing would be read as a pre-2000 date.
- **Code shape**: `parse()` is one ~350-line function. It reads top-down by stage, but a reviewer may want it split into `parseDOT`, `parseSize` and `parseLeftovers`.

## Effort remaining (estimate)

| Task | Estimate |
|---|---|
| Merge into `repo/` and reconcile with options B/C (e.g. take B's tokenizer for L2 if it ranks real OCR better) | 1 h |
| Align with RODI's answer to Q4 (field names, age definition, DOT format) on Saturday morning | 0.5 h |
| `web/src/lib/tyrecode.ts` masked-input live preview (or just call the endpoint) | 1–2 h |
| Calibrate `plausibility` weights on real L2 OCR candidate lists once RapidOCR runs | 1–2 h |
| Optional: flotation/LT inch sizes and 2-digit-rim edge cases | 1 h |

## What the owner must do on the laptop

1. Copy `internal/tyrecode/*.go`, `testdata/l1/hard_cases.json` and the `l1FromJSON` hunk of `internal/grade/grade.go` into `repo/`, or let the reviewer pick from A/B/C. Then run `go test ./...`.
2. On Saturday at 09:00, ask RODI Q4: the input layout, the expected keys, and how age is defined. If they want "year difference", change only the `Age` call in `parse()`.
3. Run `rodi-grade l1` on any sample RODI provides, and add each mismatch as a case in `hard_cases.json` before changing the regex.
4. When L2 is live, dump the worker's OCR candidates for about 20 photos and check that `Score` ranks the true string first. Tune the weights in `scorer.go` if it doesn't.
