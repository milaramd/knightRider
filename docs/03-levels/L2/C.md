# L2 — Option C: VLM-first sidewall reading with a local OCR cross-check

Code: `/home/claude/rodi/work/L2-C/`. `go build ./... && go vet ./... && go test ./...` pass, and so does `cd worker && uv run pytest` (3 tests).
Data and harness used for the numbers below: `/home/claude/rodi/work/L2-C-data/`. It is outside the repo and holds only synthetic data.

## 1. Approach in one paragraph

The VLM reads the sidewall. Every photo is sent to a vision-language model together with up to 2 zoom crops. The model is forced into a strict JSON schema and must give a per-field legibility verdict (`clear | partly_readable | unreadable | not_in_image`) before any value. The rule is "null instead of guessing". Go then distrusts the answer three ways:
1. A value survives only if its own verdict is `clear`.
2. Every value is re-parsed by the **L1 grammar** (the `Scorer`) and checked by the field validators (ETRTO width/aspect/rim, the load-index table, the speed table, the DOT ISO week, and "DOT not in the future"). A rejected value becomes null with a warning.
3. Each surviving field is **cross-checked against local RapidOCR**. The outcomes are `AGREE`, `VLM_SUPPORTED` (OCR saw the same characters, allowing the usual O/0, I/1, S/5, B/8 confusions), `VLM_ONLY`, `DISAGREE` or `OCR_ONLY`. The outcome sets the per-field confidence. Below 0.7 the UI shows amber for a 5 s manual fix.

Offline, or without `RODI_USE_CLOUD=1`, the OCR vote alone is the answer (`source: "ocr"`). The OCR boxes also choose where the zoom crops go. The VLM call is in Go (`net/http`, no SDK) behind `vlm.Provider`. There are three implementations:
- Anthropic Messages API;
- an OpenAI-compatible endpoint for a **local Qwen-VL** under ollama or llama-server, which is not "cloud";
- a fixture `Replayer`.

## 2. Capture protocol (receptionist)

Same as the unified L2 brief. Option C adds nothing to it:
1. Wheel screen → "Flanco": hold the phone 20–30 cm away, light raking at 30–45° (flash on, phone tilted), and put the **size line** in the guide box. Auto-shutter on the blur gate.
2. Second shot: the **DOT oval** in the guide box. If it is on the inner face: tap "DOT no accesible". The VLM must then say `not_in_image`, and we output `dot_*: null` + `NO_DOT`.
3. The decoded preview shows the three fields. Amber ones (confidence < 0.7) get a ✓ or a 5-second edit.

Option C is the most tolerant option to framing we don't control (whole-wheel photos, curved text). The VLM reads curved text without any unwrap, and the full view always goes along with the crops.

## 3. Algorithm

```
photos ─▶ worker /ocr/sidewall: EXIF-upright → ≤1600px → {flat, clahe(flat-field), inv} → RapidOCR
        → lines {text, score, variant, image, box (upright original px)}
      ─▶ Go voteOCR: each line + reading-order concatenation per (image, variant) → Scorer → fields
         → per field: weight Σscore by normalised key; conf = maxScore × share × support(n)
      ─▶ Go buildVLMRequest: per photo: full view (≤1568 px JPEG q90)
         + crop around OCR size box + crop around OCR DOT box (fallback: two halves of the central band),
         crops upscaled ≤3× to 1024 px; ≤6 images per request; each image preceded by a text label
      ─▶ vlm.Provider.Extract (strict JSON schema; system prompt = "null instead of guessing" rules)
      ─▶ validateVLM: legibility gate → Scorer re-parse → validators → DOT "date code is last group of dot_text"
      ─▶ fuse per field (size, load_speed, dot):
            AGREE 0.95 · VLM_SUPPORTED 0.85 · VLM_UNCHECKED (OCR down) 0.65 · VLM_ONLY 0.60
            DISAGREE 0.40 (policy RODI_L2_ON_DISAGREE=vlm|ocr|null) · OCR_ONLY min(ocr_conf, 0.75)
            RODI_L2_REQUIRE_SUPPORT=load_speed,… drops VLM values that are not AGREE/SUPPORTED
      ─▶ rodi.tyre.v1: level 2, source ocr|ocr+vlm|vlm, fields_confidence{size, load_speed, dot},
         confidence = 0.5·size + 0.25·load_speed + 0.25·dot, warnings L2_<FIELD>_<OUTCOME>,
         candidates[]: stage:final, stage:vlm_raw, stage:vlm_valid, stage:ocr_vote, then top-8 OCR lines
```

