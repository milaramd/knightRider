# L1 — Option C: formal grammar (PEG combinators) + bounded-edit candidate enumeration

Code: `/home/claude/rodi/work/L1-C/` (private copy of `repo/`). `go build ./... && go vet ./... && go test ./...` all pass. gofmt is clean.

## 1. Approach

L1 is solved by a **formal PEG grammar** for tyre sidewall text, plus a **semantic layer**. The semantic layer handles:
- ETRTO table lookups;
- DOT ISO-week arithmetic;
- warnings;
- a plausibility score in [0,1].

L2 gets a **bounded repair search** on top. It enumerates edit hypotheses of a noisy string, aims them at the spans the grammar rejected, parses each one, and returns `[]Scored` ranked by `plausibility × 0.8^edit_cost`.

**pigeon vs combinators.** I used a ~140-line in-house parser-combinator engine (`peg.go`), not pigeon, for three reasons:
- There is no code-generation step and no build tool to install on Arch.
- The grammar stays readable Go.
- Named captures give **byte spans**, which is what the repair search needs ("where did the grammar fail?").

The semantics are classic PEG: ordered choice, greedy repetition, and `&`/`!` predicates. The grammar is written out in PEG notation at the top of `grammar.go`.

Design decisions:
- **The item level is order-free.** `Code <- (Size / Dot / Flag / Service / Ignored / BareDate / Junk)*`. OCR lines arrive in any order and partial crops (size only, DOT only) must parse. Order and completeness are judged by the scorer: there is a `FIELDS_OUT_OF_ORDER` penalty, and missing fields simply add no score.
- **The parser never repairs.** `Normalize` only does case folding, unicode separators, whitespace, and dots that are not decimal points. Every content change (O→0 etc.) is an explicit, costed edit in the search, so repairs are visible in `Scored.Edits` and lower the confidence.
- **L1 vs L2 repair policy.**
  - `Decode` (L1, transcribed text) searches repairs only when the literal parse has a *syntax* hot spot **and** is missing a size, service description or DOT date. The winner must contain a size. Well-formed but out-of-set values (DOT week 53 in a 52-week year, DOT in the future, LI 59) are reported as warnings and never "fixed".
  - `Candidates` (L2) also aims edits at those semantic hot spots (`SemanticRepairs: true`).
- **No guessing.** Load and speed values come only from `tables.go`. An unknown LI gives `load_kg: null` plus `LOAD_INDEX_UNKNOWN`. The search has no "insert a speed symbol" edit, so a deleted speed letter stays missing.

## 2. Capture protocol (receptionist)

L1 has no camera step. Text comes from:
- (a) the grader's input file;
- (b) the receptionist typing what they read, or correcting L2 output.

For (b): `POST /api/v1/decode/tyre {"text": "...", "ref_date": "YYYY-MM-DD"}` returns `rodi.tyre.v1` in about 0.1 ms for clean text, so the UI can decode on every keystroke. Amber means `REPAIRED` or `confidence < 1`. Red means a semantic warning (`DOT_IN_FUTURE`, `DOT_WEEK_INVALID`, `LOAD_INDEX_UNKNOWN`). Steps: type the size line, type the 4 DOT digits, glance at the decoded card (kg, km/h, age), and confirm. The optional TS port `web/src/lib/tyrecode.ts` was **not** written. The UI should call the endpoint.

## 3. Algorithm

1. **Normalize** (`normalize.go`): uppercase ASCII. Unicode slashes and dashes map to `/` and `-`. `|` and `!` are kept for the search. `.` is kept only between digits. All other characters become a space, and spaces are collapsed.
2. **Parse** (`grammar.go`). Rules:
   - `Size`: three alternatives, `205/55 R16` · `20555R16` / `205 55 R16` (`SIZE_SEPARATOR_MISSING`) · `205 55 16` (`CONSTRUCTION_ASSUMED_R`). Plus `P`/`LT` prefix, `C` suffix and `ZR`.
   - `Service`: `91V`, `91 V`, `109/107R`, `(95Y)`, `95(Y)`. The speed symbol may be glued to a flag (`94WXL`).
   - `Dot`: `DOT` + up to 6 plant/size groups + a 4-digit date, or the 3-digit pre-2000 code `WWY`.
   - `Flag`: XL/EXTRA LOAD/REINFORCED→XL, RFT/RUNFLAT/ROF/SSR/ZP/EMT/DSST→RFT, RF, M+S/M/S/MS→M+S, 3PMSF.
   - `BareDate`: a 4-digit group after the size/service, read as the date (`DOT_PREFIX_MISSING`).
   - `Junk`: a run of digits, a run of letters, or one byte. It is skipped but becomes a **hot spot**.
