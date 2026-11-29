# Frontend design: Liquid Glass (glassyWeb) — integrator guide

**Binding for the final integrator and for any later work on `repo/web`.**
The whole frontend (receptionist app and customer page `/r/{token}`) uses the
glassyWeb "Liquid Glass" design language, **dark theme**. The customer **PDF is the
only exception**: it keeps its plain RODI print layout (white, Fira Sans).

Source of the design system: `~/prj/glassyWeb` (`DESIGN.md` is the spec,
`example/index.html` has working markup for every component). Read both before
touching UI. Copy patterns from the showcase; don't invent new ones.

## 1. What is already in place (laptop, Sat 17:30)

These are **new files only**, so the L1–L5 `merged.patch` files still apply cleanly:

| File | What |
|---|---|
| `repo/web/public/liquid-glass/{tokens.css,components.css,liquid-glass.js,charts.js}` | Library, vendored unchanged from glassyWeb. **Never edit.** Missing component → add it in glassyWeb, then re-copy. |
| `repo/web/src/theme/rodi-glass.css` | Brand layer: RODI yellow accent, aurora colours, traffic-light tones (`.tone-*`, `.tone-pill`), side colours, phone shell, `.capture-stage`. All project overrides go here. |

## 2. How it is wired (implemented on the laptop, Sat ~18:30)

- `web/index.html`: `data-theme="dark"`, Inter, the two library stylesheets, and the two library
  scripts with **`defer` before the app module**. LG therefore runs once on an empty `#root`
  and never scans React-owned DOM. `<div class="backdrop">` sits before `#root`.
- `web/src/main.tsx` imports `./theme/rodi-glass.css` after `./styles.css` (now almost empty).
- `web/src/theme/lg.d.ts` types `window.LG`.
- `web/src/ui/glass.tsx` holds the React side: `useLens()` (refraction on a ref), `Segmented`
  (sliding thumb, controlled), `Stepper`, `Alert`, `Icon`, `toast()`. **Don't call `LG.init()`**:
  it would attach its own handlers to React-controlled segmented controls.
- App shell (`App.tsx`): glass navbar with a 5-stage flow bar + the < 3 min timer inside the
  flow; glass bottom tab bar on every staff screen (slides away while scrolling down, back on
  scroll up); no staff chrome on `/r/:token`.
- The PDF/HTML print template is server-side and doesn't load any of this. The customer page's
  `@media print` turns glass, backdrop and dark ink off (plain white A4).

## 3. Screen mapping

| Area | Use |
|---|---|
| App shell (`App.tsx`) | `<header class="navbar glass glass--lens glass--float">` with `.brand` "Rodi Vision" + `SideLegend` in `.nav-actions`. On ≤680px, primary nav as a bottom `.tabbar glass glass--lens`. Main content inside `<main>` (already styled by `.app > main`). |
| Home | `.section-head` with `.eyebrow` "Recepción"; **one** `.btn--filled .btn--xl .btn--block` "Nueva recepción"; upload as `.btn .btn--lg .btn--block`. |
| New inspection / wheel map | `.glass.card`; the 4 wheels as `.list` of `.list-item` rows inside the card (`.glass-inset`, never nested `.glass`), each with a `.tone-pill` once measured. |
| Sidewall / tread capture (L2, L3) | `.capture-stage` around the `<video>`/preview; shutter and retake in `.capture-controls` as `.btn--clear` / `.fab`. Quality hints as `.alert--warning`. Manual fallbacks (keypad, depth steppers) use `.stepper`, `.input`, `.field` + `.label`. |
| Depth display (L3/L4) | `.stat` per zone (inner / centre / outer) with `.num`; tone via `.tone-pill` **with the text label** (Correcto / Planificar / Cambiar / Ilegal). Never colour alone. |
| L4 customer page `/r/{token}` | Same dark glass theme. Headline status in a `.glass--thick.card` (text over the aurora must read). Per-tyre rows as `.list-item` + `.tone-pill`. Zone bars → `LG.chart.bar` (single series) or keep `ZoneBars.tsx` but recolour with `var(--c)` from `.tone-*`. QR on a white `.glass-inset` tile (QR needs contrast). `.banner` → `.alert--warning`. Drop `.app-customer`'s light background/colour-scheme overrides. |
| L4 Deliver screen | `.glass.card`, the QR, and one `.btn--filled` (share/print). |
| L5 damage review (`l5/`) | Keyframe strip in a `.glass.card`; frames as `.glass-inset` with `--r-md` (concentric). Side labels → `.badge` using `--side` from `.side-left/right/center`. Damage list → `.list`; PENDING items `.badge--warning` "Pendiente", confirmed `.badge--danger` "Confirmado". Confirm = `.btn--prominent`, reject = `.btn--plain`. Car diagram SVG: fills from `--glass-fill-top`/`--separator`, pins `var(--warning)` (pending) / `var(--danger)` (confirmed), text `var(--on-accent)`. `.banner` → `.alert--info`. |
| Compare (L5 extra) | `.segmented` Entrada/Salida; new damage `.badge--danger` "Nuevo". |
| Toasts / errors | `window.LG.toast(msg, {type})` instead of ad-hoc banners for transient messages. |

## 4. Rules (from glassyWeb, plus Rodi-specific)

- No hard-coded colours, radii, shadows or blur. Use `var(--…)` tokens. `#hex` in `*.tsx`/`*.css` under `web/src` is a review flag (except the QR tile and the PDF template).
- One glass layer: inside `.glass` use `.glass-inset`. Exceptions: menus, toasts.
- **One `.btn--filled` per view** — the primary step of the < 3 min flow.
- `.glass--lens` on at most 1–3 surfaces per view (navbar, tabbar, one hero card). Never on lists or the keyframe strip (performance on phones).
- Status colours only for status. The accent is RODI yellow and the "Planificar" tone is also yellow, so **every tone carries its text label** — already required for colour-blind safety.
- Touch targets ≥ 44px; primary flow buttons `--lg`/`--xl`.
- Test at 390px width in dark theme on a real phone, and once with `prefers-reduced-transparency` (glass turns opaque).
- Left/right in all labels = the vehicle's own sides (see ARCHITECTURE).

## 5. Done when

- `npm run build` passes, the Go binary serves `/liquid-glass/*` from the embedded `dist`.
- No `#hex` colours left in `web/src` outside the QR tile.
- Screenshots at 390px of: Home, tread capture, wheel map with tones, customer page, L5 review → `docs/03-levels/DESIGN-shots/`.