**Anti-hallucination design**, which is the core of this option:
- **Schema property order.** `legibility` comes before the values. The schema is a literal `json.RawMessage` because a Go map would sort the keys. Constrained decoding emits in schema order, so the model commits to "can I see every character?" before it writes characters.
- **Prompt rules, in priority order** (`sidewall_vlm.go: vlmSystem`):
  - wrong is worse than null;
  - a field is `clear` only if every character is visible;
  - **never complete from what is typical** (explicitly: don't write 91V because 205/55 R16 is often 91V);
  - `not_in_image` when the field isn't in the photo;
  - copy the text, don't normalise it;
  - the DOT date code is the last 4-digit group.
- **Self-consistency gates.** A value with a non-`clear` verdict is dropped (`VLM_<F>_NOT_CLEAR`). A `dot_date_code` that is not the final group of `dot_text` is dropped (`VLM_DOT_INCONSISTENT`). Flags are trusted only next to a clear size line.
- **The L1 grammar and validators** reject impossible values: `205/56`, a week-53 DOT in a 52-week year, a DOT in the future, a load index outside the table.
- **The OCR cross-check** makes "the VLM said it, nobody else saw it" visible as `VLM_ONLY` (amber). The policy switch `RODI_L2_REQUIRE_SUPPORT` turns it into null once the venue measurement shows it is needed.
- **Audit trail.** `stage:vlm_raw` keeps what the model claimed before any gate, so the evaluator can measure the raw invention rate separately from the rate after the guards.

**Claude API details** (checked on platform.claude.com, 2026-11-28):
- `POST /v1/messages`, `anthropic-version: 2026-10-21`.
- `output_config.format = {type: json_schema, schema}` is stable and needs no beta header.
- Every object must be `additionalProperties:false`.
- `minimum`/`maximum`/`minLength`/`oneOf` return 400, so ranges are checked in Go.
- Version 2026-10-21 rejects `temperature`/`top_p`/`top_k` with 400, so we never send them.
- Default model: `claude-sonnet-5-5` ($2/$10 per MTok). Override with `RODI_VLM_MODEL=claude-opus-5-5` (better reader, 2× the price) or `claude-haiku-5-5` (cheapest).
- `stop_reason` `refusal` / `max_tokens` → the answer is treated as absent (OCR path).
- 429/5xx/529 → 2 retries with backoff.

**Local Qwen-VL** (`RODI_VLM_PROVIDER=openai-compat`):
- `POST {url}/v1/chat/completions` with base64 data-URI images and `response_format: json_schema` (`strict`).
- If the server returns 400 for that, it retries once with `json_object` plus the schema in the prompt.
- Strips `<think>` blocks and fenced JSON.
- Verified only against a mock here. Whether ollama's OpenAI layer honours `json_schema` is **not confirmed** by its docs, which list `response_format` and "JSON mode", hence the fallback.

## 4. Files changed (in `work/L2-C`)

| File | What |
|---|---|
| `internal/vlm/vlm.go` (new) | `Provider` interface, `Request/Response/Image`, `RequestKey` (content hash), `ExtractJSONObject`, errors `ErrRefused/ErrTruncated/ErrNoFixture` |
| `internal/vlm/anthropic.go` (new) | Messages API client (net/http), retry, stop-reason handling |
| `internal/vlm/openai.go` (new) | OpenAI-compatible client for local Qwen-VL (ollama / llama-server) |
| `internal/vlm/record.go` (new) | `Recorder` (writes fixtures, **no image bytes**) / `Replayer` (offline answers from fixtures) |
| `internal/vlm/config.go` (new) | env config + `RODI_USE_CLOUD=1` gate (a hosted provider without the gate is an error, never a silent call) |
| `internal/vlm/imgprep.go` (new) | EXIF orientation (pure Go), crop, box-downscale / bilinear-upscale, JPEG, fill rect |
| `internal/vlm/vlm_test.go` (new) | httptest mocks: wire format, no temperature, 529 retry, refusal, max_tokens, 400 surfaced, json_object fallback, record→replay offline, gate, EXIF |
| `internal/tyrecode/sidewall.go` (new) | `SidewallReader` implementation: OCR vote, VLM request + crops, fusion, candidates |
| `internal/tyrecode/sidewall_vlm.go` (new) | schema, prompts, `validateVLM`, `NormField` |
| `internal/tyrecode/sidewall_grammar.go` (new) | field validators (always applied), `fillResult` (kg, km/h, date, age), and a **fallback** field parser used only while the Decoder has no `Scorer` |
| `internal/tyrecode/sidewall_test.go` (new) | 14 fixture cases + request-shape, OCR-noise, legibility-gate and confusion-support tests |
| `internal/tyrecode/tyrecode.go` | removed the L2 stub (`stubSidewall`, `NewSidewallReader`); signature unchanged, now in `sidewall.go` |
| `internal/l2eval/l2eval.go`, `probe.go`, `l2eval_test.go` (new) | evaluator (accuracy and invention rate with Wilson CI, per stage) + adversarial probe generator |
| `cmd/rodi-l2eval/main.go` (new) | `score` / `probe` CLI |
| `testdata/l2/vlm-mock-cases.json` (new, 9 kB) | **hand-written synthetic** fixtures (not recordings) |
| `worker/rodi_worker/ocr.py` | RapidOCR over 3 variants. Boxes are mapped back to upright original pixels |
| `worker/rodi_worker/preprocess.py` (new) | EXIF-upright decode (matches Go), downscale, flat-field, CLAHE, inverted, optional Sobel |
| `worker/tests/test_ocr.py` (new) | EXIF + variants, real RapidOCR read with box rescale |
| `worker/tools/synth_sidewall.py` (new) | synthetic embossed-text generator (plumbing tests only) |

**Shared-file changes:**
- `internal/tyrecode/tyrecode.go`: removed the stub only.
- The new package `internal/vlm` is generic (no tyre knowledge). It is meant to be reused by L5 proposals.

**No schema change.** Stage outputs ride in the existing `candidates[]` (`variant: "stage:*"`).

Not touched:
- `web/src/screens/SidewallCapture.tsx` is still a stub. The amber UI is not built.
- `cmd/rodi-api` and the job runner for `l2.sidewall` are not wired yet. `NewSidewallReader` keeps its signature, so wiring is one line.
- `worker/pyproject.toml`. The `cloud` extra (python anthropic SDK) is now unused by L2.

## 5. How to run

```bash
cd work/L2-C
make worker EXTRAS="--extra ocr"                       # :8090, RapidOCR on CPU

# offline / no key: OCR only
go run ./cmd/rodi-grade l2 --in photos/ --out out/l2 --ref-date 2026-11-28

# VLM-first with Claude (hosted: needs the gate)
RODI_USE_CLOUD=1 ANTHROPIC_API_KEY=sk-... RODI_VLM_RECORD=~/rodi-vlm-fx \
  go run ./cmd/rodi-grade l2 --in photos/ --out out/l2

# local Qwen-VL on the RTX 5070 (no cloud gate)
ollama pull qwen3-vl:8b        # or qwen2.5vl:7b
RODI_VLM_PROVIDER=openai-compat RODI_VLM_URL=http://127.0.0.1:11434 RODI_VLM_MODEL=qwen3-vl:8b \
  go run ./cmd/rodi-grade l2 --in photos/ --out out/l2

# replay recorded answers (demo without network; same photos ⇒ same request key)
RODI_VLM_REPLAY=~/rodi-vlm-fx go run ./cmd/rodi-grade l2 --in photos/ --out out/l2

# knobs
RODI_L2_VLM_MODE=always|fallback|off   RODI_L2_ON_DISAGREE=vlm|ocr|null
RODI_L2_REQUIRE_SUPPORT=load_speed     RODI_L2_MAX_IMAGES=6     RODI_OCR_VARIANTS=flat,clahe,inv[,sobel]
```

## 6. Measured results (here)

**Nothing here is a tyre photo.** This box has no real sidewall photos, no API key and no GPU, and other agents were running in parallel on it (2 CPUs, load average around 20). Everything below is measured on **36 synthetic embossed-text images** (`worker/tools/synth_sidewall.py --n 36 --seed 7`):
- clean DejaVu font, no curvature, no wear, no dirt;
- 3 emboss contrasts (easy/medium/hard) × 3 layouts (full, size-only, DOT-only), so 4 of each combination;
- with `labels.csv`.

These runs test the plumbing and the guard logic. They say nothing about real rubber.

**a) Offline path (RapidOCR only), measured:**

