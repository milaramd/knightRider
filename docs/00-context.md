# Rodi Vision — shared context for all agents

Source material (read-only, in `/home/claude/rodi/_input/`):
- `brief.pdf` / `brief.txt` — HackEPS 2026 (UdL Lleida) challenge by RODI Motor Services, in Catalan.
- `videos-360/*.mp4` — 5 walk-around videos of real cars (phone, portrait/landscape mixed).
- `videos-360/*.txt` — ground-truth damage sheets ("ficha de entrada") per video, Spanish.
- `videos-360/*.pdf` — example customer reports RODI produced from those videos (target style for the Level 5 / Level 4 output).

## The challenge (summary)
App that "understands the car" in 4 steps: customer arrives → photos of the 4 tyres + one 360° walk-around → app reads, measures, detects damage → report for customer + intake sheet for the shop.
Receptionist must spend **< 3 min per vehicle with no training**.

Five levels (1,200 pts total):
| L | Name | Pts | Difficulty | Graded by |
|---|------|-----|-----------|-----------|
| 1 | Decode the tyre code from **transcribed text** (e.g. `205/55 R16 91V DOT ...3423`) → width, aspect, construction, rim, load index→kg, speed index→km/h, DOT week/year→age | 100 | Easy | auto script |
| 2 | Same, but from a **real photo of the sidewall** (OCR on embossed black-on-black rubber) | 200 | Medium | auto script |
| 3 | **Tread depth** in mm, 3 zones (inner/centre/outer), from 1–3 photos of the tread, own capture protocol. Full score at mean error ≤0.5 mm, partial ≤1 mm. Traffic light: <1.6 illegal, 1.6–3 change, 3–4 plan, >4 ok (new ≈8 mm). Hints: wear bars (1.6 mm), €1 coin gold rim (~3.5 mm), raking light, phone LiDAR. Reference objects allowed (coin, ruler, template). **Tie-breaker = lowest L3 error.** | 300 | Hard | auto script vs. depth gauge |
| 4 | Customer report: per-wheel depth (FL/FR/RL/RR) + recommendation (e.g. "replace rear axle") | 200 | Medium | jury |
| 5 | 360° video → shop intake sheet: located damage list on a car diagram (scratch front bumper, dent rear-right door, scuffed rim…). Extra: compare check-in vs check-out | 400 | Very hard | jury |

Scoring: 60% levels passed (private test set + demo), 20% real usefulness (fast for receptionist, clear for customer), 10% technical quality (robust to bad photos, clean code), 10% presentation.
Deliverables: repo + README (how to run, which services used); **correction script: receives images, returns one JSON per element**; working mobile prototype (mobile web is fine; phone can be camera, compute on laptop or cloud); 5–10 min live demo + 3 min Q&A.
FAQ: processing time not scored; CPU models/free tiers fine; AI APIs allowed (declare in README); reference object in photo allowed; if a level fails, enter data manually and continue (next levels still score); test photos are normal conditions. "Better one level solved well than five half-done."

## Observations from the dataset
- Video specs: angel 464x832 30s 60fps; bea 1280x720 27s 24fps; elisenda 464x832 60s 34fps; jordi 576x1024 75s 42fps; sergi 1280x720 33s 25fps. Low res, parking/car-wash lighting, wet cars, reflections on white paint.
- Ground truth gives zone + description + severity + timestamp range. Walk-around order varies per video (some start at rear, some at front, some at a side).
- **Left/right inconsistency** between `.txt` and `.pdf` for the same car (e.g. bea: txt says "puerta delantera derecha", pdf says "izquierda"). Side naming must be defined explicitly (vehicle's own left/right, driver's perspective) and the walk direction inferred.
- Reports mark items "Confirmado" vs "Pendiente de verificar" — the human-in-the-loop confirmation is part of RODI's expected workflow. Honesty ("informe clar i honest") is a stated value.

## Owner constraints
- Owner: IT systems/devops engineer, Arch Linux + Hyprland. Has a **laptop with an RTX 5070 Laptop GPU (8 GB VRAM, Blackwell sm_120 → needs CUDA ≥12.8 / recent PyTorch)** available as processing node.
- Stack: **Go** for backend/services wherever possible; **TypeScript** for frontend; DB recommended by us (Postgres likely — justify against the real load). Python only where the ML ecosystem makes Go impractical (isolate it as a worker).
- Must work during a hackathon weekend: phone browser (HTTPS needed for camera — getUserMedia), laptop on the venue Wi-Fi, maybe a tunnel.

## Output layout
```
/home/claude/rodi/
  docs/
    00-context.md            (this file)
    01-ideation/             (3 big-picture proposals)
    02-unified/              (unified architecture)
    03-levels/L1..L5/        (3 options + review per level)
  repo/                      (the scaffold the owner will continue)
```
Write in English. Be concrete: file names, endpoints, JSON shapes, model names, commands. No filler.
