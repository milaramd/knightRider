# Proposal A: Classical CV, CPU-first, explainable

## 1. Thesis

Control the capture, not the model. A receptionist with no training can still follow a 3-step on-screen guide, put a printed card on a tyre or push in a coin. Each of those turns an open perception problem into a measurement problem that geometry can solve. So: a guided capture UI that rejects bad frames on the phone (blur, exposure, framing), reference objects that put a known mm scale *in the measurement plane*, deterministic OpenCV pipelines whose intermediate images can be shown to the jury ("this is the edge we measured"), grammar-constrained decoding to fix OCR, and a rule engine for every recommendation. ML is used in only two places where it can't be avoided: text recognition on rubber (L2) and, optionally, automatic damage proposals (L5). In both, the deterministic layer around the model (preprocessing, grammar, keyframes, human confirmation) does most of the work. Everything runs on CPU. The RTX 5070 is a nice-to-have, not a dependency.

**Dataset finding that matters for L5:** in `bea.mp4` at 0:26 and `sergi.mp4` at 0:08, the car's front is on the *screen-left* while the camera faces the side. That is the vehicle's **left** side. The PDFs say "izquierda" and are correct in the vehicle frame. The `.txt` sheets use a mirrored convention: the annotator's left/right when facing the car front. Rule to use everywhere: *upright frame, car front on screen-left ⇒ vehicle LEFT side.* It is deterministic and needs no guessing about walk direction.

---

## 2. Methods per level

### L1: Decode transcribed tyre code (100 pts)

| # | Method | How | Accuracy | Failure modes | Effort | Go/Py |
|---|---|---|---|---|---|---|
| 1 | **Tolerant tokenizer + lookup tables (pure Go)** | Normalise (upper-case, unify `/ - .`, collapse spaces, `O→0` inside digit runs), then regex `(P|LT)?(\d{3})\s*/\s*(\d{2})\s*(Z?R|D|B)?\s*(\d{2}(?:[.,]5)?)\s*(\d{2,3}(?:/\d{2,3})?)\s*\(?([A-Z]\d?|ZR|\(Y\))\)?`, DOT `DOT\s*[A-Z0-9 ]*?(\d{4})\b` (last 4-digit group), or 3 digits for pre-2000 tyres. Embedded tables: load index 60–126 → kg (ETRTO), speed letter → km/h (incl. `(Y)`=300+, `ZR`), plus flags `XL`, `M+S`, `3PMSF`, `RF/RFT`. Age = now − ISO week date. | ~100% on well-formed input | Dual load index `91/89`, `C`/`LT` commercial, 3-digit pre-2000 DOT, typos | 3 h | Go, trivial |
| 2 | Same grammar as a PEG parser (`pigeon`) | Formal grammar, better error messages | same | over-engineering | 4 h | Go |
| 3 | LLM parse | Prompt → JSON | ~98%, non-deterministic | hallucinated load index | 1 h | either |

Output keeps `raw`, `normalised` and a `warnings[]` (e.g. "DOT year in future", "week 54 invalid"). The **same grammar is the decoder for L2**. That is the main reason to build L1 carefully.

### L2: Read the sidewall photo (200 pts)

Embossed black on black. Contrast comes only from surface normals, so lighting is everything.

1. **Guided close-ups + illumination flattening + OCR ensemble + grammar-constrained decoding** *(recommended)*
   - *Capture:* two photos per tyre. (a) The size string, framed inside an on-screen horizontal guide box. (b) The DOT oval. Phone flashlight ON, phone held about 20–30 cm away and tilted ~30–45° along the sidewall so the torch rakes across the letters. The in-browser check rejects the shot if Laplacian variance is under the threshold or if more than 5% of pixels are clipped.
   - *Pipeline:* grey → divide by a large Gaussian blur (σ≈25 px) to remove shading → CLAHE → 4 variants (raw-flat, Sobel-magnitude "emboss map", inverted, morphological top-hat) × 3 small rotations (±4°). Each variant goes through **PaddleOCR PP-OCRv4 (CPU, ~150 ms/crop)**. *ML is unavoidable here*: classical glyph recognition on rubber is not good enough.
   - *Decoding:* do not trust any single string. Enumerate candidates per field from character-level alternatives and score them against the grammar. Width ∈ {135…355 step 10}, aspect ∈ {25…85 step 5}, rim ∈ {13…22}, load index ∈ 60–126 and consistent with width (a 205/55R16 cannot be LI 120), speed ∈ known set. DOT week 01–53, year ≤ current. Majority vote across variants. Return per-field confidence.
   - *Accuracy (honest guess):* size string 75–90%, DOT 4 digits 55–75%. The DOT is shallower and often on the other face of the tyre.
   - *Failure:* dirty or worn letters, wet tyres, curved text across a wide crop, the DOT on the inner face. *Effort:* 10–14 h. *Go/Py:* Python worker (Paddle). The grammar decoder is ported or called from Go.
