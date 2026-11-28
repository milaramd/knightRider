# L4 — Option B: mobile-first customer page

Code: `/home/claude/rodi/work/L4-B/` (a copy of `repo/`). Screenshots: `docs/03-levels/L4/B-shots/`.

## Approach

- **Content is decided only by Go.** `report.NewEngine()` is a pure, deterministic rule engine. It turns per-wheel tread and tyre data into `rodi.report.v1`, with stable rule codes, ES and CA sentences, and sorted priorities. The clock is used only for `generated_at`.
- **The customer surface is a React page at `/r/{token}`.** It reads `GET /api/v1/public/{token}` and shows:
  - an interactive top-view car SVG: four tyres coloured by status, each labelled with its min mm and status word;
  - a detail panel for the tapped tyre: three-zone bars (inner/centre/outer) drawn against the 1.6/3/4 mm thresholds and an "8 mm new" line, a wear-pattern sentence, a source badge, and size/age when known;
  - the recommendation list;
  - "¿Qué significa para mí?";
  - a colour legend.

  The page opens on the worst wheel, so the problem shows without a tap. Tapping a recommendation selects its wheel.
- **Print/PDF uses the browser's print CSS.** It hides the buttons and the interactive panel and shows a table of all four wheels. A server-side `html/template` twin (`/api/v1/public/{token}/html`) is built from the same `rodi.report.v1`. It is the no-JS fallback and the Gotenberg input (`RODI_GOTENBERG_URL`).
- **The Deliver screen** (`/i/{id}/entregar`) calls `POST /finalize`, which freezes a versioned CUSTOMER report. The screen then shows:
  - the headline and the top three actions, which the receptionist can read aloud;
  - a QR code;
  - buttons for WhatsApp, copy link, print (`/r/{token}?print=1`) and "ver como el cliente".
- **The QR code is generated in-house** (`web/src/report/qr.ts`, about 230 lines: byte mode, ECC M, versions 1–40, mask by penalty). It adds no npm dependency, because `node_modules` is a symlink to the canonical repo.

## Capture protocol (receptionist)

L4 adds no capture step. After review, tap **Entregar**: the report is frozen and the QR appears. The customer scans it with their phone camera, or the receptionist taps WhatsApp or Imprimir. Estimated about 10 s for the receptionist (not timed).

## Rules (`internal/report/rules.go`)

Status comes from `min_mm` via `tread.Classify`. For "worst of", UNKNOWN ranks above OK, so a missing wheel can never make an axle or the car look fine.

| Code | Priority | Scope | Trigger |
|---|---|---|---|
| `AXLE_{FRONT,REAR}_REPLACE_NOW` | URGENT | axle | any wheel < 1.6 |
| `AXLE_*_REPLACE` | ACTION | axle | worst wheel in [1.6, 3.0) |
| `AXLE_*_PLAN` | ADVICE | axle | worst wheel in [3.0, 4.0]. No months estimate: we have no km or wear-rate data |
| `AXLE_*_SIDE_DIFF` | ADVICE | axle | \|minL − minR\| > 2.0 |
| `AXLE_*_MISMATCH` | ACTION | axle | size, load index or speed symbol differ. Only fields known on both tyres are compared |
| `ALIGNMENT_CHECK` | ADVICE | wheel | \|inner − outer\| > 1.5 (ruling 15) |
| `OVERINFLATION` / `UNDERINFLATION` | ADVICE | wheel | centre more than 1.0 below both shoulders / both shoulders more than 1.0 below centre |
| `TYRE_AGE_WARN` / `TYRE_AGE_REPLACE` | ADVICE / ACTION | wheel | ≥ 6 / ≥ 10 years. Age is recomputed from the DOT at `ref_date` (same rule as L1) |
| `NEW_TYRES_TO_REAR` | INFO | vehicle | only the front axle is being replaced |
| `TREAD_NOT_MEASURED` | INFO | wheel | no depth |
| `LOW_CONFIDENCE_MEASUREMENT` | INFO | wheel | AUTO with confidence < 0.5 |
| `STATUS_BORDERLINE` | INFO | wheel | AUTO and within 0.5 mm of 1.6, 3.0 or 4.0 |
| `ALL_OK` | INFO | vehicle | everything OK and no ADVICE or higher |