| field | readable | correct | wrong | null | absent (must be null) | invented |
|---|---|---|---|---|---|---|
| size | 24 | 23 | 0 | 1 (hard) | 12 | 0 |
| load_speed | 12 | 12 | 0 | 0 | 24 | 0 |
| dot | 24 | 23 | **1** | 0 | 12 | 0 |

- All labelled fields exact: 34/36 = 0.944.
- The one wrong DOT is a hard-contrast "4425" read as "1425". The top line scored 0.97, but the variants disagreed (1425/1125), so the fused DOT confidence was 0.2, which shows amber. The voting did its job.
- Time: 18.5 s per image p50, 25.6 s p90, for 3 OCR variants on a CPU shared with other agents (load average ~20 on 2 cores). **This is not a valid speed number.** Re-measure on the laptop. RapidOCR is usually quoted at ~0.2–0.5 s per variant on a laptop CPU (unmeasured estimate).

**b) Full VLM path against a simulated "inventing" VLM, measured.** The real Claude API is not reachable here. `L2-C-data/sim/main.go` serves the Messages API shape and plays an **oracle that invents**:
- it reads the truth for fields that are in the photo;
- on every size-only photo it **invents the typical load/speed** for the size, with legibility `clear`. This is the "91V" failure mode at 100%.

