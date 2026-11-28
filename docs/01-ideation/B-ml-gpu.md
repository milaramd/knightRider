# Ideation B — ML/AI-heavy, RTX 5070 Laptop (8 GB) + optional hosted VLMs

## 1. Thesis

Use the GPU for perception, where it is the right tool: OCR on rubber, damage and car-part segmentation, viewpoint classification, crop embeddings. Do not use it for measurement or business logic. L1 and L4 are deterministic Go. L3 (300 pts plus the tie-breaker) is a metrology problem. No 2026 monocular-depth model gives ±0.5 mm on black rubber from one phone photo, so L3 gets a **reference-object protocol plus classic CV**. ML handles only segmentation and edge finding there. L2 and L5 are where models earn points. For each, run a **local pipeline that works offline**, use a **hosted VLM (Claude / Gemini) as a verifier or fallback**, and put a **human confirm step** in the UI. RODI's own reports separate "Confirmado" from "Pendiente de verificar", so this step matches their workflow. Python runs only as one GPU worker (FastAPI, `uv` venv) behind a Go API. VRAM is planned so that everything fits in 8 GB at once, except the optional 8B VLM.

Accuracy figures below are **my estimates, not measurements**, unless marked as measured. Section 4 explains how to replace them with real numbers on Saturday.

---

## 2. Methods per level

### L1 — Decode transcribed tyre code (100 pts)

| Rank | Method | Notes |
|---|---|---|
| **1** | **Go parser: regex + lookup tables** (`internal/tyre/decode.go`) | Grammar: `(?P<w>\d{3})\s*/\s*(?P<a>\d{2,3})\s*(?P<c>Z?R|D|B)\s*(?P<rim>\d{2}(?:\.\d)?)\s*(?P<li>\d{2,3})(?:/\d{2,3})?\s*(?P<si>[A-HJ-NP-Z]|ZR|\(Y\))`, plus `DOT …(\d{4})$` for week/year. Load index 60–150 maps to kg (ETRTO table), speed symbol maps to km/h. Age = now − ISO week. Also handle `XL`/`RF`/`M+S`, `LT`/`P` prefixes, 3-digit pre-2000 DOT (flag as >20 years), and `ZR`. Accuracy ~100% on clean input. Effort 3 h including table tests. 0 VRAM. |
| 2 | Parser + **fuzzy normaliser** | Fixes OCR-like confusions before parsing (`O→0`, `I→1`, `S→5`, `B→8` in digit slots; `,`→`/`). Shared with L2. Effort +1 h. |
| 3 | LLM fallback (hosted, or local Qwen3-VL text mode) when the regex fails | Returns JSON in the same schema, then the Go validator re-checks it. Use only for really malformed strings. Effort 1 h. Adds latency of about 1–3 s. |

Wrapping: pure Go, used directly by the correction CLI `rodi-grade l1 <file>`.

### L2 — Read the sidewall from a photo (200 pts)

Embossed black-on-black text, curved, often with partial DOT. The hard part is detection and contrast, not recognition.

| Rank | Method | How it works | Acc. (est.) | VRAM / latency | Effort |
|---|---|---|---|---|---|
| **1** | **Local ensemble: tyre-circle unwrap → PP-OCRv5/v6 → grammar-constrained voting, with hosted VLM as tie-breaker** | (a) Hough / ellipse fit on the rim (or a YOLO11-seg "tyre/rim" mask) → polar unwrap of the sidewall annulus into a straight strip. (b) Build 3–4 contrast variants: CLAHE, morphological top-hat, Sobel-magnitude ("embossing to edges"), inverted. (c) PaddleOCR detection + recognition on each variant and on 0°/180° flips. (d) Score each candidate string against the L1 grammar and plausibility checks (aspect ∈ {25…85 step 5}, rim 13–22, LI consistent with width). Highest score wins. (e) If below threshold, send the original crop plus the unwrapped strip to a hosted VLM with the JSON schema, then re-validate in Go. | Size code 75–90%, DOT date 50–70% | PaddleOCR server models ~0.5 GB VRAM, about 150 ms per variant. Hosted fallback 2–5 s | 10–12 h |
| 2 | **Hosted VLM only** (Claude / Gemini, two crops: full sidewall + zoom) | Prompt with the schema. Ask for `null` instead of guesses. Validate with the L1 parser. | 70–90% size, 50–75% DOT | 0 local; 2–6 s; needs venue Internet and an API key | 3 h |
| 3 | **Local VLM: Qwen3-VL-4B-Instruct Q4_K_M** via `llama-server` (llama.cpp) or Ollama | Same prompt as #2, offline. Q4 GGUF ~3.3 GB, comfortable in 8 GB. 8B Q4 (~6.1 GB) would fill the card and cannot share it. | 55–80% size, 30–60% DOT | ~4.5 GB at runtime, 2–4 s | 3 h |