- `wear_pattern` is one of INNER/OUTER (alignment wins), CENTER, SHOULDERS, EVEN, or UNKNOWN (a single gauge value).
- `summary_es` is built only from the axle actions, so it cannot contradict the list. Example: the brief case gives "Recomendamos cambiar el eje trasero.", and its recommendation reads "Cambiar el eje trasero (las dos ruedas): …".

## Public endpoint and tokens

- **Token format.** The token is `inspections.public_token`, already 16 bytes from `crypto/rand`, base32 lower: 26 chars `[a-z2-7]`, 128 bits.
- **Validation before the DB.** The handler checks the format with a regex before any DB access. Unknown, malformed and traversal attempts all get the identical 404 body (tested).
- **Response headers:** `Cache-Control: no-store`, `X-Robots-Tag: noindex`, `Referrer-Policy: no-referrer`. `index.html` also sets `<meta name="referrer" content="no-referrer">`, so the URL token never leaks to wa.me or any other site.
- **Payload.** It holds only customer content. `element` is blanked because it carries the inspection UUID. Media, damages and staff are not included.
- **Frozen vs draft.** After `finalize`, the latest stored CUSTOMER version is served. Before that, a live draft is served with `draft: true` and a "Borrador" banner, which also prints.
- **Demo tokens.** `demo-<name>` serves `testdata/l4/<name>.json`, only when `RODI_DEMO_DIR` is set. The response has `demo: true` and an "Ejemplo con datos inventados" banner. It is useful for rehearsal without a DB.
- **No rate limiter and no expiry.** With 128-bit tokens, guessing is not a practical threat. Expiry and revocation are TODO.

## Files changed

New:
- `internal/report/rules.go`, `rules_test.go`, `render.go`, `pdf.go`, `input.go`, `templates/report.html`
- `internal/api/report.go`, `internal/api/report_test.go`, `internal/store/report_test.go`
- `testdata/l4/01…08-*.json` + `README.md` (invented values)
- `web/src/report/{qr.ts, QrCode.tsx, CarDiagram.tsx, ZoneBars.tsx, copy.ts, report.css}`

Replaced stubs:
- `internal/report/report.go` (stubs removed)
- `web/src/screens/CustomerReport.tsx`, `web/src/screens/Deliver.tsx`

### Shared-file changes (minimal)

- **`internal/store/store.go`:**
  - `Aggregate` gains `tyre_source` and `tread_source` maps, because `rodi.tread.v1` has no source key and the badge needs it.
  - `GetAggregate` now reads the latest `reports` row per kind.
  - New `Store.SaveReport(ctx, id, kind, data) (version, error)`: next version under an advisory lock.
- **`internal/api/server.go`:**
  - new `Server` fields: `Report`, `Renderer`, `GotenbergURL`, `PublicBaseURL`, `DemoDir`;
  - six routes moved off the 501 stub list: public JSON/html/pdf, report, report.pdf, finalize. **finalize renders CUSTOMER only, with a TODO(L5) for INTAKE.**
- **`cmd/rodi-api/main.go`:** wires the engine and renderer and reads the env vars `RODI_GOTENBERG_URL`, `RODI_PUBLIC_URL` and `RODI_DEMO_DIR`.
- **`internal/grade/grade.go`:** new `LoadReportInputWith(ctx, path, ref, dec)`, and `LoadReportInput` now delegates to it. It also reads `confidence` and the optional `tyre` (a tyre.v1 object, or a code string decoded by the L1 decoder when that is implemented).
- **`web/src/api/types.ts`:** adds Report, WheelReport, AxleReport, Recommendation, TyreSummary, PublicReport and FinalizeResult, mirroring `report.v1.json`. No schema change.
- **`web/src/api/client.ts`:** `getPublicReport`, `finalize`.
- **`web/src/App.tsx`:** no receptionist top bar on `/r/*`.
- **`web/index.html`:** referrer meta tag.

## How to run

```
go test ./...                                        # unit + table tests (DB tests skip without env)
RODI_TEST_DATABASE_URL=postgres://… go test ./...    # + store/jobs integration
go run ./cmd/rodi-grade l4 --in testdata/l4 --out out/l4 --ref-date 2026-11-28
make web && RODI_DEMO_DIR=testdata/l4 RODI_PUBLIC_URL=https://<cloudflared-host> go run ./cmd/rodi-api
#   open /r/demo-01-brief-example (no DB needed) or /i/<id>/entregar after a real inspection
```

