# Frontend hand-off — Rodi Vision (for a Claude Code session on Marcel's laptop)

You are taking over the **web frontend** (TypeScript) of a HackEPS 2026 project. Marcel owns the frontend now; backend agents keep working on Go/Python and will **not** touch the files listed under "Yours" below. Read this file, then `docs/00-context.md` (challenge summary). Read `docs/02-unified/ARCHITECTURE.md` §6–8 only if you need deeper backend detail.

## 1. Product in one paragraph
A receptionist at a RODI tyre shop must check in a car in **< 3 min, with no training**, using a phone:
1. Enter the plate.
2. Photograph each tyre's sidewall (the app reads the size code) and tread (the app measures depth in 3 zones).
3. Film one 360° walk-around (the app proposes damage).
4. Review and confirm.
5. Hand the customer a report (QR / link).

Capture ranking set by the owner, most → least important:
1. Mobile web that takes photos and videos in the browser.
2. Upload of existing photos and videos.
3. Optional Android APK: Capacitor wrapping the **same** app.

Judged on: levels passed (60 %), **real usefulness: fast for the receptionist, clear for the customer (20 %)**, technical quality (10 %), demo (10 %).

## 2. Stack & commands
- Vite 7 + React 19 + react-router-dom 7 + TypeScript 5.9. No UI library, no state library: plain CSS in `src/styles.css` plus per-feature CSS. Keep it dependency-light.
- `cd repo/web && npm ci && npm run dev` serves on `127.0.0.1:5173`.
- Vite proxies `/api` and `/healthz` to `rodi-api` on `:8080` (`cd repo && make dev`, needs Postgres via `docker compose -f deploy/docker-compose.yml up -d`).
- `npm run typecheck` / `npm run build` (= `tsc --noEmit && vite build`). In production the Go binary serves `web/dist`.
- **The phone camera needs HTTPS.**
  - Run `tailscale serve --bg 5173` and open `https://<laptop>.<tailnet>.ts.net` on the phone. `allowedHosts` in `vite.config.ts` already allows `.ts.net` and `.trycloudflare.com`.
  - Fallback: `cloudflared tunnel --url http://localhost:5173`.
- `../schemas/zones.json` is imported directly: car parts and sides shared with Go. `vite.config.ts` has `fs.allow: [".."]` for this.

## 3. Ownership: what's yours vs what the backend merge touches
**Yours, nobody else edits these:**
- `src/screens/Home.tsx`: stub. Start screen, "Nueva recepción", recent inspections.
- `src/screens/NewInspection.tsx`: basic. Plate input → `api.createInspection`.
- `src/screens/WheelMap.tsx`: basic. Top-view car with 4 wheels, per-wheel progress (sidewall ✓ / tread ✓).
- `src/screens/Walkaround.tsx`: **stub, your top priority.** In-browser 360° video recording.
- `src/screens/UploadExisting.tsx`: **stub, priority 2.** Post existing photos and videos.
- `src/capture/*`: the `CaptureProvider` abstraction (web implemented, native = Capacitor stub).
- The flow glue: step progress bar, the "< 3 min" timer, navigation between steps, resume after reload.
- Capacitor / APK setup (new `android/` folder, `capacitor.config.ts`).

**Touched by the integrator merge.** Pull the merged repo before editing these, and keep edits small:
- `src/routes.tsx`, `src/App.tsx`, `src/api/types.ts`, `src/api/client.ts`
- `src/screens/SidewallCapture.tsx` (L2), `TreadCapture.tsx` (L3), `CustomerReport.tsx` + `Deliver.tsx` (L4), `Review.tsx` + `Compare.tsx` (L5)
- `src/l5/*`, `src/report/*`, `src/components/CarDiagram.tsx`, `SectorStrip.tsx`

The final repo is a git repo with one commit per level ("scaffold", then L1 → L4 → L3 → L5 → L2). Branch off it (`git switch -c frontend`) and rebase when backend updates land.