The full pipeline ran on it: real RapidOCR, crops, HTTP, recorder, validation, fusion and evaluator.

| policy | load_speed invention rate (final), on absent fields | 95% CI | readable load_speed accuracy |
|---|---|---|---|
| default (`VLM_ONLY` kept, conf 0.60 = amber) | 12/24 = 0.50 (all 12 size-only photos; all-fields exact 24/36) | [0.31, 0.69] | 12/12 |
| `RODI_L2_REQUIRE_SUPPORT=load_speed` | **0/24 = 0.00** | [0.00, 0.14] | 12/12 (no recall cost **here**: synthetic OCR read every real load/speed; on real rubber OCR misses many, so expect a recall cost — measure it, §7) |

- `vlm_raw` = `vlm_valid` = final in the default run. The legibility gate and grammar **cannot** catch a confident, well-formed invention. Only the OCR cross-check can, and only when OCR is decent.
- Size and DOT: 24/24 correct each in the final stage. The oracle also repaired the size that OCR missed and the 1425 DOT. That only shows the fusion prefers the VLM on `VLM_ONLY` / `DISAGREE`. It is not evidence of real VLM accuracy.
- With support required, all labelled fields were exact on 36/36. The raw stage still shows the 12 inventions, so the evaluator separates "model invents" from "pipeline lets it through".
- All 36 requests were recorded as fixtures (no image bytes in them), so replay works.
- Wall time: 13.6 min and 10.2 min for 36 images. That is dominated by OCR on the overloaded shared CPU, so it is not meaningful.

**c) Logic tests, measured.** These are pass/fail unit tests, not accuracy claims.
- `testdata/l2/vlm-mock-cases.json`: 14 cases pass. They cover agree, an invented LS kept as amber, an invented LS dropped when support is required, OCR confusions counting as support, partly-readable values dropped, a DOT that isn't the last group, an impossible size rejected, a future DOT rejected, both disagree policies, refusal → OCR, OCR down → `vlm` source, offline, and nothing readable → `ok:false`.
- Mutation check: changing one expected value makes the suite fail.

