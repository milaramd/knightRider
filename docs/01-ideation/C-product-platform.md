# C — Product, receptionist UX & platform

Lens: the 20% "real usefulness" + 10% presentation, and the plumbing every level depends on. ML internals are out of scope; this doc fixes the **contracts** the ML plugs into.
Priority tags: **P0** = must exist for the demo/grading, **P1** = big jury win, **P2** = nice if time.

## 1. Thesis

Win the jury the way RODI's own reports already do: an **honest assistant, not an oracle**. The phone walks a receptionist who knows nothing about tyres through a fixed 9-step capture with ghost overlays and instant quality checks, so the models get good input. Every AI output arrives as a **proposal** that a person confirms, edits or overrides with one tap. Each damage ends up "Confirmado" or "Pendiente de verificar", the same as RODI's PDFs. When a level fails, manual entry keeps the flow going (the FAQ allows this). The backend is deliberately boring: one Go binary that serves the PWA, the API, tus uploads, the job queue and the reports, on Postgres, plus one stateless Python GPU inference service. The grading CLI calls the same inference code, so the scored path and the demo path never drift apart.

## 2. Receptionist flow (target ≤ 3 min, zero training)

Fixed order, big buttons, one instruction per screen, Spanish UI. Side naming is set **once and shown on every screen**: "izquierda = lado conductor", meaning the vehicle's own left from the driver's seat. The sample `.txt` and `.pdf` files contradict each other on this (bea, sergi), so the UI must remove the ambiguity. **P0.**

| # | Screen | What happens | Time |
|---|--------|--------------|------|
| 0 | **Nueva recepción** | Plate field. Optional plate photo goes to OCR as a P2 extra. If the plate has an open check-in, offer a "Check-out" button. | 10 s |
| 1 | **Mapa de ruedas** | Top-view car SVG with the 4 wheels. The next wheel pulses. Order FL→FR→RR→RL matches a natural walk around the car. | — |
| 2 | **Flanco (×4)** | Live viewfinder with a **ghost arc** for the tyre shoulder and a dashed box "pon el código aquí". Auto-shutter fires when blur, exposure and fill all pass for 500 ms. Torch toggle on Android: low-angle light brings out embossed text. Shows a decoded preview ("205/55 R16 91V · 2023") with **✓ / Editar**. | 4×15 s |
| 3 | **Banda (×4)** | Ghost overlay with a tread band rectangle plus a **€1 coin circle target** in the centre groove (protocol from the L3 agents). 1–3 shots, auto-shutter, torch forced on for raking light. Shows 3 bars (int/centro/ext) with a traffic light, or "Pendiente" while the job runs. | 4×15 s |
| 4 | **Vuelta 360°** | Records video. A **progress ring** fills from accumulated gyroscope yaw: pointing the phone at the car while walking around it turns the device 360°. Ring segments are coloured by covered sector. Warnings: "más lento", "aléjate", "poca luz". Stop is allowed at ≥330° or by manual override. | 45–60 s |
| 5 | **Revisión** (runs while uploads finish) | Wheels table plus damage list with crops. Each damage has 3 buttons: **Confirmar / Pendiente / Descartar**, plus "Añadir daño" (tap on the diagram, then pick type). Wheels show an edit pencil. | 30 s |
| 6 | **Entregar** | Generates the customer link as a QR code or WhatsApp share, a PDF to print and sign, and the intake sheet. | 10 s |

**Quality gates (client-side, P0).** Each runs on a downscaled 320 px canvas in about 5 ms per frame:
- **Blur**: Laplacian variance above a calibrated threshold.
- **Exposure**: luma histogram, under 5% clipped at either end.
- **Distance/fill**: the coin circle or tyre arc must fill the overlay, checked with a cheap edge-density check inside the ghost region.

A failed check never blocks. After 10 s the UI shows "Usar igualmente" and tags the media `quality.forced=true`, which feeds confidence downstream.