## 4. Routes (receptionist flow = `step`)
| step | path | screen | state |
|---|---|---|---|
| – | `/` | Home | stub |
| 0 | `/recepcion/nueva` | NewInspection | basic |
| 1 | `/i/:id/ruedas` | WheelMap | basic |
| 2 | `/i/:id/rueda/:pos/flanco` | SidewallCapture | **done (L2)**: two flash shots, amber low-confidence fields, manual edit |
| 3 | `/i/:id/rueda/:pos/banda` | TreadCapture | **done (L3)**: per-method guidance, level bar, gravity in JPEG, manual ±0.1 mm |
| 4 | `/i/:id/vuelta` | Walkaround | **stub** |
| 5 | `/i/:id/revision` | Review | **done (L5)**: car diagram + numbered pins, tap-to-add, Confirmado / Pendiente / Descartar |
| 6 | `/i/:id/entregar` | Deliver | **done (L4)**: QR + WhatsApp link |
| – | `/i/:id/comparar` | Compare | done (L5): check-in vs check-out |
| – | `/subir` | UploadExisting | **stub** |
| – | `/r/:token` | CustomerReport | done (L4): public customer page |
| – | `/l5`, `/l5/:element`, `/l5/comparar` | L5 demo routes | done: work **without a DB** on videos pre-processed by `rodi-grade l5` |

`:pos` ∈ `FL | FR | RL | RR`.

## 5. Capture abstraction (`src/capture/CaptureProvider.tsx`)
Screens only call `useCapture()`. They never touch getUserMedia, `<input capture>` or Capacitor directly.

```ts
interface CaptureProvider {
  kind: "web" | "native";
  capabilities(): Promise<{ torch; fullResStill; video; orientation }>;
  startPreview(video: HTMLVideoElement): Promise<PreviewHandle>; // { stream?, setTorch(on), stop() }
  takePhoto(preview): Promise<CapturedFile>;            // full-res still (ImageCapture when available)
  systemCamera(kind: "photo" | "video"): Promise<CapturedFile | null>; // <input capture> fallback
  startRecording(preview): Promise<{ stop(): Promise<CapturedFile>; cancel() }>; // MediaRecorder
  pickFiles(accept: string, multiple: boolean): Promise<CapturedFile[]>; // tier 2 upload
}
// CapturedFile = { blob, name, mime, width?, height?, durationMs?, quality?: { blurVar, clippedLow, clippedHigh, forced } }
```

- `capture/web.ts` (124 lines) implements it with getUserMedia + ImageCapture + MediaRecorder.
- `capture/quality.ts` runs the client-side blur/exposure gate. **Never block the receptionist:** after ~10 s offer "Usar igualmente" and set `forced: true`.
- `capture/native.ts` is the Capacitor stub; it falls back to web.

## 6. API you call (`src/api/client.ts`, base `/api/v1`)
- `api.createInspection(plate, kind = "CHECKIN" | "CHECKOUT", checkin_id?)` → `POST /inspections`
- `api.getInspection(id)` → `GET /inspections/{id}`: the aggregate with tyres, tread, media, damages, reports.
- `api.uploadMedia(id, file, { kind, wheel_pos?, zone_hint? }, onProgress)` → `POST /inspections/{id}/media`
  - Multipart: `kind`, `wheel_pos`, `zone_hint`, `quality` (JSON), then `file` last.
  - Implemented with XHR so it can report upload progress.
  - Returns `{ media: { id }, job_id, url }`.
  - `kind` ∈ `SIDEWALL | TREAD | WALKAROUND | PLATE` (the DB also allows `FRAME | CROP | DEBUG`, which are server-side only).
- `subscribe(id, handlers)` opens the SSE stream at `GET /inspections/{id}/events`. EventSource reconnects and replays from `Last-Event-ID`. Event types:
  - `job.queued` (`{job_id, kind, media_id}`), `job.progress` (`{job_id, kind, media_id, progress}`; also `wheel_pos`, and `kept: true` when the photo was processed but the already stored result stays (a MANUAL/CORRECTED entry or an earlier good read): stop waiting and show the stored value), `job.failed` (`{job_id, kind, media_id, error}`)
  - `media.stored` (the stored media row)
  - `tyre.decoded` (rodi.tyre.v1 + `wheel_pos`, plus `media_id` and `job_id` when it comes from a job; also emitted by manual `PUT …/tyres/{pos}`), `tread.measured` (rodi.tread.v1 + `wheel_pos`, `media_id`, `job_id`; also emitted by manual `PUT …/tread/{pos}`)
  - `damage.proposed` (the stored damage: AI proposals from the walk-around job, or `POST …/damages`), `damage.updated` (`{id, patch, damage}` on `PATCH …/damages/{did}`, or `{damage_video}` when the damage video is set or removed)
  - `intake.ready`: emitted by the walk-around job when the analysis is stored; data `{element, job_id, media_id, damages, direction, keyframes}` (`damages` and `keyframes` are counts)
  - `report.ready`: data `{kind: "CUSTOMER" | "INTAKE" | "COMPARE", version, html_url}`; finalize emits one per frozen document (CUSTOMER: the public page URL; INTAKE: `/intake.html`) and `GET …/compare` emits COMPARE. There is no `pdf_url`.
  - `inspection.status` is declared in `internal/events/events.go` but nothing emits it yet; do not wait on it.