**Capture protocol** (guided in the web UI with an overlay ring): photo 1 frames the whole wheel with the size code at 12 o'clock. Photo 2 is a close-up of the DOT oval. Use the phone flash, held **at 30–45° to the sidewall rather than straight on**, so the flash rakes across the embossing. The UI asks for a retake if the Laplacian variance (blur) is below threshold. DOT is often printed on one side only; the UI says "no DOT? photograph the other side".

**Failure modes:** worn or dirty lettering; the DOT on the inboard side; the VLM inventing a plausible `91V` (a grammar match is not proof, so keep per-field confidence and show low-confidence fields in amber for manual edit).

Wrapping: Python worker `POST /ocr/sidewall` returns `{size:{…}, dot:{week,year}, candidates:[…], conf}`. Go applies the L1 decoder to the chosen string.

### L3 — Tread depth, 3 zones, ±0.5 mm (300 pts + tie-breaker)

Monocular depth (Depth Anything V2/3, Metric3D) gives *relative* shape. Its metric error at 10–20 cm range is several mm, so it cannot score here. Phone LiDAR is also out: its resolution is cm-class, and it is not reachable from a mobile browser. **The winning approach is to photograph a reference object that sits physically in the groove, and measure that object.**

| Rank | Method | How it works | Acc. (est.) | Effort |
|---|---|---|---|---|
| **1** | **ArUco depth stick** | A rigid strip (laminated card on a steel ruler, or 3D-printed) printed with two ArUco markers and a 0.5 mm tick scale whose **zero is the strip's end**. The receptionist pushes the stick into the groove until it bottoms out, **pressed against the groove wall facing the camera**, and takes one photo from the side at roughly tread-surface height. CV steps: ArUco detection → homography → rectified scale in mm/px (at 15 cm from the phone, ≈25–40 px/mm). Then segment the **rib top edge** where it occludes the stick (OpenCV gradient along the stick axis; SAM 2.1-tiny with a point prompt as a robust alternative). Depth = stick-end-to-edge distance in mm. Photo = zone. 3 photos give inner/centre/outer. | **±0.2–0.4 mm** if the stick bottoms out. Sub-pixel edge, marker-based scale | 8–10 h (print + CV + tests) |
| 2 | **€1-coin sagitta** (uses the brief's hint, nothing to print) | Insert a €1 coin (Ø 23.25 mm) vertically into the groove against the near wall. Photograph it face-on. Fit a circle to the visible arc: the known radius gives the scale, so no separate scale object is needed. The rib edge is a chord. Depth = distance from chord to circle bottom = R − √(R² − (c/2)²), taking the hidden segment. Same rib-edge segmentation as #1. | ±0.3–0.6 mm. Weaker when depth is large, because the arc is short; coin rim reflections hurt the fit | 6–8 h; shares code with #1 |
| 3 | **Multi-view reconstruction of a short tread video** (MASt3R / VGGT-class feed-forward reconstruction, scaled by a coin or ArUco) | 3–5 s sweep across the tread under phone torch → dense point cloud → fit rib-top plane and groove-bottom plane per zone. | ±0.5–1.5 mm. Fails on texture-less rubber and motion blur. VRAM 6–8 GB at reduced resolution | 14 h+, research-grade |
| 4 | **Monocular relative depth calibrated by the wear bar** | DA-V2/DA3 relative depth; depth = 1.6 × (rib − bottom)/(TWI bar − bottom). The only no-reference-object option. | ±1–2 mm | 6 h |

**Capture protocol for #1:** "Wheel turned, groove facing you. Stick in groove → touching bottom → leaning on the near wall. Phone at tyre height, 15 cm away, flash ON. One photo per groove: inner, centre, outer." The live web overlay detects the ArUco marker in-browser (js-aruco or OpenCV.js) and blocks the shutter until the marker is sharp and the stick axis is within 10° of vertical. Under 20 s per tyre, which fits the 3-minute budget.

**Failure modes:** stick resting on a sipe or a stone instead of the groove bottom (mitigation: per zone, take the max of 2 readings); a rounded rib edge.

**Open question for RODI on Saturday morning:** does the private L3 test set use *our* protocol, so their photos include our stick or coin, or their own generic photos? If generic, method #4 is the only automatic path and we should invest there. Ask the RODI team first thing.

Wrapping: OpenCV is enough for #1 and #2, so the core can be **Go + gocv** (ArUco and Canny are available there). Put it in a Python worker only if SAM is needed. Endpoint `POST /tread/measure` returns `{zones:{inner,centre,outer}, mm, method, conf, debug_png}`. **Always return the debug overlay**: jurors trust a visible line on the stick.

### L4 — Customer report (200 pts)

| Rank | Method | Notes |
|---|---|---|
| **1** | **Deterministic rules + Go `html/template` → PDF (headless Chromium/Gotenberg)** | Rules: per-wheel minimum zone gives the traffic light. Axle recommendation if any wheel is <3 mm, or if the same axle differs by >2 mm. Uneven wear: inner − outer >1 mm → suggest alignment check; centre > shoulders → over-inflation. DOT age >6 years gives a warning and >10 years recommends replacement. Mirror RODI's PDF layout (header, summary, table, detail). 6 h. Effort is in layout, not ML. |
| 2 | Rules + **LLM-written plain-language summary** (hosted or local Qwen3 text) | The LLM receives only the computed JSON and writes 3 sentences in Spanish or Catalan. Numbers stay templated so they cannot be hallucinated. +2 h. |
| 3 | Fully LLM-generated report | Rejected: not reproducible, risk of invented numbers, conflicts with "informe clar i honest". |

### L5 — 360° video → located damage sheet (400 pts)

| Rank | Method | Models | Acc. (est. on these 5 videos) | VRAM / latency | Effort |
|---|---|---|---|---|---|
| **1** | **Hybrid: local geometry + hosted VLM for damage judgement + human confirm** | Local: YOLO11-seg trained on Ultralytics **Carparts-seg** (parts) + side/viewpoint logic (see §3) + DINOv2-S/SigLIP crop embeddings for dedup. Hosted: Claude or Gemini receives **keyframe + part-mask overlay + crop** and returns `{damages:[{part, type, bbox, severity, confidence}]}`. | Recall ~50–70% of GT items, including the "obvious" ones (elisenda rear impact, jordi missing hubcap / oxidised headlights / sun-burnt roof). Precision is the risk: reflections and water drops. | ~1.5 GB local; 40–80 keyframes × 3 s hosted ≈ 2–4 min (run in parallel, 8 requests at a time → ~30 s) | 16–20 h |
| 2 | **Fully local: YOLO11 damage detector fine-tuned on CarDD + parts overlap + Qwen3-VL-4B verifier** | Train `yolo11s-seg` on CarDD (≈4k images, 6 classes: dent, scratch, crack, glass shatter, lamp broken, tire flat), ~1–2 h on the 5070 at imgsz 640. Every detection is cropped and sent to Qwen3-VL-4B: "is this real damage or reflection/water/dirt?" | Recall 30–50% (CarDD is close-up, high-res photos; our frames are 464 px wide and wet). Offline. | ~5 GB both loaded; ~10 fps detection, 2 s per verified crop | 14 h (+ training run) |
| 3 | **Open-vocabulary: SAM 3 text prompts / Grounding DINO / YOLO-World** ("scratch", "dent", "missing hubcap") | Good for *parts* and missing items, weak for subtle damage concepts. SAM 3 (~3.45 GB, gated HF weights, needs an access request) is the best of these. | Recall 20–40% on subtle damage | 4–6 GB | 8 h |

**Capture protocol:** landscape, 1080p if the phone allows it, walk **clockwise starting at the front-left corner** (enforced by an on-screen arrow), 1.5–2 m from the car, ~40 s, a second low pass for the sills is optional. Even with a fixed walk direction, side detection must not depend on it (see §3).

Wrapping: Python worker `POST /video/inspect` (async job). Go writes jobs to Postgres and polls. Results are stored as `damage_candidate` rows; the receptionist confirms or rejects them in the UI; the PDF lists confirmed items as "Confirmado" and the rest as "Pendiente de verificar".

---

## 3. L5 pipeline in detail

1. **Frame sampling.** Decode with PyAV at 4 fps, which gives about 120–300 frames. Drop blurry frames (Laplacian variance below the per-video 30th percentile). Keep the sharpest frame in every 0.5 s window.
2. **Viewpoint / side per frame.** Run Carparts-seg on every kept frame (~5 ms per frame). Viewpoint class ∈ {front, front-left, left, rear-left, rear, rear-right, right, front-right} comes from which parts are visible: headlights + grille → front; tail-lights + boot → rear; doors + both wheels → side.
   **Left/right rule (the key decision):** on a side view, find which end of the car is on which side of the image, using the centroid of the headlight/front-bumper/front-wheel masks vs the tail-light/rear-bumper masks. **Front end on image-left ⇒ we are looking at the vehicle's LEFT side; front end on image-right ⇒ RIGHT side.** This holds for any walk direction because the camera is outside looking in. Secondary cue: on the left side of a left-hand-drive car the steering wheel shows through the front window. Then smooth the labels with an HMM / Viterbi over time: viewpoint moves through adjacent classes and cannot jump from left to right without passing front or rear.
   **Do not trust the Carparts-seg L/R labels** (e.g. `front_left_door`). They come from the dataset annotators' convention. Keep only the part *type* and take the side from the rule above.
3. **Convention.** Use the **vehicle's own left/right, as seen from the driver's seat** (Spanish usage: *izquierda* = driver side on LHD). Print a car icon with "IZQ / DCHA" on every report.
   **GT mismatch:** I checked `sergi` at 0:08. The frame shows the front door with the steering wheel visible through the window, and the front of the car is on image-left, so this is the vehicle's **left** side. `sergi.pdf` says "puerta delantera izquierda", which is correct; `sergi.txt` says "derecha", which is mirrored. `bea` has the same swap (txt *derecha* vs pdf *izquierda*). `elisenda`, `jordi` and `angel` agree between txt and pdf. **Use the PDFs as side ground truth for bea/sergi**, and tell the jury that our convention is explicit.
4. **Damage candidates.** Method #1: on frames where the viewpoint changes or every ~1 s, send the hosted VLM the frame, a part overlay and a 2× crop of each large painted part. Method #2: run the detector per frame and keep only tracks seen in ≥2 consecutive frames (ByteTrack), which removes flickering reflections.
5. **Localisation.** Damage bbox ∩ part mask → part type. Side comes from frame viewpoint. Sub-position within the part comes from the bbox centre in part-mask coordinates (front/rear half, upper/lower), giving labels like "Paragolpes delantero, esquina izquierda". Map the result to an SVG top-down/unfolded car diagram whose polygons have ids like `bumper_front.left`, `door_rear.right`, `wheel_front.left`, `roof`.
6. **Dedup across frames.** Key = (side, part, type). Within a key, merge candidates whose timestamps are <3 s apart **or** whose crops have DINOv2 cosine >0.8. Keep the best (sharpest, largest) crop as evidence, together with its timestamp range, like the GT "Dónde se ve".
7. **Check-in vs check-out.** Both videos are processed the same way. Pair the sessions by part: a check-out damage with no check-in damage on the same (side, part) and no DINOv2-similar crop is reported as **"Posible daño nuevo"**. For every flagged item, show the matched check-in frame at the same viewpoint: nearest frame by viewpoint class + DINOv2 global descriptor, side by side. A pixel diff fails because lighting and position change between visits, so the system highlights candidates and a human decides.

---

## 4. Evaluation plan (weekend)

- **L1:** about 40 table-driven Go tests built from real codes (`go test ./internal/tyre`), plus edge cases (`XL`, `ZR`, `LT`, 3-digit DOT).
- **L2:** photograph **every tyre in the room** (2 photos × 2 sides × ~10 tyres ≈ 40 images, flash and no-flash) and type the GT string into `eval/l2/labels.csv`. Metrics: exact match on the size code, exact match on DOT week+year, per-field accuracy. Run all ranked methods on the same set → `make eval-l2` prints a comparison table.
- **L3:** for each room tyre and each zone, take **3 depth-gauge readings and use the median as GT**. Capture with our protocol (2 photos per zone, different people, to test the "no training" claim). Metrics: MAE, the share under 0.5 mm and under 1.0 mm (the brief's thresholds), and Bland-Altman bias. Sand or cut a scrap tyre if available to get the <3 mm range. **Measure early on Saturday**: the result decides whether we print the stick (#1) or rely on the coin (#2).
- **L5:** convert the 5 `.txt` files into `eval/l5/<car>.json` with `{side, part, type, t_start, t_end}`, correcting sides for bea and sergi as described in §3. Match = same side + same part (type ignored, since GT is often "picotazos o rayadas"). Report recall, precision and side accuracy per video. Separately, score viewpoint/side accuracy by labelling about 30 frames per video by hand (10 minutes of work). Expect low numbers. The demo should present precision honestly, together with the confirm step.

## 5. Deployment on the laptop (Arch, RTX 5070 Laptop, sm_120)

- **Driver/CUDA:** `nvidia-open` (Blackwell requires the open kernel modules) plus a current `cuda`. **Do not use Arch's `python-pytorch-cuda`**: it couples you to the system Python and to whatever arch list it was built with. Use a `uv` venv with official **PyTorch cu128 (or newer) wheels**, which include sm_120 (stable since PyTorch 2.7). Check with `python -c "import torch;print(torch.cuda.get_arch_list())"` and confirm `sm_120` is listed. PaddlePaddle GPU builds on Blackwell are less certain, so **run PaddleOCR through ONNX Runtime** (PP-OCR models export to ONNX; RapidOCR wraps this) or on CPU (fast enough at ~0.3 s). Verify this Friday night.
- **Processes (no containers for the GPU parts):**
  - `rodi-api` (Go): HTTP + WebSocket, job table in Postgres, serves the TS PWA, TLS via `caddy` or a `cloudflared` tunnel, because getUserMedia needs HTTPS on the phone.
  - `rodi-ml` (Python, `uv run uvicorn worker.main:app --port 8090`): one process, models loaded once. Endpoints: `/ocr/sidewall`, `/tread/measure` (only if SAM is used), `/video/inspect`, `/health`.
  - `llama-server -m Qwen3-VL-4B-Instruct-Q4_K_M.gguf --mmproj … -ngl 99 -c 8192 --port 8091` (or `ollama-cuda` from the Arch repos).
  - Postgres 17 in Docker (`docker compose up db`). The load is trivial, but JSONB for detections and `SKIP LOCKED` for the job queue are worth having. GPU containers are not worth fighting nvidia-container-toolkit/CDI over during a hackathon.
- **VRAM budget (all resident):** Qwen3-VL-4B Q4 ~4.5 GB · YOLO11s-seg ×2 (parts and damage) ~0.6 GB · DINOv2-S ~0.2 GB · OCR (ORT CUDA) ~0.5 GB · SAM 2.1-tiny ~0.4 GB ⇒ **~6.2 GB**, leaving room for the desktop. SAM 3 and Qwen3-VL-8B are **load-on-demand only**, after unloading the 4B.
- **Downloads (pre-fetch at home, not on venue Wi-Fi):** Qwen3-VL-4B Q4 GGUF + mmproj ≈ 4 GB; YOLO11 weights <50 MB; CarDD dataset ≈ 1–2 GB; DINOv2-S ≈ 90 MB; PP-OCR ONNX ≈ 100–200 MB; optional SAM 3 3.45 GB (gated: request access now). Put all of it in `scripts/fetch_models.sh` with sha256 checks.
- **Warm-up:** at startup the worker runs one dummy inference per model and `/health` reports `ready` only after that. Go blocks the "start inspection" button until ready. Fix laptop power settings (`nvidia-smi -pm 1`, plugged in, `powerprofilesctl set performance`), because Laptop GPUs throttle hard on battery.
- **Grading CLI:** `rodi-grade {l1|l2|l3} <images…>` (Go) prints one JSON per element and calls the local worker. Hosted-API use is behind `RODI_USE_CLOUD=1` and declared in the README, so the grader also works offline.
