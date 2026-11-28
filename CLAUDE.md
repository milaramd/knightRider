# knightRider: HackEPS 2026, "Rodi Vision" challenge

This repo is our entry for the **Rodi Motor Services** challenge at HackEPS 2026 (10th edition, Universitat de Lleida).
Source brief: `HackEPS 2026 - Repte RODI - Presentació v2.pdf` (in Catalan). This file summarises it.

## The product

A phone app (a mobile web app is fine) for a tyre and car workshop's check-in. The receptionist photographs the 4 tyres and walks once around the car. The app then:
- reads the tyre sidewall data,
- measures tread depth,
- detects and locates body damage,
- produces a report for the customer and an intake sheet for the workshop.

**Hard UX constraint:** under 3 minutes per vehicle for the receptionist, with no prior training.

## Levels (1,200 points total)

| # | Level | Points | Difficulty | Graded by |
|---|-------|--------|------------|-----------|
| 1 | Decode the tyre code from **transcribed text** | 100 | Easy | auto script |
| 2 | Read the sidewall from a **real photo** (OCR, then the level 1 parser) | 200 | Medium | auto script |
| 3 | Tread depth from 1 to 3 photos, in **3 zones**: inner, centre, outer | 300 | Hard | auto script |
| 4 | Customer report: depth for each tyre, traffic-light colour, recommendation | 200 | Medium | jury |
| 5 | 360° walkaround: detect damage and locate it on a car diagram. Extra: compare check-in with check-out | 400 | Very hard | jury |

### Level 1 and 2: sidewall fields
Example: `205/55 R16 91V`, `DOT 4B2X 3423`
- `205`: width, in mm
- `55`: aspect ratio. Sidewall height is 55 % of the width
- `R`: radial construction
- `16`: rim diameter, in inches
- `91`: load index (91 = 615 kg per tyre). Needs the load-index lookup table
- `V`: speed rating (V = 240 km/h). Needs the speed-rating table
- `3423`: DOT date code, the last 4 digits = week 34 of 2023. Also compute the tyre's age in years
- Other markings: `M+S`, `TUBELESS`, `RADIAL`

### Level 3: tread depth
- A new tyre has about 8 mm. The tread wear indicator bar sits at 1.6 mm.
- Scoring against the organisers' depth gauge: a **mean error of 0.5 mm or less earns full points**, and an error of up to 1 mm earns partial points.
- **The tiebreaker is the lowest level 3 error**, so this level matters most.
- We choose the photo protocol ourselves (1 to 3 photos). A reference object is allowed (coin, ruler, template).
- Hints from the organisers: the wear indicators (1.6 mm), the gold rim of a €1 coin (about 3.5 mm), raking light, the phone's LiDAR.

### Traffic light (levels 3 and 4)
| Depth | Status |
|-------|--------|
| < 1.6 mm | Illegal (red) |
| 1.6 to 3 mm | Replace (orange) |
| 3 to 4 mm | Plan replacement (yellow) |
| > 4 mm | OK (green) |

The level 4 recommendation works per axle, for example: "replace the rear axle".

## Grading weights
- 60 %: levels passed (private test set plus the demo)
- 20 %: real-world usefulness (fast for the receptionist, clear for the customer)
- 10 %: technical quality (robust to bad photos, clean code)
- 10 %: presentation

## Deliverables
1. **Repository and README**: how to run it, and **every external service or AI API we use** (this is required).
2. **Grading script**: takes images and returns **one JSON per element**. Levels 1 to 3 are graded automatically through this script, not through the demo. *The exact JSON schema is still to confirm with the RODI team.*
3. **Phone app**: a prototype that really works.
4. **Live demo** of 5 to 10 minutes, plus 3 minutes of questions. Bring a backup video or screenshots.

## Frontend design
All UI (receptionist app + customer page) follows the glassyWeb "Liquid Glass" design language, dark theme; only the customer PDF stays a plain RODI print layout. See `docs/02-unified/DESIGN-GLASS.md` (binding) and `~/prj/glassyWeb/DESIGN.md`. Library is vendored in `repo/web/public/liquid-glass/` (don't edit); project overrides go in `repo/web/src/theme/rodi-glass.css`.

## Rules and notes
- Processing speed is not scored. CPU or free tiers are fine, and cost is not judged.
- AI APIs (generative or classical computer vision) are allowed if the README lists them.
- If a level fails, we enter its data by hand so the later levels still work.
- Test photos are taken in normal conditions. Real tyres and a depth gauge are in the room for our own test photos.
- RODI provides 360° vehicle videos with annotated damage.
- **Do not publish or reuse RODI's data outside HackEPS.** Keep their datasets out of git (see `.gitignore`: `data/`).
- Organisers' motto: "One level solved well beats five half-done." Prioritise levels 1 to 3, then 4.