- Other endpoints:
  - `PUT /inspections/{id}/tyres/{pos}` and `PUT /inspections/{id}/tread/{pos}`: manual correction or entry.
  - `POST /inspections/{id}/damages`, `PATCH /inspections/{id}/damages/{did}`: add damage, confirm or discard.
  - `POST /inspections/{id}/finalize` (`api.finalize(id, intake?)`): freezes the customer report (kind CUSTOMER). The body is optional:
    - Pass `{"intake": <rodi.intake.v1>}` (the reviewed intake from the L5 review) to also freeze the intake sheet (kind INTAKE).
    - The response adds `intake` (or null), `intake_version` (0 = the stored one was returned unchanged) and `intake_url`.
    - With no body, the sheet is built from the stored damages. If an analysis ran and found nothing, a "sin daños" sheet is frozen; with no damages, no damage video and no analysis, no intake is created (the server never invents an empty sheet without an analysis).
  - `GET /inspections/{id}/report(.html|.pdf)`.
  - `GET /inspections/{id}/intake(.html|.pdf)`: staff only, 404 until finalize has frozen an intake. The PDF needs Gotenberg (503 otherwise; use the HTML + browser print).
  - `GET /inspections/{id}/compare`: only for an inspection of kind CHECKOUT with a linked check-in; otherwise 422 (`NOT_CHECKOUT`, `NO_CHECKIN`, `NO_WALKAROUND` when the check-out has no analysed walk-around yet, `NO_CHECKIN_WALKAROUND` when the check-in has none). 404 `NOT_FOUND` for an unknown id, and 404 `NO_CHECKIN` when the linked check-in no longer exists (422 `NO_CHECKIN` is for a check-out with no link).
  - L5 no-DB helpers: `GET /l5/videos`, `GET /l5/files/{path}`, `POST /l5/finalize`, `POST /l5/sheet`, `POST /l5/compare` (see `src/l5/api.ts`).
  - `POST /report/render?format=json|html|pdf`: stateless L4 render of a `rodi.report-input.v1` body.
  - `GET /public/{token}/report.html|.pdf`: the RODI-style printable document behind the customer page.
  - `GET /public/{token}`: what the customer page reads.
  - `GET /vehicles/{plate}/inspections`: find the check-in when doing a check-out.
  - `POST /plate/read`: stateless plate OCR (no DB).
  - `GET /calib/*`, `POST /calib/*`: staff calibration bench session (`/calibracion`), not part of the check-in flow.
  - `POST /decode/tyre {text}`: L1 live decode while the receptionist types a code by hand.
  - `GET /zones`, `GET /schemas/{name}`
- Output contracts: `repo/schemas/*.v1.json`. TS mirrors live in `src/api/types.ts`. **Don't rename keys.** To add an optional key, change the schema + Go struct + `types.ts` together, and tell the backend side.

## 7. Backend status (what works, and the remaining gaps)
Most of the backend is implemented; the real remaining gaps are listed last. Build the UI against the contracts and use the demo paths below where a level is not configured.
- Upload → job → SSE runs end to end (`internal/api/pipeline.go`): `l2.sidewall` emits `tyre.decoded`, `l3.tread` emits `tread.measured`, and a WALKAROUND upload stores AI damage proposals (status PENDING, `damage.proposed` events, then `intake.ready`). All three handlers are always wired by `rodi-api`; when the worker fails, the job ends in `job.failed` and the screen offers manual entry.
- The no-DB `/l5/*` demo routes still work on pre-processed videos (`make demo-seed` / `rodi-grade l5`).
- The L5 intake sheet is frozen by finalize from the damage review stored in the DB (the normal case: no body needed). `Deliver.tsx` sends its local review draft only when the device holds unsynced edits or damages without an id (`draftToSend` in `web/src/l5/sync.ts`); the server then reconciles that draft with the DB. The manual and damage routes (`PUT …/tyres/{pos}`, `PUT …/tread/{pos}`, `POST/PATCH …/damages`, `GET …/compare`, `GET /vehicles/{plate}/inspections`) are implemented and no longer return 501.
- L4 has two gaps:
  - Vehicle fields are blank on the PDF.
  - (Not a gap any more: `Deliver.tsx` finalizes once per inspection, re-reads the frozen report by token on reload, and re-finalizes only when the data fingerprint changes or on "Regenerar".)