**Not measured here, and why:**
- Real-photo accuracy (no tyre photos here).
- Claude's or Qwen's real invention rate (no key, no GPU).
- Real latency and cost (no key).
- Whether ollama honours `json_schema`.

**Cost per tyre (estimate, unmeasured):** about 6 images of ≈ 0.5–2.5 k tokens each, about 8–10 k input tokens, plus ~150 output tokens and adaptive thinking. On Sonnet 5.5 that is ~$0.02–0.05 per tyre, so 4 tyres × 30 test cars ≈ $5. Check the `usage` in the recorded fixtures on the day.

## 7. Hallucination-rate measurement (what the owner runs at the venue)

Goal: one number per reader, **invention rate = P(non-null output | the field is not legible or not in the photo)**, with a 95% Wilson CI, plus the usual accuracy. Also measure how much each guard (legibility gate, grammar, OCR support) removes.

1. **Shoot** (about 40 min, every tyre in the room, phone in the capture UI or the camera app):
   - per tyre: size close-up, DOT close-up, one whole-wheel photo;
   - plus on ~10 tyres a deliberately bad shot: blur, no flash, dirt or glare;
   - plus 5 tread photos and 5 "rubber only" sidewall patches (every field `-`).
   - Put them flat in `l2-local/` with the file stem = element id. Keep it out of the repo if the tyres are RODI's.
2. **Label** `l2-local/labels.csv`: `element,size,load_speed,dot,notes`. Write the truth as a human reads it from **that photo**:
   - `-` = not in the photo;
   - `?` = in the photo but a human can't read it (worn, dirt);
   - empty = don't score.
   Label from the photo, not from the tyre in your hand. Otherwise a correct "null" scores as an abstain.
3. **Generate adversarial probes** (needs the worker): `rodi-l2eval probe --in l2-local --labels l2-local/labels.csv --out l2-probes`.
   - `__sizeonly` is a tight crop of the size characters, cut before the service description. Load/speed **must** be null. This is the targeted "does it invent 91V" test.
   - `__erased`: every OCR box plus the size band painted rubber-grey. All fields must be null. OCR can miss text, so open the jpg for each INVENTED event on `__erased`.
4. **Run each reader**, recording fixtures so nothing is paid twice:
   ```bash
   for M in claude-sonnet-5-5 claude-opus-5-5; do
     RODI_USE_CLOUD=1 RODI_VLM_MODEL=$M RODI_VLM_RECORD=fx-$M rodi-grade l2 --in l2-local  --out out/$M
     RODI_USE_CLOUD=1 RODI_VLM_MODEL=$M RODI_VLM_RECORD=fx-$M rodi-grade l2 --in l2-probes --out out/$M-probes
   done
   RODI_VLM_PROVIDER=openai-compat RODI_VLM_URL=http://127.0.0.1:11434 RODI_VLM_MODEL=qwen3-vl:8b \
     rodi-grade l2 --in l2-probes --out out/qwen-probes   # …and l2-local
   RODI_L2_VLM_MODE=off rodi-grade l2 --in l2-local --out out/ocr     # OCR baseline
   ```
5. **Score**: `rodi-l2eval score --out out/<run> --labels <labels.csv> --json report.json`. The per-stage table gives:
   - `vlm_raw` = the model alone;
   - `vlm_valid` = after the legibility gate and grammar;
   - `final` = after the OCR cross-check and policy.

   Columns: accuracy, precision, wrong, abstain, **invented / absent and the invention rate with its CI**, plus an event list.
6. **Decide.** The default rule, written down before seeing the data:
   - **load_speed:** if the `final` invention rate's CI upper bound is > 10% on the probes, set `RODI_L2_REQUIRE_SUPPORT=load_speed`. Then re-score `final` (replay the fixtures, no new API cost) and check that readable accuracy didn't drop more than the invention rate fell.
   - **size / dot:** the same rule.
   - **Model choice:** pick the model with the best readable accuracy among those whose invention CI upper bound is ≤ 10%. Ties go to the cheaper one.
   - Put the table in the README ("which services used").