**Manual fallback per level (P0).**
- L1/L2: a masked input `___/__ R__ ___X DOT ____` with a numeric keypad. Decoding runs live and client-side, ported from the Go decoder via a shared JSON table.
- L3: three ±0.1 mm steppers per wheel, or a single "medido con profundímetre" value.
- L5: tap on the diagram, pick a zone, type and severity.
- Everything stores `source: auto|corrected|manual`, so the jury can see the honesty.

**Offline tolerance (P1).** Each capture is written to IndexedDB first, then uploaded with tus-js-client, which resumes after Wi-Fi drops (the fingerprint is kept in localStorage). A service worker caches the app shell. The receptionist never waits on the network: screens 2–4 move on immediately and screen 5 fills in over SSE.

## 3. Capture & upload layer: methods ranked

Owner-set ranking: (1) mobile web with in-browser photo/video capture, (2) uploading existing photos/videos, (3) an Android APK, optional. Same TS codebase throughout.

1. **Mobile-web PWA, hybrid capture (recommended, P0).**
   - Viewfinder: `getUserMedia({video:{facingMode:'environment', width:{ideal:3840}}})` with canvas overlays.
   - Stills: `ImageCapture.takePhoto()` on Chrome Android gives full sensor resolution and the torch via `applyConstraints({advanced:[{torch:true}]})`. Where that's missing (iOS Safari), use the full video track resolution.
   - 360° video: `MediaRecorder` at 1080p ~6 Mbps. It produces webm/VP9 on Android and mp4/H.264 on iOS; the server normalises both with ffmpeg.
   - Yaw: `DeviceOrientationEvent` (iOS needs `requestPermission()` on a tap).
   - **Fallback inside tier 1: `<input type="file" accept="image/*" capture="environment">`** (P0, ~20 lines). Opens the native camera, so you get full resolution, autofocus, HDR and EXIF, but no live overlay and no quality gate before the shot. Best raw quality for L2/L3; quality is checked after the shot instead. Ship it as a "Cámara del sistema" toggle on screens 2–3.