3. **Interpret** (`decoder.go`): fields → `TyreResult` (`manufactured_on` = Monday of the ISO week; `age_years`/`age_months` at `--ref-date`), warnings, and a plausibility score:
   - size 0.40, service 0.25, DOT date 0.15;
   - LI–width consistency +0.10. This is an empirical band, `LI ≈ 0.3·W + 29 + 0.15·(AR−55)` (+12 for C/LT), max |error| 6.75 on the 45 hand-listed common sizes in `gtExtra`. It is used only as a ranking bonus, never to fill a value;
   - +0.10 when size and service are both present and clean;
   - −0.12 per out-of-set value (width not 125–395 ending in 5, aspect not a multiple of 5, rim not 10–24, LI not in the table);
   - multiplied by `0.6 + 0.4·coverage`, where coverage is the share of non-junk characters.

   Every semantic failure records its span as a semantic hot spot.
4. **Candidates** (`scorer.go`):
   - **Stage 1, confusion combos.** All combinations of OCR confusion substitutions at confusable bytes inside hot spots (`O Q D U→0`, `I | ! J L→1`, `I |→/`, `S→5`, `B→8`, `Z→2`, `G→6`, `A→4`, `T→7`, and the reverse digit→letter for `DOT`/flags/speed). Fewest substitutions first, capped at 1024. Cost 0.25 each.
   - **Stage 2, generic beam.** Beam width 12, with the literal string always in the first frontier. At most k = 2 generic edits (cost 1.0): delete a byte, insert a digit next to a digit, or substitute a digit (semantic hot spots only). Separator edits cost 0.5: insert/delete a space, insert `/` between digits. Further confusion substitutions are allowed. Every node re-derives its own hot spots from its own parse. Total budget: cost 2.5.
   - Every visited string is parsed and scored. Results are deduplicated on the canonical form (e.g. `205/55 R16 91V XL DOT 3423`) and sorted by score, then cost, then text. The output is deterministic (tested).
5. **Interfaces for L2:**
   - `Candidates(text string, ref time.Time) []Scored`
   - `CandidatesWith(norm string, Options) []Scored`
   - `Scored{Text, Normalized, Score, Plausibility, Cost, Edits[], Result}`
   - `NewScorer().Score(text, ref)`: best repair and its score; satisfies `Scorer`.
   - `ScoreExact(text, ref)`: plausibility without repairs.

   Fields carry `fields_confidence{size, load_speed, dot}` for per-field voting. Because the grammar is order-free, L2 can feed `strings.Join(ocrLines, " ")`.

   Deviation from the brief: `Candidates` takes `ref`, because DOT future/age checks need a fixed date to stay deterministic.

## 4. Files changed (all in `work/L1-C/`)

| File | Change |
|---|---|
| `internal/tyrecode/peg.go` | new: PEG combinator engine |
| `internal/tyrecode/grammar.go` | new: grammar + item parser with spans |
| `internal/tyrecode/normalize.go` | new |
| `internal/tyrecode/decoder.go` | new: semantics, warnings, plausibility, canonical form, `NewGrammarDecoder` |
| `internal/tyrecode/scorer.go` | new: `Candidates`, `CandidatesWith`, `Options`, `Scored`, `NewScorer`, `ScoreExact` |
| `internal/tyrecode/tyrecode.go` | `NewDecoder()` now returns `NewGrammarDecoder()` (stub removed). Interfaces untouched. |
| `internal/tyrecode/decoder_test.go` | new: 40 adversarial strings, scorer ordering, candidate top-1, determinism, never-guess-LI |
| `internal/tyrecode/eval_test.go` | new: noise model + ranking eval (env-gated) + regression floor + benchmarks |

