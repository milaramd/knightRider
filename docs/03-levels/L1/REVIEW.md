# L1 review: decode transcribed tyre code

**Decision: hybrid.**
- The **L1 decoder is option B** (tokenizer + field state machine), with fixes found by cross-testing.
- **L2 gets option C's bounded-edit enumerator.** Every candidate it proposes is **re-judged by B's parser**, so the values L2 can emit are exactly what L1 decodes: one grammar for values (ARCHITECTURE ruling #4). C's PEG grammar is kept only as the search heuristic that decides where to try edits.
- Option A contributes its hard-case set, its single-digit OCR corpus and two policies (unknown speed symbol, pre-2000 invalid week).

Merged code: `work/L1-REVIEW/`. Patch: `docs/03-levels/L1/merged.patch`; it applies cleanly with `patch -p0` on a fresh copy of `repo/`, and the patched tree is identical to `work/L1-REVIEW/internal`.
Green in `work/L1-REVIEW`:
- `go build ./... && go vet ./... && go test ./...`;
- gofmt clean;
- 4,609 `rodi-grade` outputs (159 case-set elements, the 20 `cases.json` elements again with `--age-mode calendar`, and 4,430 noise elements), all valid against `schemas/tyre.v1.json` (Draft 2020-12, python `jsonschema`): 0 invalid.

Web and worker are untouched, so no tsc, vite or pytest run was needed.

## 1. How the options were compared

The options' own suites were re-run first: A, B and C are all green. Their docs' numbers reproduce on the same inputs:
- A: 168/172 single-digit OCR variants;
- B: 99.7 % in-model;
- C: top-1 and top-3 in the same range as its table.

For the cross-test I copied each option's package unchanged into one scratch module, `work/L1-XTEST/internal/l1x/{a,b,c,m}` (`m` is the merged result). The harness is `work/L1-XTEST/cmd/l1x`. That module is scratch and is **not** in the patch.

Normalisation:
- **Identical inputs.** All case sets are in `cases.json` format.
  - C's 40 adversarial strings (Go literals with a canonical-string expectation) were converted to field expectations by decoding each canonical string with A, B and C. All three agreed except on `91V`, which A does not decode; that one was set by ruling (partial strings must decode, per the brief).
  - The three noise generators (A's exhaustive digit→letter, B's 15 transforms, C's 1–4 random ops with seed 42) were run once and frozen to JSONL. All 4,430 strings are identical to the options' own runs: 172 / 1,738 / 2,520.
- **Identical judge.**
  - Case sets compare the `expect` keys plus `flags_include`.
  - Noise sets compare 19 graded fields: class, width, aspect, construction, zr, rim, LI, LI2, kg, kg2, speed symbol, km/h, open-ended, DOT week/year, manufactured_on, age years/months, and the sorted flags.
  - Noise truth = decode of the clean string. **A, B and C agreed on all 72 truths, field by field.**
- **Excluded from scoring**, because they are implementation-specific and no exact-match grader can expect our values: `confidence`, and `warnings` codes. Warning codes are still tested inside the merged suite.
- **"High-confidence wrong"** = a non-null value that differs from the truth while `confidence ≥ 0.9`. Null (abstaining) is not wrong.
- **Expectation conflicts between the options' own sets** were settled by the rulings in §4 before scoring. The same expectations were applied to every option.
- **Timing:** best of 3 passes over all 4,584 inputs per option. The box had 2 vCPU at load ~9, so absolute numbers are upper bounds; the ratios are what matter.

## 2. Results (measured here, 2026-11-28, ref date 2026-11-28)

### 2.1 Case sets: 154 cases, 1,125 checks

| set | n | A exact / field | B exact / field | C exact / field | **Merged** exact / field |
|---|---|---|---|---|---|
| repo `cases.json` | 20 | 100 / 100 % | 100 / 100 % | 100 / 100 % | **100 / 100 %** |
| A `hard_cases.json` | 46 | 97.8 / 99.5 % | 93.5 / 98.1 % | 89.1 / 93.9 % | **100 / 100 %** |
| B `adversarial.json` | 48 | 75.0 / 81.6 % | 100 / 100 % | 85.4 / 92.0 % | **100 / 100 %** |
| C adversarial (converted) | 40 | 97.5 / 99.4 % | 97.5 / 99.7 % | 100 / 100 % | **100 / 100 %** |
| **all cases** | 154 | 90.9 / 96.9 % | 97.4 / 99.5 % | 92.2 / 97.7 % | **100 / 100 %** |
| high-confidence wrong | | 0 | 0 | 0 | 0 |

Each option is strongest on its own set. The cross-set misses show the real gaps:
- **A** fails 12 of B's 48:
  - `91V` alone, `DOT3423` (ok:false), `195/65 R15 915`, `225/45 2R17`, `205155 R16`, `205/5516 91V`, `…91VXLDOT3423`, `M+5`, `X1`, `91VV`, `❄`, `(DOT 3423)`.
- **B** fails 4:
  - `205-55-R16` loses width and aspect;
  - `95(Y)` gives 240 instead of 300;
  - `Z R 17` loses zr;
  - `91B` drops the printed symbol.
- **C** fails 12:
  - fullwidth digits decode to nothing;
  - `185R14C` and `195R15` (no aspect);
  - `R16 C` spaced;
  - `91VV`, `X1`, `M+5`, `❄`;
  - `91B` (also loses kg);
  - `205-55-R16` gives **rim 55** (confidence 0.33).

### 2.2 Frozen noise corpora: 4,430 strings, L1 `Decode` only

| group | n | A exact / field / HC-wrong | B | C | **Merged** |
|---|---|---|---|---|---|
| A single-digit OCR | 172 | 97.7 % / 99.69 % / 0 | 100 % / 100 % / 0 | 95.3 % / 99.33 % / 2 | **100 % / 100 % / 0** |
| B in-model | 1,340 | 64.9 % / 87.37 % / 19 | 99.7 % / 99.97 % / 0 | 92.5 % / 98.83 % / 15 | **99.7 % / 99.97 % / 0** |
| C in-model | 795 | 51.1 % / 81.36 % / 4 | 84.0 % / 97.26 % / 0 | 87.9 % / 98.13 % / 23 | **98.7 % / 99.72 % / 0** |
| **all in-model** | 2,307 | 62.5 % / 86.22 % / **23** | 94.3 % / 99.04 % / **0** | 91.2 % / 98.63 % / **40** | **99.4 % / 99.89 % / 0** |
| all out-of-model | 2,123 | 7.1 % / 70.81 % / 191 | 13.2 % / 85.15 % / 189 | 33.9 % / 90.87 % / 376 | 14.2 % / 85.88 % / 200 |
| **all** | 4,430 | 36.0 % / 78.83 % / 214 | 55.5 % / 92.38 % / 189 | 63.7 % / 94.91 % / 416 | 58.6 % / 93.18 % / 200 |
| µs/decode (best pass mean / p99) | 4,584 | 19.9 / 42 | **6.1 / 23** | 18,194 / 104,846 | 8.4 / 26 |

Reading this honestly:
- **Out-of-model rows** are digit↔digit swaps, deletions, duplications and random letters. Most of them produce another *valid* code (`R16`→`R18`, `91`→`99`), and no grammar can detect that.
- **C's `Decode` scores higher there because it runs the repair search inside L1.** It pays for that with **2× the high-confidence wrong values** (416 vs 189–214) and ~3,000× the time.
- For transcribed text (L1), that trade is wrong. The search belongs in L2, where its candidates are voted across OCR variants (§2.3).
- The merged decoder's out-of-model HC-wrong (200 vs B's 189) went up for one reason: the punctuation fixes now let strings like `20,5/ 60 r16 99h` parse. The digits it then reads are faithfully the wrong ones. I checked all 18 such cases by hand; every one is an out-of-model digit substitution.

### 2.3 L2 candidate ranking: same 4,430 strings, truth in top-k

| group | n | B `Score` literal top-1 | C `Candidates` top-1 / top-3 | **Merged `Candidates`** (C proposes, B judges) top-1 / top-3 |
|---|---|---|---|---|
| A single-digit OCR | 172 | 100 % | 88.4 / 93.0 % | **100 / 100 %** |
| B in-model | 1,340 | 99.7 % | 89.0 / 92.7 % | **99.8 / 99.8 %** |
| B out-of-model | 398 | 17.8 % | 52.3 / 67.8 % | 45.5 / 65.6 % |
| C in-model | 795 | 84.0 % | 92.5 / 97.0 % | **99.5 / 99.9 %** |
| C out-of-model | 1,725 | 12.2 % | 40.9 / 55.2 % | 34.7 / 52.2 % |
| **all** | 4,430 | 55.5 % | 67.6 / 76.6 % | **69.5 / 78.2 %** |

- The C-only column was measured in `work/L1-XTEST/cmd/l1xcand`. The merged column comes from `RODI_L1_EVAL=1 go test -run TestCandidatesRanking` in `work/L1-REVIEW`.
- Mean `Candidates` time is about 27 ms per call under load (122 s for 4,430 calls). Processing time isn't scored.
- Overall the hybrid beats C's own ranking and keeps a single grammar. It is behind on out-of-model top-1 (−6 to −7 points) but closer on top-3. In a different OCR error mix that could matter; see risk R3.

### 2.4 Scoring per merge criterion

| criterion (LEVEL-BRIEFS order) | A | B | C | merged |
|---|---|---|---|---|
| 1. Level metric (exact fields on 154 cases) | 90.9 % | 97.4 % | 92.2 % | **100 %** |
| 2. Robustness: in-model exact / HC-wrong | 62.5 % / 23 | 94.3 % / 0 | 91.2 % / 40 | **99.4 % / 0** |
| 2b. L2 ranking (all, top-1 / top-3) | – (no enumerator) | 55.5 % / – | 67.6 / 76.6 % | **69.5 / 78.2 %** |
| 3. Receptionist seconds (typing tolerance: no masked keypad needed) | medium | high | medium | high |
| 4. Code size (non-test lines) / clarity | **635**, one 350-line function | 1,377, clear field readers | 1,316, clean PEG plus a search | 2,794 (B part 1,470 + C search 1,268 + age 56) |
| 5. Dependencies / setup risk | none | none | none (in-house PEG, no codegen) | none |

## 3. What was taken from each option

- **B** (base, ~all of `decoder.go`, `normalize.go`, `scorer.go`):
  - the tokenizer and slot-typed OCR repair;
  - per-field confidence and the `Scorer` plausibility;
  - its adversarial set and its noise generator (frozen to JSONL).
- **C**:
  - `peg.go`, `grammar.go`, `grammar_eval.go` (was C's `decoder.go`) and `grammar_normalize.go`, now used only as the search heuristic;
  - `candidates.go` (was `scorer.go`): the two-stage search, renamed `enumerateRepairs`. The public `Candidates` / `CandidatesWith` were rewritten to re-judge with `Parser`;
  - its adversarial strings and noise corpus;
  - its candidate tests.
  - Removed: C's `Decoder`, its `Scorer`, `ScoreExact`, `needsRepair`, `fillFieldConfidence` and `eof`, which are dead in the hybrid.
- **A**:
  - the hard-case set;
  - the single-digit OCR corpus;
  - the `SPEED_SYMBOL_UNKNOWN` policy (keep the printed symbol, km/h null);
  - the `PRE_2000_DOT` + `DOT_WEEK_INVALID` policy for a 3-digit DOT like `549`;
  - the `{"cases":[…]}` / `input` grade-loader idea, generalised below.
- **New in the review**, each one driven by a cross-test failure:
  - dash separators `205-55-R16`;
  - `Z R17`;
  - `95(Y)`;
  - dual LI with spaces or a bar (`109 / 107`, `107|105R`);
  - `205 |55`;
  - a speed letter glued to more digits is penalised (`107L105T`);
  - stray `,` `.` `'` `*` inside tokens are dropped; `17,5` / `17.5` survive only as a half-inch rim;
  - split DOT keyword (`DO T 4416`, `D OT3118`) and split dates with one look-alike (`31 I8`);
  - `LOAD_INDEX_IMPLAUSIBLE` now lowers the service confidence ×0.8, so `215/45 R17 61W` is amber instead of 0.95;
  - `LOAD_INDEX_DUAL_NOT_LOWER`.

## 4. Policy rulings

| Question | Ruling | Where |
|---|---|---|
| No construction letter (`205 55 16`) | `construction: "R"` + `CONSTRUCTION_INFERRED`, confidence < 1. Nearly all current tyres are radial; to switch to null, change one line in `sizeAt`. | `decoder.go` |
| Age definition | Flag. `--age-mode completed\|calendar` on `rodi-grade`; `RODI_AGE_MODE` for `rodi-api` and as the flag default. **Default `completed`**: completed years from the Monday of the DOT week (ARCHITECTURE §11). The brief example `3423` gives **3 in both modes** at 2026-11-28; I checked, and the brief PDF was created 2026-11-22, which also gives 3 in both, so the brief can't disambiguate. The modes differ only for tyres made later in the year than the reference date (`DOT 5023`: completed 2, calendar 3). `age_months` is always completed months. | `age.go`, `cmd/rodi-grade` |
| DOT only (`DOT 3423`) | `ok: true` with the DOT fields and `SIZE_UNPARSED`. A partial result is useful (B and C did this; A said ok:false). | — |
| `RF` | Emitted as printed: flag `RF` (A also added `XL`). Ambiguous (reinforced vs. run-flat by brand); we don't invent. `REINFORCED`/`REINF`/`EXTRA LOAD` → `XL`. | `hard_cases.json` edited |
| Speed symbol not in `tables.go` (`91B`) | `speed_symbol: "B"`, `speed_kmh: null`, `SPEED_SYMBOL_UNKNOWN`. Never guess km/h. | `decoder.go` |
| Bare `ZR` without service | `speed_kmh: 240`, `speed_open_ended: true`, `speed_symbol: null`, `SPEED_FROM_ZR` (all three options agreed). | — |
| Repairs in L1 `Decode` | Only B's slot-typed look-alike repairs. No edit search in L1: it doubled the confidently wrong outputs (§2.2). Edit search is in `Candidates` for L2. | — |

## 5. Files

**Owned by L1** (`internal/tyrecode`):

| File | Status |
|---|---|
| `decoder.go`, `normalize.go`, `scorer.go` | new (B + review fixes) |
| `age.go` | new |
| `candidates.go` | new (C search + B judge) |
| `grammar.go`, `grammar_eval.go`, `grammar_normalize.go`, `peg.go` | new (C, PEG used only as heuristic; identifiers `flagWords`→`gFlagWords` and `parse`→`gParse` renamed to avoid clashes) |
| `tyrecode.go` | stub `NewDecoder` replaced. Interfaces `Decoder` / `Scorer` / `SidewallReader` are **unchanged**. Added `NewDecoderWithAge`, `NewScorer`. |
| `decoder_test.go`, `noise_test.go`, `candidates_test.go` | tests |

Test data (`testdata/l1`):
- `hard_cases.json` (A, edited per §4);
- `adversarial.json` (B);
- `c_adversarial.json` (C, converted);
- `noise/{a_ocr1,b_noise,c_noise}.jsonl` (frozen corpora, 4,430 lines).

Total size is 756 KB. These are our own synthetic strings, not RODI data.

**Shared files (integrator: please merge these hunks):**
1. `internal/grade/grade.go`, L1 discovery only (`DiscoverL1`, new `l1FromText`, rewritten `l1FromJSON`). It now accepts:
   - JSON arrays of strings or objects with `id` + `text|code|input|raw|raw_text|tyre_code|value` (numeric ids allowed);
   - objects wrapping an array under `cases|items|codes|elements|data|tyres`;
   - a single object;
   - JSON Lines;
   - plain text one code per line, with any extension. Content is sniffed: a `.txt` holding JSON is read as JSON, and a `.json` that isn't JSON is read as lines;
   - a UTF-8 BOM.

   Directories now skip hidden files and non-L1 extensions (`README.md`, images). Before this, `rodi-grade l1 --in testdata/l1` exited 2 on `cases.json`.
   Test: new file `internal/grade/discover_l1_test.go`. The existing `grade_test.go` is untouched.
2. `cmd/rodi-grade/main.go`: `--age-mode` flag (default `$RODI_AGE_MODE`, else completed), `NewDecoder()` → `NewDecoderWithAge(am)`, and the usage line. 3 hunks.
3. **Not changed:** schema, `types.ts`, `client.ts`, `server.go`, `rodi-api` (it uses `NewDecoder()`, which reads `RODI_AGE_MODE`), Makefile, `go.mod`. New warning codes need no schema change, because `warnings` is a free string array.

**L2 contract** (for the L2 reviewer):
- `tyrecode.Candidates(text, ref) []Scored` and `CandidatesWith(text, Options{Ref, AgeMode, Beam, MaxGeneric, MaxCost, Max, Decay, SemanticRepairs})`.
- `Scored{Text, Normalized, Score, Plausibility, Cost, Edits, Result}`. `Result` is the `Parser` decode of `Text`. Its agreement with the decoder is tested in `TestCandidatesAgreeWithDecoder`.
- `NewScorer().Score(text, ref)` keeps the brief's `Scorer` interface (literal parse, no search).
- Note: `CandidatesWith` now takes **raw text**. In C it took normalized text.

## 6. Remaining work (estimates)

| Item | h |
|---|---|
| Integrator: apply `merged.patch`, resolve the grade/rodi-grade hunks against other levels | 0.5 |
| Saturday: RODI's answer to Q4 (age definition, input layout, field names). Then set the `--age-mode` default and add their examples to `hard_cases.json` | 0.5 |
| L2: field-wise vote across OCR variants using `Candidates` + `fields_confidence` (L2 owner) | 2 |
| Re-tune the search costs and confusion table on real RapidOCR strings (re-run `TestCandidatesRanking` with a real corpus) | 1–2 |
| Optional: LI > 126 with a cited ETRTO table; flotation/`165R13`/`VR` sizes, only if RODI's set has them | 1 |
| Optional: `web/src/lib/tyrecode.ts` (the endpoint already works; calling it is enough) | 0–2 |

## 7. Owner to-do (laptop / venue)

1. `patch -p0 < docs/03-levels/L1/merged.patch` in `repo/` (or take it from the integrator), then `go test ./...`.
2. Saturday 09:00, ask RODI §10 Q4: completed years or year difference for age? Is the full DOT included? One code per line or per file?
   - If they say year difference, run with `rodi-grade l1 --age-mode calendar …` or `export RODI_AGE_MODE=calendar` for the API. No code change.
3. Run `rodi-grade l1 --in <their sample> --out out/l1 --ref-date <grading date>` as soon as a sample exists. Add every mismatch as a case in `testdata/l1/hard_cases.json` **before** touching the parser.
4. To re-run the cross-test of all options, use `work/L1-XTEST`:

   ```
   go run ./cmd/l1x -cases repo=…/cases.json,… -noise …/noise/*.jsonl [-bench] [-miss M]
   ```

   It is scratch. Not needed in `repo/`.

## 8. Open risks

| # | Risk | Mitigation |
|---|---|---|
| R1 | **Age definition** differs from RODI's: completed vs. calendar is wrong for every tyre made later in the year than the grading date. | Flag ready. Ask Q4. |
| R2 | **Grader field expectations** that we can't know: `RF`→`XL`?, bare `ZR` symbol null vs `ZR`, `construction` for `205 55 16`, `tyre_class` for C tyres, `rim_in` as 16 vs 16.0 in JSON. | Each is one line. Rulings are listed in §4. |
| R3 | **The noise is synthetic.** In-model numbers are optimistic by construction: each generator was written by the same agent as its repair table. Out-of-model is the honest floor. | Real RapidOCR strings on Saturday → re-measure. Switch the `Candidates` judge back to C's plausibility only if it measures better there (−6 points out-of-model top-1 today). |
| R4 | Code size: two parsers live in the package (B for values, C's PEG for search guidance). They can drift in *what they consider broken*, though not in emitted values. | `TestCandidatesAgreeWithDecoder`, `TestCandidatesRanking` floor; the PEG never emits. |
| R5 | `Candidates` latency: p95 of about 0.2 s under load at 3–4 noise ops. | `Options{Beam: 6, MaxConfusionSet: 256}` if L2 needs it. |
| R6 | A plausible digit swap (`55`↔`65`, `16`↔`18`) is decoded with confidence 1.0. No L1 grammar can catch it (200 of 2,123 out-of-model strings). | L2 voting across crops; the receptionist confirms amber/low-confidence fields. |
