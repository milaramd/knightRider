# L1 — Option B: hand-written tokenizer + field state machine

Code: `/home/claude/rodi/work/L1-B/` (a copy of `repo/`; the canonical repo is untouched).
Status: `go build ./... && go vet ./... && go test ./...` are green. `rodi-grade l1` runs on all sample sets. Outputs validate against `schemas/tyre.v1.json` (1,811 files, 0 invalid).

## 1. Approach

A deterministic parser in pure Go, with no regex and no dependencies. Free text is normalised and tokenised. Then **independent field readers** run in a fixed order: SIZE → SERVICE (load index and speed) → DOT → FLAGS. Each reader:

- enumerates a few candidate readings at each token start: slot-typed OCR repair, a missing or extra separator, glued fields;
- scores each candidate on validity and the number of repairs;
- keeps the best candidate and **masks the runes it used**.

A field that fails leaves the other fields alone, so partial input gives partial output. Whatever alnum text is left at the end is junk. It is reported, never guessed into a field. The same parse feeds the `Scorer`, so the L1 decoder and the L2 candidate ranker cannot drift apart (ARCHITECTURE ruling #4).

## 2. Capture protocol (receptionist)

L1 has no camera step.
- **Grading path:** `rodi-grade l1` reads the codes from a file.
- **Manual fallback in the app:** the receptionist types the sidewall code into a single free-text field, in any format. The UI calls `POST /api/v1/decode/tyre` on each keystroke (debounced) and shows the decoded fields live. Amber marks any field whose `fields_confidence` is below 1 or that carries a warning.
- **Receptionist time:** under 15 s per tyre is an **estimate**, not measured. The parser accepts spaces or no spaces, lowercase, and `O`/`0` slips, so no masked keypad is needed.

## 3. Algorithm

**Normalise** (`normalize.go`):
- Fold to upper-case ASCII. Fullwidth forms, Unicode slashes and dashes, `\` → `/`. `|` and `!` → `I` (the digit slot then reads 1). `,` → `.` (so `17,5` reads as 17.5). `❄` → `3PMSF`.
- Every other character becomes a space.

**Tokenise:** maximal runs of `[A-Z0-9]` plus single symbol tokens (`/ ( ) + - . &`), each with a `spaceBefore` flag. Field start positions are every token start plus every letter→digit change inside a token. The second rule catches glued starts such as `P215`, `X205/…` and `XL91V`.

**Slot-typed confusion tables:**

| Slot | Accepted misreads (each one counts as a repair) |
|---|---|
| digit (width, aspect, rim, LI, DOT date) | `O Q D→0`, `I L→1`, `Z→2`, `A→4`, `S→5`, `G→6`, `T→7`, `B→8` |
| letter (construction, speed, flags, DOT keyword) | `0→O`, `1→I/L`, `2→Z`, `4→A`, `5→S`, `6→G`, `7→T`, `8→B`, `VV→W` |

A digit slot also tolerates **one** space inside a number (`2 05`, `R1 6`), and that counts as a repair too. A repaired value always needs at least one real digit somewhere in the anchored group. The `/` and the `R` are the anchors that allow a fully repaired width or rim.

**State machine (fields in order):**

1. **SIZE**: `[P|LT] WWW (/ | - | misread 1/I/L/7 | space | nothing) AA [ZR|R|D|B|-] RR[.5] [C|LT]`.
   - Missing aspect → `ASPECT_OMITTED`.
   - Missing construction → `R` with `CONSTRUCTION_INFERRED` and a penalty.
   - Validity: width 115–395 ending in 5, aspect 25–95 in steps of 5, rim 10–24 or a known `.5` rim. A near miss gives an `*_UNUSUAL` warning and a penalty; anything further out is rejected.
   - If no whole size is found, **`splitSize`** recovers the subfields separately: a `WWW/AA` anchor plus a `(Z)R RR` group. This handles junk such as `225/45 K9X ZR17` and raises `SIZE_SPLIT`.
2. **SERVICE**, read right after the size end:
   - `[(] LI[/LI2] speed [)]`, with LI of 2 or 3 digits.
   - A speed letter after a space must stand alone (`115 T`). `11T M+S` must not yield speed `M`.
   - A trailing digit that is a speed-letter misread is accepted (`915` → 91S).
   - LI not in the table → `load_kg: null` + `LOAD_INDEX_UNKNOWN`.
   - Parentheses → `speed_open_ended: true`. A bare `ZR` with no service gives 240 km/h, open-ended, plus `SPEED_FROM_ZR`.
3. **DOT** with keyword: OCR-tolerant `DOT` (`D0T`, `DO7`, `0OT`, `DOI`, …), glued or not.
   - The payload runs until a flag word or for at most 5 pieces.
   - Date code, in order of preference: the rightmost 4-digit piece; then two adjacent short pieces that join to 4 digits (`34 23`); then a 3-digit code (→ `PRE_2000_DOT`, week only).
   - Pieces longer than 4 characters (`XXXXXXXX3423`) are tried on their last 4 characters.
4. **SERVICE fallback** anywhere still unused, with a stricter threshold. This covers service-only strings such as `91V`.
5. **FLAGS:**
   - Dictionary: `XL`, `EXTRA LOAD`, `REINF(ORCED)` → XL; `RF`; `RFT`, `RUN FLAT`, `ROF`, `SSR`, `ZP`, `RSC`, `EMT`, `DSST` → RFT; `M+S`, `M/S`, `M&S`, `MS` → M+S; `3PMSF`.
   - Letter-slot repair is applied (`X1` → XL, `M+5` → M+S).
   - Glued chunks are segmented (`XLRFT`, `XL3PMSF`).
   - A `C` class suffix also adds the flag `C`.
6. **DOT without keyword:** the last unused piece, if it is 4 real digits with week 01–53 and comes after the size. It gets `DOT_KEYWORD_MISSING` and DOT confidence −0.3. An ECE mark such as `E4 0212345` is not taken.
7. **JUNK:** leftover alnum pieces → `JUNK_IGNORED`. `TUBELESS`, `TL`, `TT` and `RADIAL` are ignored without a warning.

**Dates:** `manufactured_on` is the Monday of the ISO week. `age_years`/`age_months` are completed periods at `--ref-date` (existing `dot.go`). An invalid week gives `DOT_WEEK_INVALID`. A future date gives `DOT_IN_FUTURE`. Age is null in both cases.

**Confidence:**
- `fields_confidence.{size, load_speed, dot}` = 1 − 0.1 × repairs − structural penalties.
- Overall = the weakest decoded field, ×0.5 if the size is missing, ×0.8 if the service is missing, −0.05 per repaired flag, −0.05 per junk piece (capped at −0.1).
- Clean input = 1.0 (tested). The brief's `205/55R1691V` gives 0.95, because a missing space counts as a repair.

**Scorer** (for L2):
- score = 0.5·size + 0.3·load_speed + (0.2 if the DOT is valid, else 0.05)·dot.
- +0.03 if the LI fits the width band (0.30·w+10 … 0.30·w+60), −0.10 if it does not. This band catches `91`↔`19` swaps.
- × (1 − 0.5 · junk runes / all alnum runes).
- Measured ordering:

| Input | Score |
|---|---|
| full | 1.00 |
| repaired | 0.90 |
| no DOT | 0.83 |
| junky | 0.82 |
| implausible LI | 0.64 |
| size only | 0.50 |
| DOT only | 0.20 |
| garbage | 0.00 |

## 4. Files changed

| File | Change |
|---|---|
| `internal/tyrecode/normalize.go` | **new**: normaliser, lexer, slot confusion tables |
| `internal/tyrecode/decoder.go` | **new**: field readers, state machine, `build()`, `Decode` |
| `internal/tyrecode/scorer.go` | **new**: `Score`, LI/width plausibility |
| `internal/tyrecode/tyrecode.go` | the `NewDecoder()` stub replaced with `NewParser()`; added `NewScorer()`. Signatures unchanged. |
| `internal/tyrecode/decoder_test.go` | **new**: adversarial runner, clean confidence, determinism, scorer ordering, benchmark |
| `internal/tyrecode/noise_test.go` | **new**: seeded OCR-noise generator and robustness table |
| `testdata/l1/adversarial.json` | **new**: 48 hand-written cases (same format as `cases.json`) |

Shared-file changes: **none**. Schema, Go structs, `types.ts`, grade, API and Makefile are untouched. New warning codes need no schema change, because `warnings` is a free string array: `OCR_REPAIRED`, `CONSTRUCTION_INFERRED`, `ASPECT_OMITTED`, `WIDTH_UNUSUAL`, `ASPECT_UNUSUAL`, `RIM_UNUSUAL`, `SIZE_SPLIT`, `SERVICE_UNPARSED`, `SPEED_SYMBOL_MISSING`, `SPEED_FROM_ZR`, `LOAD_INDEX_IMPLAUSIBLE`, `DOT_KEYWORD_MISSING`, `DOT_DATE_UNPARSED`, `JUNK_IGNORED`, `EMPTY_INPUT`.

Not done: `web/src/lib/tyrecode.ts` (optional per the brief). The live preview can call `POST /api/v1/decode/tyre`, which now works. Smoke-tested with `RODI_NO_DB=1`: `2O5/55R1691VXL D0T 34Z3` → `205/55 R16 91V XL DOT 3423`.

## 5. How to run

```bash
cd /home/claude/rodi/work/L1-B
go test ./internal/tyrecode -v -run 'L1Cases|Adversarial'        # 20 + 48 cases
go test ./internal/tyrecode -v -run TestNoisyVariants             # robustness table
RODI_NOISY_FAILURES=1 go test ./internal/tyrecode -v -run Noisy   # + every failing variant
RODI_WRITE_NOISY=/tmp/noisy.csv go test ./internal/tyrecode -run Noisy   # export variants
go run ./cmd/rodi-grade l1 --in testdata/l1/codes.txt --out out/l1 --ref-date 2026-11-28
go run ./cmd/rodi-grade l1 --in /tmp/noisy.csv --out out/l1-noisy --ref-date 2026-11-28
go test -bench Decode ./internal/tyrecode
```

Note: `rodi-grade` cannot read `cases.json` or `adversarial.json` directly, because they are objects with a `cases` key. Convert them to `id,text` CSV first, as was done for the measurements below.

## 6. Measured results (on this build box, 2026-11-28)

**Given cases.** `testdata/l1/cases.json`: **20/20 cases, 117/117 field checks**. Measured both through `go test` and through `rodi-grade l1` → per-element JSON → checker script.

**Adversarial set.** `testdata/l1/adversarial.json`: **48/48 cases, 182/182 checks**. It covers every example the brief lists: `205/55R1691V`, `205 55 16`, `DOT3423`, `R16C`, `LT245/75R16 120/116S`, `91 V`, lowercase, `O`/`0`, trailing junk. It also covers glued flags, a split DOT, `(DOT 3423)`, fullwidth text, a 17.5" rim, an LI outside the table, ECE-mark junk and empty input. The two `ok:false` outputs are the intended ones (`garbage`, `empty`).

**Schema.** 1,811 outputs from `rodi-grade` were validated with `jsonschema` against `schemas/tyre.v1.json`: 0 invalid.

**Speed.** 28 µs per decode (benchmark, 2 CPUs). `rodi-grade` processes 1,738 elements in 0.5–2.1 s across runs, I/O included (mostly file writes).

**Noisy OCR-like variants.**
- Corpus: 30 clean bases (the 20 case inputs plus 10 extra clean codes) × 15 transforms × up to 5 variants, with seed 20261128. That gives 1,738 variants.
- Ground truth is the decode of the clean string. For 20 of the 30 bases that decode is checked by `cases.json`; the other 10 were checked by eye.
- "Wrong" means a non-null value that differs from the ground truth. Null (abstaining) is not counted as wrong.

| Transform | n | All fields exact | Size | Load + speed | DOT | Flags | Wrong value | Wrong with conf ≥ 0.9 |
|---|---|---|---|---|---|---|---|---|
| digit→letter ×1 | 129 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| digit→letter ×2 | 146 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| letter→digit ×1 | 45 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| drop one space | 80 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| drop all spaces | 30 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| junk at ends | 140 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| junk between fields | 144 | 97.9% | 97.9% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| slash misread/dropped | 106 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| random case | 115 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| space inside number | 106 | 99.1% | 100.0% | 100.0% | 99.1% | 100.0% | 0 | 0 |
| combo: conf + drop space + junk | 149 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| combo-hard: conf ×2 + no spaces + junk + case | 150 | 100.0% | 100.0% | 100.0% | 100.0% | 100.0% | 0 | 0 |
| **in-model total** | **1340** | **99.7%** | 99.8% | 100.0% | 99.9% | 100.0% | **0** | **0** |
| OOM digit↔digit (3/8, 1/7, 5/6, 0/8) | 124 | 0.8% | 38.7% | 75.8% | 87.1% | 99.2% | 98 | 50 |
| OOM delete one char | 137 | 27.0% | 54.0% | 81.8% | 92.7% | 94.9% | 15 | 0 |
| OOM duplicate one char | 137 | 24.1% | 51.1% | 80.3% | 92.0% | 94.9% | 32 | 1 |

How to read this table honestly:

- **The in-model rows are close to perfect by construction.** I wrote both the noise generator and the repair tables, and they share one confusion model. These rows show that the repair rules work. They are **not** an estimate of accuracy on real OCR output.
- **The out-of-model (OOM) rows are the honest stress test.** A digit→digit swap that still produces a valid code is undetectable for any L1 grammar: `205/55` → `205/65`, `91` → `97`, `R16` → `R15`. Those are the 50 confidently wrong outputs. Implausible swaps are flagged: `206` gives `WIDTH_UNUSUAL` (confidence 0.8), `795` and `R76` are rejected (null), and `38` gives `LOAD_INDEX_UNKNOWN` + `LOAD_INDEX_IMPLAUSIBLE`.
- **This is the main limit for L2.** L2 must vote across OCR variants and crops (ARCHITECTURE §4). It must not trust one string, even when `Score` is high.

The first iteration measured 84.6% in-model exact. The fixes that took it to 99.7% were:
- relaxing real-digit minimums when `/` or `R` anchors the group;
- gap-tolerant digit reads;
- the split-size recovery;
- glued-flag segmentation;
- the spaced slash misread (`205 1 55`).

**Could not be measured here:**
- **Real transcriptions from RODI.** We don't have their private L1 test set or its exact expected keys and rounding.
- **Real OCR output.** L2 is not built and there are no sidewall photos on this box. So there is no real OCR confusion distribution, and the OOM rows are synthetic too.
- **Receptionist typing time.**

## 7. Failure modes

1. **A plausible digit swap** (`55`↔`65`, `91`↔`97`, `15`↔`16`) is accepted with confidence 1.0. Only an outside cross-check can catch it: L2 voting, or a second tyre on the same axle.
2. **Junk inside the size** before the slash (`205 E4 / 55`) loses width and aspect. The rim is still recovered (`SIZE_SPLIT`, confidence ≤ 0.5).
3. **`SPEED_FROM_ZR`** reports 240, open-ended, when the service description is unreadable. This is true by the ZR definition, but a grader expecting the printed symbol (e.g. W = 270) marks it wrong.
4. **`CONSTRUCTION_INFERRED`**: `205 55 16` → `R`. This is a deliberate choice, since almost all current tyres are radial. It is flagged and lowers confidence. If RODI expects null, flip one line in `sizeAt`.
5. **Load indices outside 60–126** (truck / big LT, e.g. 135/133, 156/150) → `load_kg: null`. This follows the rule never to guess values that are not in the table.
6. **A deleted leading `D` in `DOT`** (`OT 345`) is not recognised as a keyword. That is deliberate: a fuzzier keyword match would start eating plant codes.
7. **A 4-digit ECE/plant code as the last piece** with no `DOT` keyword can be read as a date if its week is 01–53. It is flagged `DOT_KEYWORD_MISSING` and DOT confidence drops to 0.7.
8. **No full Spanish/Catalan words** for flags (e.g. "carga extra"). These are easy dictionary additions if RODI transcribes that way.

## 8. Effort remaining (estimates)

| Item | Hours |
|---|---|
| Merge into `repo/` + review | 0.5 |
| Adjust to RODI's answers to Q4 (input layout, DOT form, age definition, expected keys) | 0.5–1 |
| Extend the LI table above 126 with a cited ETRTO source | 0.5 |
| L2 helper: a field-wise merge of several partial `Score` results (size from line A, DOT from line B). Not built here; `Score` already returns per-field partials and `fields_confidence`. | 2 |
| Optional TS port for an offline live preview (or keep calling the API) | 2–3 (or 0) |

## 9. What the owner must do on the laptop

1. Copy the 7 files from §4 into `repo/`, then run `go test ./...`.
2. Saturday 09:00, ask RODI Q4 (ARCHITECTURE §10): one code per line or per file, full DOT or date only, and completed years vs. year difference for age. Then run the given L1 examples through `rodi-grade l1` and compare.
3. If RODI's L1 file is a JSON object (like our `cases.json`), add that shape to `grade.l1FromJSON`. That is a shared file, so do it only if needed.
4. Decide policy items 3 and 4 in §7 once RODI's expected output is known.