**Shared-file changes: none.** No schema, Makefile, routes, client or go.mod changes, and no new dependencies.

## 5. How to run

```bash
cd work/L1-C
go test ./internal/tyrecode                     # cases.json (20) + adversarial (40) + regression floor
go run ./cmd/rodi-grade l1 --in testdata/l1/codes.txt --out out/l1 --ref-date 2026-11-28
RODI_L1_EVAL=1 go test ./internal/tyrecode -run TestCandidateRankingEval -v -count=1 -timeout 60m
#   options: RODI_L1_EVAL_LEVELS=1,2  RODI_L1_EVAL_PER=10  RODI_L1_EVAL_MISSES=1 (logs misses)
go test ./internal/tyrecode -run XXX -bench . -benchtime 200x
```

## 6. Measured results

**On repo data.**
- `testdata/l1/cases.json`: **20/20 cases pass**, every expected field and warning.
- `testdata/l1/codes.txt`: 5/5 `ok`, one JSON per element.
- 40 adversarial strings (`205/55R1691V`, `205 55 16`, `DOT3423`, `R16C`, `LT245/75R16 120/116S`, `91 V`, lowercase, O/0, trailing junk, brand prefix, `95(Y)`, `EXTRA LOAD`, `DOT EJ 3H 8C9X 3423`, fullwidth slash, …): **40/40**.

**Candidate ranking on noisy variants.** Ground truth is 63 codes: 18 from `cases.json` (the 2 deliberately invalid DOT cases are excluded because they test warnings, not readings) plus 45 common EU sizes, half with seeded DOT dates. Each code got 10 seeded noisy variants per noise level Nk, where k = number of noise ops (2,520 strings). Hits are exact matches on the full canonical form (size, LI(s), speed, flags, DOT date).
- **In-model** ops have a matching repair: OCR confusion, dropped space, slash read as `1`/`I`/`|`, split token, lowercase + punctuation.
- **Out-of-model** ops (prefixed `OUT:` in the tables) do not: random digit substitution, random deletion, duplicated byte, random letter insertion. A variant counts as out-of-model if any one of its ops is.

"Exact parse" is the grammar alone with no search. "L1 Decode" is the conservative L1 policy.

| set | n | exact parse top-1 | L1 Decode top-1 | **Candidates top-1** | **Candidates top-3** |
|---|---|---|---|---|---|
| N1 in-model | 349 | 37.2% | 94.6% | **97.7%** | **100.0%** |
| N1 out-of-model | 281 | 21.4% | 50.2% | 58.0% | 69.4% |
| N2 in-model | 239 | 10.9% | 88.3% | **95.4%** | **98.7%** |
| N2 out-of-model | 391 | 7.2% | 36.6% | 46.3% | 63.2% |
| N3 in-model | 134 | 9.0% | 82.1% | 85.1% | 93.3% |
| N3 out-of-model | 496 | 2.4% | 28.0% | 38.7% | 53.8% |
| N4 in-model | 73 | 5.5% | 65.8% | 71.2% | 83.6% |
| N4 out-of-model | 557 | 1.3% | 23.2% | 30.2% | 43.4% |
| **all N1** | 630 | 30.2% | 74.8% | **80.0%** | **86.3%** |
| **all (N1–N4)** | 2520 | 11.1% | 49.6% | 57.1% | 68.3% |

Single noise op (N1), Candidates top-1 / top-3:
- confusion 100/100;
- slash misread 100/100;
- dropped space 96.6/100;
- split token 94.4/100;
- case + punctuation 95.1/100;
- `OUT:letter-ins` 89.4/100;
- `OUT:dup` 69.2/90.8;
- `OUT:delete` 41.8/51.9;
- `OUT:digit-sub` 36.6/40.8.

**Runtime.** Measured on this build box: 2 vCPU with a **load average of 13–18 from parallel agents**, so the absolute numbers are inflated, probably several times. Treat them as upper bounds.