2. **Upload existing photos/videos** (P0 for the demo and grading). Drag-drop on the desktop UI, multi-file on the phone. Needed to replay the 5 sample videos.
3. **Android APK via Capacitor (optional, P2).** It wraps the *same* Vite+React app. **The UI code must be 100% shared**: the native parts live behind one `CaptureProvider` interface (`web` | `native`), chosen at runtime with `Capacitor.isNativePlatform()`. No forked screens. Android only, sideloaded; no Play Store, no iOS.
   - **Build on Arch:**
     1. Install JDK 21 (`jdk21-openjdk`) and Android SDK cmdline-tools, then `sdkmanager "platform-tools" "platforms;android-35" "build-tools;35.0.0"`.
     2. `npm i @capacitor/core @capacitor/cli @capacitor/android && npx cap init rodi es.rodi.vision --web-dir dist`, then `npx cap add android`.
     3. For each build: `npm run build && npx cap sync android && cd android && ./gradlew assembleDebug`. For a signed build, use `./gradlew assembleRelease` with a keystore in `gradle.properties`.
     4. Install with `adb install -r app-release.apk`.
   - **What it adds over the PWA:**
     - Native camera through `@capacitor-community/camera-preview`: torch, tap-to-focus and full-resolution stills on every Android browser engine, with our overlays drawn over the native preview.
     - Camera access doesn't depend on HTTPS, because native plugins skip the secure-context rule.
     - Background or foreground-service upload, so a capture survives the screen locking or the app switching (e.g. `@capgo/capacitor-uploader`; check it's still maintained before relying on it).
     - Works against a self-signed or plain-HTTP LAN backend: allow the laptop IP in `res/xml/network_security_config.xml` (a cleartext domain, or trust a bundled `raw/` CA) and send API calls through `CapacitorHttp`, so they go through the native network stack.
   - **What it costs:** about 4–6 h for the first working APK (SDK setup, permissions in `AndroidManifest.xml`, signing, WebView quirks), plus 1–2 h per native plugin. Only start this after L1–L3 and the PWA flow are green, at the earliest Saturday evening. If it slips, nothing is lost, because the PWA is the same app.

**HTTPS on the venue network** (getUserMedia requires a secure context). Ranked:
1. **Tailscale `tailscale serve --https=443 localhost:8080`**. Real Let's Encrypt cert on `laptop.tailnet.ts.net`, with the phone on the tailnet. Works around Wi-Fi client isolation (falls back to DERP relays), traffic stays private, and there's no body-size limit.
2. **`cloudflared tunnel --url http://localhost:8080`** (quick tunnel, no account). Public HTTPS URL in 5 s. The 100 MB request-body cap is exactly why uploads are chunked. Depends on venue internet.
3. **Laptop hotspot + Caddy `tls internal` / mkcert**. `nmcli dev wifi hotspot`, then install the mkcert root CA on the Android phone. Works fully offline and is the plan for when the venue Wi-Fi dies. Painful on iOS, so test it on Friday.
- Tailscale Funnel only if a jury member's own phone must open the customer link. Otherwise use the cloudflared URL for that.

**Upload protocol.** tus 1.0 via `github.com/tus/tusd/v2/pkg/handler` mounted at `/files/`, with 8 MB chunks. Metadata carries `inspection_id, kind, wheel_pos, captured_at, quality`. A `PostFinish` hook inserts the `media` row and enqueues the job in the same transaction. Do it in this order: start with plain multipart, then switch to tus on Saturday morning.

## 4. System architecture

```
Phone PWA (Vite+React+TS) ──HTTPS──► rodi-api (Go, single binary)
   tus /files/ · REST /api · SSE /api/inspections/:id/events · static PWA (embed.FS)
        │ pgx/sqlc                         │ River workers (in-process)
        ▼                                  ▼
   Postgres 17 ◄── LISTEN/NOTIFY ── jobs: transcode, extract_frames, ocr_sidewall,
        ▲                                 tread_depth, damage_scan, render_report
        │                                  │ HTTP/JSON (multipart)
   ./data/media (local FS, content-addressed)   ▼
                                    rodi-infer (Python, FastAPI, RTX 5070, CUDA 12.8)
                                    POST /v1/sidewall /v1/tread /v1/damage  (stateless)
   gotenberg (Chromium) ◄── HTML → PDF
```

- **Frontend: Vite + React + TS + Tailwind** (P0). Builds to a static bundle the Go binary embeds, so there's no Node server at runtime. SvelteKit's SSR adds nothing here. React has the most examples for camera, canvas and SVG work, and LLM-assisted coding is most reliable with it. Add TanStack Query for fetching and `vite-plugin-pwa` for the service worker.
- **Go API: stdlib `net/http` ServeMux** (Go 1.22+ method/path patterns) plus a couple of middlewares. Swap in chi only if route groups get messy. **pgx v5 + sqlc** gives typed queries with no ORM. `goose` for migrations.
- **Queue: River** (Postgres-native). Enqueuing in the same transaction as the media insert means no lost jobs. It brings retries with backoff, a UI (`riverui`), and nothing extra to run. NATS or Redis would add a service for zero gain at this scale.
- **Workers.** Go River workers orchestrate the pipeline: ffmpeg transcode, frame sampling, calls to the inference service, writing results. **The Python service stays stateless and never touches the DB.** That isolates the CUDA/PyTorch dependency mess (sm_120 needs the cu128 wheels), keeps it restartable, and lets it run on another machine if needed.
- **Results back to the phone: SSE** (P0). It's one-way, auto-reconnects with `Last-Event-ID`, and passes through cloudflared and Tailscale without trouble. Workers `NOTIFY inspection_<id>` and the API fans out. WebSockets aren't needed.
- **Storage: local FS** at `data/media/sha256[0:2]/sha256.ext`, behind a `BlobStore` interface. MinIO/S3 is a config switch later, not a weekend task.
- **PDF: Gotenberg** renders the same HTML templates (`html/template`) with print CSS. The customer page and the PDF are one template.

**DB choice under realistic load.**

| | Hackathon | Real shop, 200 cars/day |
|---|---|---|
| Media | ~50 cars, ~10 GB | 20 photos × ~3 MB + 60 s video (~45 MB at 6 Mbps; stored transcoded 720p ~20 MB) + ~60 frames/crops × 150 KB ≈ **~140 MB/car → ~28 GB/day raw, ~8 TB/yr**. Keep originals 90 days, then only derivatives (~25 MB/car → ~1.8 TB/yr). |
| Rows | trivial | ~1 inspection + 4 tyres + 4 tread + 25 media + ~8 damages + ~12 jobs ≈ **55 rows/car → 11 k/day → ~4 M/yr** |

Honest verdict: **SQLite (WAL) could handle this volume with ease.** Postgres isn't required for throughput. It's chosen because:
- River needs it, and gives a transactional queue.
- LISTEN/NOTIFY drives SSE.
- Several writer processes, possibly on two machines (API + workers on the laptop, a cloud VM later).
- JSONB for model outputs.
- A multi-centre RODI rollout ("Centro" field on the report) is plainly a client-server DB.
- Cost is one `docker run postgres:17`.

Media stays out of the DB.

## 5. Data model & API

**Tables (P0).** Enums in caps.

- `vehicles(id, plate UNIQUE, make, model, color)`
- `inspections(id, vehicle_id, kind CHECKIN|CHECKOUT, checkin_id NULL, status CAPTURING|PROCESSING|REVIEW|DONE, order_no, odometer_km, centre, created_by, started_at, finished_at, public_token)`
- `media(id, inspection_id, kind SIDEWALL|TREAD|COIN|WALKAROUND|FRAME|CROP|PLATE, wheel_pos FL|FR|RL|RR NULL, sha256, path, mime, w, h, duration_ms, t_ms NULL, parent_media_id NULL, quality JSONB)`
- `tyres(id, inspection_id, wheel_pos, raw_text, width_mm, aspect_pct, construction, rim_in, load_index, load_kg, speed_symbol, speed_kmh, dot_week, dot_year, age_years, confidence, source AUTO|CORRECTED|MANUAL, media_id)`
- `tread_readings(id, inspection_id, wheel_pos, inner_mm, centre_mm, outer_mm, min_mm, status ILLEGAL|CHANGE|PLAN|OK, method, confidence, source, media_ids[])`
- `damages(id, inspection_id, seq, zone, side LEFT|RIGHT|CENTRE, type SCRATCH|DENT|CHIP|CRACK|SCUFF|MISSING|FADED|OTHER, description, severity LOW|MED_LOW|MED|MED_HIGH|HIGH, status PENDING|CONFIRMED|REJECTED, source AI|MANUAL, confidence, t_start_ms, t_end_ms, overview_media_id, crop_media_id, bbox JSONB, diag_x, diag_y, group_id, checkin_damage_id NULL)`
- `reports(id, inspection_id, kind CUSTOMER|INTAKE|COMPARE, version, html_path, pdf_path, created_at)`
- `events(id, inspection_id, type, payload JSONB, at)` gives an audit trail of who confirmed what.

`zone` is a fixed enum of about 32 panels. Each maps to an SVG anchor and Spanish label, e.g. `BUMPER_FRONT_L` → "Paragolpes delantero, esquina izquierda" or `DOOR_REAR_R`, `ROOF`, `WHEEL_FL`, `MIRROR_L`, `HEADLIGHT_L`, `FUEL_FLAP`. It lives in `shared/zones.json` and both Go and TS import it.

**REST endpoints** (P0 unless marked):
```
POST   /api/inspections                {"plate":"6494 MGP","kind":"CHECKIN"}         → {"id":"insp_01J…","public_token":"…"}
GET    /api/inspections/:id            full aggregate (vehicle, tyres, tread, damages, media URLs, job states)
POST   /files/  (tus)                  Upload-Metadata: inspection_id, kind, wheel_pos
GET    /api/inspections/:id/events     SSE: event: tyre.decoded | tread.measured | damage.found | job.failed | report.ready
POST   /api/decode/tyre                {"text":"205/55 R16 91V DOT 3423"} → L1 JSON (sync)
PUT    /api/inspections/:id/tyres/:pos {"raw_text":"205/55R16 91V","dot":"3423","source":"MANUAL"}
PUT    /api/inspections/:id/tread/:pos {"inner_mm":4.1,"centre_mm":4.4,"outer_mm":3.9,"source":"CORRECTED"}
POST   /api/inspections/:id/damages    {"zone":"DOOR_REAR_R","type":"DENT","severity":"MED","diag_x":0.71,"diag_y":0.62}
PATCH  /api/inspections/:id/damages/:d {"status":"CONFIRMED"} | {"merge_into":"dmg_…"}
POST   /api/inspections/:id/finalize   → renders reports, returns links
GET    /r/:public_token                customer HTML (no auth, unguessable token)
GET    /api/inspections/:id/report.pdf | intake.pdf | compare.pdf (P1)
GET    /api/inspections/:id/compare    (P1) {"new":[…],"existing":[…],"not_seen":[…]}
```
Example SSE payload:
`{"type":"tread.measured","wheel_pos":"RL","inner_mm":2.6,"centre_mm":2.9,"outer_mm":2.7,"min_mm":2.6,"status":"CHANGE","confidence":0.78}`

**Correction script contract (P0: this is 60% of the points' plumbing).** It's a single Go binary `rodi-grade`, which calls `rodi-infer` over HTTP; it doesn't need the DB or the API. Run it with `make grade IN=… OUT=…`, which starts infer through docker compose if it isn't already running.

```
rodi-grade l1 --in codes.txt  --out out/      # one line = one element → out/<n>.json
rodi-grade l2 --in photos/    --out out/      # one image = one element → out/<stem>.json
rodi-grade l3 --in tyres/     --out out/      # one element = one image, or one dir of 1–3 images
rodi-grade all --in root/ --out out/ [--stdout-jsonl]
```
Rules:
- Exit code 0 even when an element fails: that element's JSON carries `"ok":false,"error":"…"`. A summary goes to `out/_summary.json`.
- Every numeric field is present, with `null` where unknown. Units are in the key names.

L1/L2 (`schema: rodi.tyre.v1`):
```json
{"schema":"rodi.tyre.v1","element":"IMG_0412.jpg","ok":true,
 "raw_text":"205/55 R16 91V DOT XXXX XXXX 3423",
 "width_mm":205,"aspect_pct":55,"construction":"R","rim_in":16,
 "load_index":91,"load_kg":615,"speed_symbol":"V","speed_kmh":240,
 "dot_week":34,"dot_year":2023,"age_years":3,
 "confidence":0.91,"fields_confidence":{"size":0.97,"load_speed":0.88,"dot":0.74},"elapsed_ms":2140}
```
L3 (`schema: rodi.tread.v1`):
```json
{"schema":"rodi.tread.v1","element":"tyre_07","ok":true,"images":["a.jpg","b.jpg"],
 "inner_mm":3.4,"centre_mm":3.7,"outer_mm":3.2,"mean_mm":3.43,"min_mm":3.2,
 "status":"PLAN","method":"coin_ref+groove_profile","reference":"EUR1_COIN","confidence":0.7}
```
`age_years` is computed against a `--ref-date` flag (default today) so the result is reproducible. Before the event, ask the RODI Digital team for the exact input layout and key names, and adapt only the thin I/O shell. The shared logic lives in `internal/tyre` (Go) and `rodi_infer/` (Py).

## 6. Reports

**L4 customer report (P0)**, `/r/:token`, mobile-first, also printed via Gotenberg:
- Header like RODI's PDFs: plate, vehicle, colour, date, Nº de orden/Km/Centro.
- **Car top-view with 4 tyre chips** coloured by traffic light (red <1.6 "Ilegal", orange 1.6–3 "Cambiar", yellow 3–4 "Planificar", green >4 "Correcto"). Each chip shows min mm and a 3-segment bar for int/centro/ext.
- Recommendation engine (pure Go func, unit-tested), per axle:
  1. Any wheel <1.6 → "**Sustituir eje {delantero|trasero} — no circular**".
  2. Any 1.6–3 → "Cambiar eje …". Tyres are replaced in pairs.
  3. Any 3–4 → "Planificar cambio en ~N meses". This uses a flagged assumption of about 1 mm per 10–15 k km, labelled "estimación".
  4. Inner−outer difference over 1.5 mm → "desgaste irregular: revisar alineación". Centre lower than both edges by >1 mm → "posible sobrepresión"; edges lower than centre → "posible baja presión".
  5. DOT age ≥ 6 years → "revisar envejecimiento"; ≥ 10 → "recomendado sustituir".
  6. Size/load/speed mismatch across an axle → flag.
  7. When only 2 new tyres are fitted, "montar los nuevos en el eje trasero" (standard practice).
- Every number shows its source badge ("medido por IA · confianza media" / "medido con profundímetro"). That's the honesty point.

**L5 intake sheet (P0)**, cloned from RODI's PDF layout so the jury recognises it immediately:
- Page 1: header table, summary sentence (template-generated: "Se han detectado N desperfectos… los puntos 1 a 3 corresponden a un mismo golpe"), damage table (Nº / Zona / Estado, with **Confirmado in red, Pendiente de verificar in amber**), and a "Sin daños apreciables en: …" line computed as zones covered by the walkaround minus zones with damages.
- **Plus the thing RODI's PDFs lack but the brief's slide 9 shows: a top-view car SVG with numbered red pins** placed at each zone's anchor plus `diag_x/diag_y` jitter.
- Pages 2+: per damage, the **overview frame + zoomed crop with a red ellipse and numbered dot**, description and Estado. Crops come from the `bbox`.
- Last page: the "Conformidad del cliente" block with signature boxes, copied as-is.
- `group_id` merges same-incident items, as RODI did with elisenda items 1–4.

**Check-in vs check-out (P1).** Side-by-side diagram with three colours: grey = existing at entry, red = **new**, dashed = entry damage not seen at exit (likely occlusion, not a repair). Matching uses same zone + type + diagram distance < threshold, and the receptionist confirms each "new" item. Output is `compare.pdf`, "Informe de salida".

## 7. Demo script (8 min) + backup

1. **0:00 Hook (30 s).** "Recepción en menos de 3 minutos, sin formación." Show the phone mirrored with `scrcpy` on the projector.
2. **0:30 Live capture (3 min).** Use a real tyre from the room: sidewall auto-shutter → decoded code → coin+tread → 3 bars with traffic light. Do 1 wheel live, the other 3 "ya capturadas" (seeded).
3. **3:30 360° (1.5 min).** Walk around the jury's car, or play `elisenda.mp4` through upload with the progress ring. The damages stream in over SSE.
4. **5:00 Review (1 min).** Confirm 2, mark 1 Pendiente, discard a reflection false positive, merge 3 into one golpe. The point to make: the human stays in charge.
5. **6:00 Deliverables (1 min).** Scan the QR for the customer page on a jury member's phone, then show intake.pdf next to RODI's own PDF.
6. **7:00 Check-out compare (30 s, P1)**, then **7:30** run `rodi-grade` on a folder live and show the JSONs plus measured L3 error from our own depth-gauge tests.

**Backup (P0, prepared Saturday night):**
- Seed DB with all 5 sample videos pre-processed (`make demo-seed`).
- `RODI_REPLAY=1` serves cached inference results if the GPU or infer service dies.
- Pre-recorded 3 min screen capture of the full flow.
- Laptop hotspot + mkcert path tested.
- Printed intake PDF in hand.
- Manual-entry path rehearsed: if L2 OCR fails live, type the code. The FAQ says the levels after it still score.

**Overall importance ranking:**
1. Grading CLI and JSON contract
2. Manual fallback + confirm step
3. Guided capture with quality gates
4. Intake sheet in RODI style with diagram
5. Customer report + axle logic
6. HTTPS/upload robustness
7. Demo backup
8. Check-out compare
9. Offline queue
10. Capacitor APK (optional tier 3), MinIO, plate OCR