2. **Full-wheel photo → polar unwrap → same OCR.** Use this if the private test set has whole-wheel shots that we did not capture ourselves. Hough circle or ellipse fit on the rim/tyre boundary, `cv2.warpPolar` to a straight band, then the band is tiled into overlapping crops for method 1. Adds robustness to framing we cannot control. 6 h extra. Python.
3. **Tesseract 5 LSTM** with the whitelist `0-9A-Z/` and `--psm 7` on the same preprocessing. Zero model download. About half as accurate on embossed rubber (~40–55%). Useful as an extra voter in the ensemble. 2 h. Go via `gosseract` or Python.
4. **Digit template matching on the emboss gradient map.** Purely classical; works only on clean modern fonts. 8–12 h for little gain. Skip.
5. **VLM API second opinion** (declare it in the README). Use it only when the ensemble's grammar score falls below threshold. Cheap insurance, outside this lens.

If confidence is low, the UI shows the best guess with low-confidence fields highlighted and a numeric keypad. The receptionist corrects it in about 5 s (FAQ manual path).

### L3: Tread depth, 3 zones (300 pts, tie-breaker)

This is where classical geometry beats ML. Depth from a single monocular image cannot reach 0.5 mm. A silhouette in a calibrated plane can.

1. **Tangent-silhouette profilometry with an in-plane scale card ("profile card")** *(recommended, build first)*
   - *Principle:* look along a line tangent to the tread circle. The tread cross-section then appears as a silhouette: ribs on top, circumferential grooves as notches. Every point of that profile lies in **one plane** perpendicular to the view, so one scale factor converts pixels to mm with no parallax. Groove depth = rib-top line − groove-bottom, measured locally from the two neighbouring ribs, as a depth gauge does.
   - *Scale and contrast:* a printed A6 card on 300 g/m² stock with 4 ArUco 4×4 markers (known 20 mm size) and a **magenta edge band**. The receptionist holds the card flat against the tread across its width at the tangent line, so the card lies in the profile plane. A white A4 sheet is placed behind or below as backlight. Segmentation is then trivial: magenta = card, white = groove window, black = rubber.
   - *Capture:* one photo per tyre (two for redundancy). Phone about 20 cm away, in line with the tangent. On a mounted front wheel: steer to full lock and shoot top-down at the front of the tyre. On a loose tyre in the venue (the likely auto-grading set): any tangent. Use full-resolution still capture via `<input type=file capture>`, not `getUserMedia` video frames.
   - *Zones:* the profile gives all 3–4 main grooves in one shot. Shoulder groove nearest the outer sidewall = outer, middle groove(s) = centre, the other shoulder groove = inner. Orientation comes from the side of the image the sidewall text is on, or a "this side faces out" arrow printed on the card.
   - *Accuracy:* 12 MP at 20 cm ≈ 0.05 mm/px, with sub-pixel edge fitting. Expected **±0.2–0.4 mm** if the groove is straight.
   - *Failure modes:*
     - A **wear bar (TWI) near the tangent**. It occludes the groove bottom within about ±6° of the tangent, and it is 1.6 mm tall, so it reads as "1.6 mm". About 20% probability. Mitigation: 2 tangents per tyre and take the max per groove, or tell the user "avoid the ▲TWI mark".
     - Zig-zag grooves: the apparent depth is too shallow. Detect from the notch-shape asymmetry.
     - Mud or stones in the groove.
     - Rear wheels on a car are awkward: shoot about 30° below the rear-most point.
   - *Effort:* 14–18 h including printing and calibrating against the venue depth gauge. Python (OpenCV, `cv2.aruco`). Could be done in Go with gocv, but don't.