| Call | Time |
|---|---|
| `Decode` of a clean code | 0.04 ms |
| `Candidates` on a clean code | 0.007 ms (no hot spots, so no search) |
| `Candidates` on noisy input, benchmark (1 op / 2 ops / 4 ops) | 30 / 29 / 56 ms per call |
| `Candidates` across the eval, mean / p50 / p95 / max | 54 / 26 / 208 / 638 ms |
| N1 alone, mean / p95 | 20 / 83 ms |

**Not measurable here:**
- Real OCR strings from RapidOCR on sidewall photos. There are no sidewall photos in `_input`, and the worker has no OCR extras installed. The noise model is synthetic and was written by the same agent that wrote the repair table. The in-model numbers are therefore optimistic by construction. The out-of-model rows are the honest lower bound.
- The real L2 score after cross-variant voting.
- The grader's exact L1 input format (§10 Q4).

## 7. Failure modes

- **Information-destroying OCR errors.** A digit substituted into another *valid* value (`R16→R19`, `94W→91W`), or a deleted digit (`9H`, `R1`). The grammar cannot know, so top-1 is the literal reading or an arbitrary valid neighbour. Fix in L2: vote across the 12 OCR variants, and use LI–width consistency only as a tiebreak.
- **Ambiguous glyph vs. extra glyph.** `915V` gives `91S` first (one cheap confusion) and `91V` second (one deletion). The truth is in the top-3.
- **A missing speed symbol or flag is never invented** (`87` → no service; `XL FT` → `XL`). This is by design.
- **Unsupported formats.**
  - Flotation sizes (`31x10.50R15LT`).
  - Old numeric sizes (`6.00-16`, `165R13` without an aspect, `195R14C`).
  - `VR`/`HR` in-size speed markings (`205/55 VR16`).
  - Truck rims (`17.5`, `22.5`): these parse, but the LI table stops at 126.

  All of these return `SIZE_UNPARSED` or `LOAD_INDEX_UNKNOWN` and never a guess.
- **`RF` is ambiguous.** It means "reinforced" (≈XL) on EU tyres, but some brands use it for run-flat. It is emitted as `RF`, unchanged.
- **Construction is assumed R** when a code like `205 55 16` has none. It is flagged with `CONSTRUCTION_ASSUMED_R` and confidence 0.8.
- **The pre-2000 3-digit DOT** is accepted for L1, as `cases.json` requires. In `Candidates` it is treated as a semantic hot spot, because a lost digit is likelier in 2026.
- **Search cost grows with noise** (p95 ~0.2–0.3 s at 3–4 ops under load). Fine for L2, since processing time isn't scored. Tighten with `Options{Beam: 6, MaxConfusionSet: 256}` if needed.
- **The test suite takes about 13 s under load**, because of the eval regression floor (126 noisy strings). It can be gated behind `-short` if it annoys.

## 8. Effort remaining (estimates)

| Item | h |
|---|---|
| Tune edit costs and confusion table on **real** RapidOCR output from Saturday's sidewall photos (re-run the eval with real strings) | 2 |
| L2 voting helper: run `Candidates` per OCR variant, then field-wise weighted vote using `fields_confidence` | 2 (L2 owner) |
| TS live-decode UI (amber/red chips) calling `/decode/tyre` | 1.5 |
| Extra formats (`VR` in-size speed, `165R13`, flotation) only if RODI's L1 set contains them | 1–2 |
| Gate the eval floor behind `-short`, plus README section | 0.5 |

## 9. Owner to-do on the laptop

1. Merge `internal/tyrecode/{peg,grammar,normalize,decoder,scorer}.go`, the two test files, and the `NewDecoder` line in `tyrecode.go`. No other files.
2. Ask RODI Q4 (§10): the line format, whether the full DOT is included, and the age convention. If they expect "2026 − 2023 = 3" instead of completed years, change `Age` usage in `decoder.go:setDate`.
3. Saturday: dump 50–100 raw RapidOCR strings with hand-typed truth into `testdata/l2/ocr_lines.jsonl`. Add a loader to `eval_test.go` and re-measure top-1/top-3 on real noise. Adjust the `confusions` map and the costs only if the real error distribution differs.
4. Run `make grade LEVEL=l1 IN=<their file>` on the grader's sample as soon as you get it.