- `RODI_DEMO_DIR=testdata/l4` lets `/r/demo-01-brief-example` render without a DB.
- **Manual entry is a first-class path, not an error path.** The brief allows manual input when a level fails ("Introduïu les dades a mà i seguiu"). Every capture screen must have a fast "Introducir a mano".

## 8. Conventions and UX rules (from the brief and the reviews)
- **Language:** UI in Spanish, matching RODI's documents (es). The customer report also has Catalan text. Use their vocabulary: "Confirmado" / "Pendiente de verificar", "Paragolpes delantero, esquina izquierda"…
- **Left/right is the vehicle's own sides, from the driver's seat.** Show the `SideLegend` glyph on every screen with a car diagram. Car diagrams: front at the top, driver's side (left) on the left.
- **AI never auto-confirms.** Every machine-proposed damage starts `PENDING`; only a receptionist tap makes it `CONFIRMED`. Every value carries `source: auto | corrected | manual` and a `confidence`; show low confidence in amber.
- Traffic light for tread depth (mm):
  - < 1.6 illegal (red)
  - 1.6–3 change (orange)
  - 3–4 plan (yellow)
  - > 4 OK (green)
- One-handed, big touch targets, no typing where a tap works. The whole flow should take under 3 min.
- **Walkaround screen spec (ARCHITECTURE §6 + ideation C):**
  - Live preview, record with MediaRecorder.
  - A coverage ring driven by `DeviceOrientationEvent` alpha. Pointing at the car while walking around it turns the phone ~360°.
  - Hint text: "Camine despacio alrededor del coche, a 1–1,5 m".
  - Stop when the ring is ~full.
  - Upload with a progress bar, then show `job.progress` until `intake.ready` → go to Review.
  - Fallback: `systemCamera("video")`.
  - The RODI sample videos are 464×832 to 1280×720, 27–75 s; aim for 720p, ~30–60 s.
- **UploadExisting spec:**
  - Pick photos/videos via `pickFiles`.
  - Assign each to a slot (wheel × sidewall/tread, or walk-around).
  - Auto-guess from image vs video and EXIF orientation where possible.
  - Upload them all with per-file progress.
  - Also reachable from each capture screen as "Subir desde galería".
- **APK (optional, last):**
  - Capacitor wrapping this same app, Android only.
  - Needs JDK 21 and the Android SDK; `npx cap add android`, then `cd android && ./gradlew assembleDebug` / `assembleRelease`; install with `adb install`.
  - Gains: native camera (torch / focus / full-res), no HTTPS requirement, background upload. Use `network_security_config` to talk to the laptop on the LAN.
  - Implement `NativeCapture` in `capture/native.ts`. Screens shouldn't change.
  - Plugin names suggested earlier (`@capacitor-community/camera-preview`, `@capgo/capacitor-uploader`) are **unverified**: check they're maintained before using them. Estimated 4–6 h plus 1–2 h per plugin; only after the web flow works.

## 9. Env vars the frontend reads
- `VITE_L3_ORDER`: tread-method order shown on TreadCapture (default `stick,coin,card`). It comes from the L3 bench result (`rodi-l3-calib` prints it). The worker's matching variable is `RODI_L3_ORDER` (`aruco_stick,eur1_coin,profile_card`).
- Backend URLs are relative (`/api/v1`) through the Vite proxy or the Go server; no env var is needed.

## 10. Where to look for more
- `docs/03-levels/L4/B-shots/*.png`, `REVIEW-customer-page.png`: what the customer page looks like.
- `docs/03-levels/L5/C.md` and `REVIEW.md` §UI: the review screen's interaction design.
- `docs/03-levels/L3/REVIEW.md` §8: the TreadCapture screen behaviour.
- `docs/01-ideation/C-product-platform.md` §2: the original screen-by-screen receptionist flow and the 8-minute demo script.
- `_input/videos-360/*.pdf`: RODI's own report style; match it.