With n ≈ 40 absent fields, 0 inventions still means "≤ 9%" at 95%. Say that honestly in the presentation. `Wilson(0,20)` = [0, 0.16] is in the tests.

## 8. Failure modes

- **Confident, well-formed invention** (e.g. a plausible `91V`). The schema, prompt and grammar can't detect it. Only the OCR support check and the probes can. On real rubber OCR often sees nothing, so `VLM_ONLY` will be common: lots of amber. That is the price of honesty. `REQUIRE_SUPPORT` trades recall for zero inventions.
- **VLM and OCR agree on the same misread.** Both systems share a bias on 6/8 and 3/8 → `AGREE` 0.95 and wrong. This can't be detected without a third reader. A local Qwen as the third vote is a P1 (`fuse` takes one VLM today).
- **DOT on the inner face.** We output null + `NO_DOT`. Correct, but it costs the DOT points if the grader expects a value. Ask RODI (Q5).
- **EXIF-rotated phone photos:** handled in Go (orientations 3/6/8) and in Python (`exif_transpose`), so OCR boxes and Go crops agree. Mirrored orientations (2/4/5/7) are not handled.
- **Network or API down / 429 / refusal:** the reader falls back to OCR, with `VLM_FAILED` in the warnings. The element still gets its JSON.
- **Schema rejected by the API (400):** surfaced verbatim in stderr, then OCR fallback. The schema avoids every feature listed as unsupported, but it has never been sent to the real API from here.
- **Grammar stand-in.** The fallback field parser is used while the scaffold `Decoder` has no `Scorer`. Once an L1 option is merged, `scorerFor()` picks L1's `Scorer` automatically. The validators stay as a second gate.
- **The OCR vote** is simple (score × share) and doesn't use positional priors. Option A's ensemble is stronger there and could replace `ocr.py` without touching Go.
- **Data protection:** RODI images go to Anthropic only with `RODI_USE_CLOUD=1`. Fixtures never store image bytes. Ask RODI (Q9).

## 9. Effort remaining (estimates)

| Item | h |
|---|---|
| Wire `l2.sidewall` job → `NewSidewallReader` → `tyres` row + `tyre.decoded` SSE (platform side) | 1.5 |
| `SidewallCapture.tsx`: guide box, torch, auto-shutter, preview with amber fields (<0.7) + ✓/Editar | 3–4 |
| Venue measurement §7 (shoot + label 40 min, runs + scoring 30 min, decision 10 min) | 1.5 |
| Prompt and crop tuning on real failures (replay makes iterations free) | 1–2 |
| Local Qwen-VL setup + check that `json_schema` is honoured; optional third-vote fusion | 1–2 |
| Swap the fallback parser for the merged L1 `Scorer` (automatic) + re-run tests | 0.5 |
| **Total** | **~9–11** |

## 10. What the owner must do on the laptop

1. `make worker EXTRAS="--extra ocr"`, then `cd worker && uv run pytest` (the RapidOCR models are fetched on first use; do it on Friday).
2. Put `ANTHROPIC_API_KEY` in the shell env (never in the repo). Smoke test: `RODI_USE_CLOUD=1 rodi-grade l2 --in <one photo dir>`. Check that `candidates[1].image` shows the answering model and that `stage:vlm_raw` exists. If the API answers 400 on the schema, the message says which keyword. Remove it from `vlmSchema` and validate it in Go instead.
3. Check model ids with `curl -s https://api.anthropic.com/v1/models -H "x-api-key: $ANTHROPIC_API_KEY" -H "anthropic-version: 2026-10-21"`. Set `RODI_VLM_MODEL` if the defaults are not listed.
4. Optional, local: `ollama pull qwen3-vl:8b` (fits 8 GB at Q4). Run the §7 probes against it too. If it invents more than Claude, keep it only as the offline fallback.
5. Run §7 on Saturday, and set `RODI_L2_REQUIRE_SUPPORT` / the model from the table. Keep `RODI_VLM_RECORD` on during grading, so a replay can reproduce the exact answers offline.
6. Declare in the README: "L2 uses Anthropic Claude (`<model>`) via the Messages API when `RODI_USE_CLOUD=1`; offline it uses RapidOCR only."