2. **Coin-in-groove gauge, quantitative**
   - Push a €1 coin (Ø23.25 mm, gold ring ≈3.5 mm) edge-first into each main groove until it touches the bottom. Photograph face-on.
   - Fit an ellipse to the coin rim: this gives scale and tilt. Find the occluding rib-edge line. Depth = Ø − visible coin height, corrected for parallax (rib edge is ~w/2 in front of the coin plane; error ≈ 4 mm·tan θ). θ comes from the ellipse aspect plus phone pitch from `DeviceOrientationEvent`.
   - Ideal for the demo story (it's the hint in the brief), but expect **±0.5–1.0 mm**: 5° of tilt costs 0.35 mm, and the coin is often not seated on the bottom.
   - Use it as a cross-check and as a quick *binary* gate (gold ring visible ⇒ < 3.5 mm). 8 h. Python.
3. **Wear-bar ratio**: detect TWI bars in the groove from a top view with raking light and compare their exposed height to the groove. Gives a relative depth (scale = 1.6 mm bar). Only works close to legal limit. Use it for flagging "illegal", not for measuring. 6 h.
4. **Short video sweep → SfM/MVS on the tread with ArUco scale** (COLMAP, GPU-accelerated on the 5070). Can reach ~0.3–0.5 mm, but fragile on black low-texture rubber and slow. 20+ h. Python + GPU. Not for a weekend.
5. *Rejected:* monocular depth networks (Depth Anything etc.): relative depth, cm-level error. Phone LiDAR is not exposed to mobile web.

Calibration plan for the tie-breaker: on Saturday, take 30–50 profile-card shots of venue tyres and measure each groove with RODI's depth gauge. Fit a 2-parameter linear correction (bias, gain) per method. Report the mean absolute error (MAE) in the README.

### L4: Customer report (200 pts, jury)

1. **Deterministic rule engine (Go) + HTML template → PDF** *(recommended)*
   - Per wheel: min/mean of 3 zones, traffic light (<1.6 illegal, <3 change, <4 plan, else OK).
   - Axle rules: replace in pairs; if either tyre on the axle is "change" → "Cambiar eje trasero". If the front axle is worse than the rear, recommend rotating the better pair to the rear (industry practice).
   - Wear pattern: inner − outer > 1 mm → "revisar alineación"; centre < edges by > 0.8 mm → overinflation; edges < centre → underinflation.
   - Age: DOT > 6 years → advise, > 10 → replace. Size or load mismatch on an axle → flag.
   - Every rule emits a sentence ID, so text is reproducible and testable.
   - Layout mirrors RODI's sample PDFs: "Confirmado / Pendiente de verificar", plain Spanish/Catalan. Use `html/template` + headless Chromium (`chromedp`) for the PDF.
   - 6–8 h. High jury value for little risk.
2. LLM-written prose on top of the rule output. Nicer wording, but risks inventing claims, which conflicts with "informe honest". At most, polish wording while the rules fix the content.
3. Static PDF form filled by hand. This is the fallback, and it's what they already do.

### L5: 360° video → intake sheet (400 pts, jury)

Classical CV **cannot** reliably find fine scratches on wet white paint in 464×832 video. Even RODI's own sheet says "conviene confirmar". Aim for an *assisted* intake that is fast and well localised, and be honest about it.

1. **Keyframe extraction + deterministic localisation + receptionist confirmation** *(recommended)*
   - *Frame sampling:* Laplacian sharpness, Farnebäck optical-flow magnitude to drop motion blur, pHash dedup → ~24–40 keyframes.
   - *Localisation without ML:*
     - Plate detection (morphology + aspect ratio + Tesseract/Paddle) marks the FRONT and REAR frames and gives the plate number.
     - Wheel ellipses (dark ring + Hough) mark the side frames.
     - The screen side of the front gives LEFT/RIGHT (rule above).
     - Signed horizontal optical flow gives walk direction.
     - Together these map each keyframe to one of 8 sectors on the diagram (front, FL, L, RL, rear, RR, R, FR) and drive automatic zone naming.
   - *UI:* the receptionist scrubs a sector strip and taps a damage spot, picking a type from 6 chips (scratch, dent, chip, crack, missing part, rim scuff). The app stores the crop, timestamp, zone and severity.
   - Target ≤ 90 s per car. 14–18 h (Python worker for frames, TS UI).
2. **Classical anomaly suggestions shown as "Pendiente de verificar"**
   - *Dents:* distortion of reflection lines. Canny + Hough on panel highlights; curvature residual on long straight reflections.
   - *Chips/scratches:* top-hat + blob filter on the panel area. Too noisy on its own; use it to *pre-select* frames for the human.
   - *Symmetry check:* compare L vs R mirrored panel keyframes.
   - Expect a precision of about 20–40%. 10 h.
3. **Check-in vs check-out diff**: match keyframes per sector (ORB + RANSAC homography, then ECC refine), normalise illumination, compute an SSIM map and keep blobs absent at check-in. Works when the same bay and light are used; noisy otherwise. This is a good jury "extra" for 8 h.
4. **ML proposals (only if L1–L4 are done):** YOLOv8/11-seg fine-tuned on CarDD (~4k images, 6 damage classes) on the 5070 (~1 h training), run on keyframes. Alternatively, a VLM API per sector. ML is unavoidable for any real automatic detection; it plugs into the same confirmation UI.

---

## 3. Order of attack

Points per hour and risk, with the L3 tie-breaker in mind:

1. **L1** (3 h, 100 pts). Almost free, and it is the grammar that L2 depends on.
2. **End-to-end skeleton + manual-entry path + L4 rules/report** (8 h, 200 pts). From hour ~12 there is a complete demoable product, and every later level only replaces a manual field.
3. **L3 profile card** (16 h, 300 pts + tie-breaker). Start printing and collecting gauge-labelled data on Saturday morning, because that data is the bottleneck. Do not start L2 until L3 MAE < 0.5 mm on venue tyres.
4. **L2** (12 h, 200 pts). Building on L1.
5. **L5 assisted intake** (method 1, then 3 if time allows). A credible, honest demo, not a model claim.

"One level done well" → L3 is the level to be best at. If time runs out, cut L5 to "keyframes + tap to mark", never cut L3 calibration.

---

## 4. System sketch

```
Phone (mobile web, TS + Vite, PWA)          Laptop (Arch)
 ├ guided capture: <input capture> stills  ─HTTPS─▶ Caddy (TLS, LAN cert or cloudflared tunnel)
 ├ on-device quality gate (canvas:                    │
 │  Laplacian var, clipping, ArUco present via        ▼
 │  js-aruco) → instant "retake"               Go API (chi/echo)
 ├ 360 video upload (MediaRecorder or file)     ├ /v1/inspections, /v1/media (resumable)
 └ confirm / correct screens                    ├ L1 decoder, L4 rules, report (chromedp)
                                                ├ job queue = Postgres table + SKIP LOCKED
                                                └ SSE for progress
                                               Python worker(s) (uv, OpenCV, PaddleOCR-CPU)
                                                ├ l2_ocr, l3_profile, l3_coin, l5_keyframes
                                                └ same code exposed as CLI `rodi-eval`
```

- **Correction script:** `rodi-eval --level 3 --in ./images --out ./json` calls the worker modules directly, with no server and no DB. It writes one JSON file per element, so the graders' script is independent of network or demo state.
- **RTX 5070:** not needed for L1–L4 or the classical L5. Useful only for the optional CarDD fine-tune / YOLO inference, or GPU PaddleOCR (pointless at this volume). Treat it as a bonus node, so the demo still works on battery and CPU only. Blackwell needs CUDA ≥ 12.8 / PyTorch ≥ 2.7; keep that out of the critical path.
- **DB: PostgreSQL 16.**
  - *Load:* 200 cars/day ≈ 200 inspections, ~12 tyre photos, ~40 keyframes, ~10 damage rows each. That is about **15k rows/day** and a few hundred queue jobs/day, trivial for any DB (SQLite would cope too).
  - *Why Postgres anyway:* JSONB for per-level results, `SKIP LOCKED` replaces Redis/NATS as the job queue, the check-in/check-out history needs relational joins, and the owner already runs it. One container.
  - *Media:* local disk, content-addressed (`sha256/ab/cd…`) behind the Go API. MinIO only if multi-node.
  - *Volume:* 12 photos × 3–4 MB + video 15–60 MB ≈ **60–100 MB/car raw**, about 12–20 GB/day at 200 cars. Transcode video to 720p H.264 (ffmpeg, ~8 MB) and keep keyframes plus damage crops; you then retain about 15–20 MB/car (≈ 3–4 GB/day, ~1 TB/year). The hackathon demo itself uses < 2 GB.

---

## 5. Risks and cheapest fallbacks

| Risk | Impact | Fallback |
|---|---|---|
| **Who takes the private L3/L2 test photos?** If RODI shoots them without our card or coin, method 1 can't run | L3 = 0 | **Ask RODI first thing Saturday.** Ship the coin method plus a no-reference heuristic (wear-bar ratio) as the automatic fallback when no ArUco is detected. Print 20 profile cards and hand them to the jury. |
| TWI or stone under the tangent | single groove wrong by 2+ mm | 2 tangents, max per groove, outlier check against neighbouring grooves |
| OCR fails on a dirty or worn sidewall | L2 field missing | Grammar-prefilled numeric keypad (~5 s); FAQ allows manual entry |
| DOT on the inner face of a mounted tyre | no age | Mark "DOT no accesible", report without age |
| Phone camera needs HTTPS | no capture at all | Caddy with `tls internal` + install CA on the demo phone, or `cloudflared tunnel`. Test on Friday night |
| Venue Wi-Fi blocks phone↔laptop | demo dead | Laptop hotspot; recorded backup video of the full flow (FAQ explicitly suggests it) |
| L5 false positives embarrass us | usefulness score | Never auto-confirm. Every machine suggestion is "Pendiente de verificar"; only the receptionist's tap makes it "Confirmado", matching RODI's own reports |
| Left/right confusion in L5 | wrong report | Vehicle-frame rule (front on screen-left ⇒ left side) plus an explicit L/R glyph on the diagram; mention the `.txt` vs `.pdf` mirroring in the demo as proof of rigour |
| Paddle install pain on Arch / Python 3.13 | L2 delayed | Pin Python 3.11 with `uv`; Tesseract (`pacman -S tesseract tesseract-data-eng`) as the minimal path |