## Measured here

- **Build and tests.** `go build`, `go vet` and `go test ./...` are green, including the store and jobs integration tests against a local PostgreSQL 16. The report package has 9 test functions:
  - threshold edges 1.5/1.6/2.9/3.0/4.0/4.1;
  - wear-pattern edges at exactly 1.5 and 1.0;
  - side-diff edge 2.0 vs 2.1;
  - DOT age edges: W48/2020 gives 6 and W49/2020 gives 5 at 2026-11-28; 3423 gives 3;
  - missing wheels;
  - no mutation of the input;
  - an honesty test: every "N,N mm" in a sentence must appear in the data.
- **Example inputs.** `rodi-grade l4` on the 8 inputs: 8/8 ok, 30 ms in total. **8/8 match the expected code sets and overall status. 8/8 validate against `schemas/report.v1.json`** (python-jsonschema, Draft 2020-12).
- **Brief example** (FL 4.8, FR 4.5, RL 2.7, RR 2.9): exactly `[AXLE_REAR_REPLACE]`, text "Cambiar el eje trasero …".
- **Frontend.** `npx tsc --noEmit` and `vite build` pass (JS 291 kB, 94 kB gzip; CSS 5.8 kB).
- **End to end.** Real API + Postgres: create inspection, insert tread rows, `/r/{token}` (draft), Deliver/finalize (frozen version), headers checked with curl, a bad token gets 404.
- **QR.** The encoder output decodes correctly with OpenCV 5/5 (versions 1, 5, 8, 13). The QR screenshotted from the Deliver screen in headless Chrome decodes to the exact `/r/{token}` URL.
- **Screenshots** at 390×844 (headless Chrome via Playwright): customer top, full page, tapping FL, Deliver, and the print-media view. Chrome's print-to-PDF of the page gives 2 A4 pages.

**Not measured:**
- the receptionist's seconds per car;
- jury or customer comprehension;
- Gotenberg PDF output (no Docker daemon here; the client is untested against a live Gotenberg);
- WhatsApp and `navigator.share` on a real phone;
- tyre-code strings in L4 inputs, because the L1 decoder is still a stub in this copy, so the examples use tyre.v1 objects.

## Failure modes and known gaps

- Each Deliver page load calls `finalize`, which adds a new report version (v1, v2, v3 … on reloads). That is harmless (audit trail) but noisy. TODO: skip the insert when the data is unchanged.
- `PublicBaseURL` defaults to the request host. Over Tailscale that is the tailnet name, which a customer's phone cannot reach. **Set `RODI_PUBLIC_URL` to the cloudflared host for the demo.**
- No months-to-change estimate. That would need a km-per-month and wear-rate assumption; option C covers it with the `estimate` flag.
- The CA texts are generated (`text_ca`) but not shown. The page is ES only; a language toggle is about 1 h.
- No token expiry or revocation.
- Running `Migrate` concurrently on a fresh DB (`go test ./...` running jobs and store in parallel) failed once on first run. This was pre-existing (`CREATE … IF NOT EXISTS` race) and did not reproduce once the DB existed.

## Effort remaining (estimate)

About 4–6 h:
- finalize idempotency: 0.5 h;
- L5 intake in finalize: owned by L5;
- ES/CA toggle: 1 h;
- Gotenberg check on the laptop: 0.5 h;
- styling to RODI's PDF header and logo, if the jury wants it: 1–2 h;
- receptionist timing and a phone test: 1 h.

## Owner, on the laptop

1. `make db && make web`, then run the API with `RODI_DEMO_DIR=testdata/l4`, and open `/r/demo-01-brief-example` on the phone.
2. Start cloudflared and set `RODI_PUBLIC_URL` to its URL. Scan the Deliver QR with a second phone to check the link works from outside the tailnet.
3. Optional: `docker compose --profile pdf up -d` and `RODI_GOTENBERG_URL=http://127.0.0.1:3000`, then check `/api/v1/public/{token}/pdf`.
4. Once L3's `UpsertTread` lands, run one real car through the flow and time the Deliver step.
