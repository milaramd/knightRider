/* ==========================================================================
   Liquid Glass — runtime
   Zero dependencies. Plain script (works from file://). Exposes window.LG.

   What it does
   • Theme + accent switching (persisted per browser)
   • Specular light: .glass surfaces pick up a highlight that follows the
     pointer, and their rim light rotates toward it
   • Real refraction for .glass--lens in Chromium: generates a per-element
     displacement map (rounded-rect lens profile) and feeds it to
     backdrop-filter via an SVG filter. Other browsers fall back to blur.
   • Behaviors via data attributes: segmented controls, toggles, dialogs,
     menus, toasts, sliders, steppers, password reveal, dropzones.
   ========================================================================== */
(function () {
  "use strict";

  const LG = (window.LG = window.LG || {});
  const root = document.documentElement;
  const $ = (s, c = document) => c.querySelector(s);
  const $$ = (s, c = document) => Array.from(c.querySelectorAll(s));
  const store = {
    get(k) { try { return localStorage.getItem("lg:" + k); } catch (e) { return null; } },
    set(k, v) { try { localStorage.setItem("lg:" + k, v); } catch (e) { /* private mode */ } },
  };

  /* ---------------------------------------------------------------- Theme */
  const listeners = new Set();
  LG.onThemeChange = (fn) => (listeners.add(fn), () => listeners.delete(fn));
  const emitTheme = () => listeners.forEach((fn) => fn(LG.theme()));

  LG.theme = () => (root.dataset.theme === "light" ? "light" : "dark");
  LG.setTheme = (t) => {
    if (t === "toggle") t = LG.theme() === "light" ? "dark" : "light";
    root.dataset.theme = t;
    store.set("theme", t);
    emitTheme();
  };
  LG.setAccent = (name) => {
    root.dataset.accent = name;
    store.set("accent", name);
    $$("[data-lg-accent]").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.lgAccent === name)));
    emitTheme();
  };
  // Apply saved prefs as early as possible (script can be loaded in <head>)
  (function initPrefs() {
    const t = store.get("theme") || root.dataset.theme ||
      (matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark");
    root.dataset.theme = t;
    const a = store.get("accent");
    if (a) root.dataset.accent = a;
  })();

  /* ------------------------------------------------------ Specular light */
  let raf = 0, lastEvt = null, lastGlass = null;
  function specular() {
    raf = 0;
    const e = lastEvt;
    const g = e.target instanceof Element ? e.target.closest(".glass") : null;
    if (lastGlass && lastGlass !== g) lastGlass.style.removeProperty("--sheen");
    lastGlass = g;
    if (!g) return;
    const r = g.getBoundingClientRect();
    const x = e.clientX - r.left, y = e.clientY - r.top;
    g.style.setProperty("--mx", x + "px");
    g.style.setProperty("--my", y + "px");
    g.style.setProperty("--sheen", "1");
    // Rim light rotates so the bright edge faces the pointer
    const ang = Math.atan2(y - r.height / 2, x - r.width / 2) * 180 / Math.PI + 90 + 180;
    g.style.setProperty("--rim-angle", ang.toFixed(1) + "deg");
  }
  document.addEventListener("pointermove", (e) => {
    lastEvt = e;
    if (!raf) raf = requestAnimationFrame(specular);
  }, { passive: true });

  // Press point for button ripple
  document.addEventListener("pointerdown", (e) => {
    const b = e.target instanceof Element && e.target.closest(".btn");
    if (!b) return;
    const r = b.getBoundingClientRect();
    b.style.setProperty("--px", e.clientX - r.left + "px");
    b.style.setProperty("--py", e.clientY - r.top + "px");
  }, { passive: true });

  /* --------------------------------------------------------- Refraction
     Lens profile: within a bezel of `depth` px from the edge, backdrop pixels
     are sampled from further inside the shape, strongest at the rim. That
     compresses + bends what's behind the edge exactly like a thick convex
     glass slab. Encoded as R = x offset, G = y offset (128 = neutral).     */
  LG.supportsLens = !!(navigator.userAgentData &&
    navigator.userAgentData.brands.some((b) => /Chromium/i.test(b.brand)));
  if (LG.supportsLens) root.classList.add("lg-lens-supported");

  let svgHost = null, lensId = 0;
  function host() {
    if (svgHost) return svgHost;
    svgHost = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svgHost.setAttribute("aria-hidden", "true");
    svgHost.style.cssText = "position:absolute;width:0;height:0;overflow:hidden";
    document.body.appendChild(svgHost);
    return svgHost;
  }

  function sdfRoundRect(px, py, hw, hh, r) {
    const qx = Math.abs(px) - (hw - r), qy = Math.abs(py) - (hh - r);
    const ox = Math.max(qx, 0), oy = Math.max(qy, 0);
    return Math.hypot(ox, oy) + Math.min(Math.max(qx, qy), 0) - r;
  }

  function lensMap(w, h, radius, depth) {
    const k = Math.min(1, 360 / Math.max(w, h));       // cap map resolution
    const cw = Math.max(2, Math.round(w * k)), ch = Math.max(2, Math.round(h * k));
    const c = document.createElement("canvas");
    c.width = cw; c.height = ch;
    const ctx = c.getContext("2d");
    const img = ctx.createImageData(cw, ch);
    const hw = w / 2, hh = h / 2, r = Math.min(radius, hw, hh);
    for (let j = 0; j < ch; j++) {
      for (let i = 0; i < cw; i++) {
        const px = (i + 0.5) / k - hw, py = (j + 0.5) / k - hh;
        const d = sdfRoundRect(px, py, hw, hh, r);
        let dx = 0, dy = 0;
        const t = -d;                                    // distance inside
        if (t > 0 && t < depth) {
          const nx = sdfRoundRect(px + 1, py, hw, hh, r) - sdfRoundRect(px - 1, py, hw, hh, r);
          const ny = sdfRoundRect(px, py + 1, hw, hh, r) - sdfRoundRect(px, py - 1, hw, hh, r);
          const len = Math.hypot(nx, ny) || 1;
          const x = 1 - t / depth;                       // 1 at rim → 0 inside
          const mag = x * x * (3 - 2 * x);               // smoothstep: soft lip
          dx = -(nx / len) * mag; dy = -(ny / len) * mag;
        }
        const o = (j * cw + i) * 4;
        img.data[o] = 128 + dx * 127;
        img.data[o + 1] = 128 + dy * 127;
        img.data[o + 2] = 128;
        img.data[o + 3] = 255;
      }
    }
    ctx.putImageData(img, 0, 0);
    return c.toDataURL();
  }

  const lensRO = "ResizeObserver" in window ? new ResizeObserver((entries) => entries.forEach((e) => buildLens(e.target))) : null;

  function buildLens(el) {
    const w = Math.round(el.offsetWidth), h = Math.round(el.offsetHeight);
    if (!w || !h) return;
    const key = w + "x" + h;
    if (el._lgLensKey === key) return;
    el._lgLensKey = key;
    const cs = getComputedStyle(el);
    const radius = parseFloat(cs.borderTopLeftRadius) || 0;
    const depth = parseFloat(cs.getPropertyValue("--lens-depth")) || 26;
    const scale = parseFloat(cs.getPropertyValue("--lens-scale")) || 48;
    const blur = cs.getPropertyValue("--_blur").trim() || "4px";
    const id = el._lgLensId || (el._lgLensId = "lg-lens-" + ++lensId);
    let f = host().querySelector("#" + id);
    if (!f) {
      f = document.createElementNS("http://www.w3.org/2000/svg", "filter");
      f.id = id;
      f.setAttribute("filterUnits", "userSpaceOnUse");
      f.setAttribute("color-interpolation-filters", "sRGB");
      f.innerHTML = '<feImage result="map" preserveAspectRatio="none"/>' +
        '<feDisplacementMap in="SourceGraphic" in2="map" xChannelSelector="R" yChannelSelector="G"/>';
      host().appendChild(f);
    }
    ["x", "y"].forEach((a) => f.setAttribute(a, "0"));
    f.setAttribute("width", w); f.setAttribute("height", h);
    const im = f.querySelector("feImage");
    im.setAttribute("x", 0); im.setAttribute("y", 0);
    im.setAttribute("width", w); im.setAttribute("height", h);
    im.setAttribute("href", lensMap(w, h, radius, depth));
    f.querySelector("feDisplacementMap").setAttribute("scale", scale);
    // Blur lightly *before* bending so the refracted edge stays crisp
    const lensBlur = `blur(${Math.min(parseFloat(blur) || 4, 6)}px)`;
    el.style.backdropFilter = `${lensBlur} url(#${id}) saturate(var(--glass-saturate)) brightness(1.06)`;
  }

  LG.lens = function (el) {
    if (!LG.supportsLens) return;
    buildLens(el);
    lensRO && lensRO.observe(el);
  };

  /* ---------------------------------------------------- Segmented control */
  function placeThumb(seg) {
    const sel = $('button[aria-selected="true"]', seg) || $("button", seg);
    const thumb = $(".thumb", seg);
    if (!sel || !thumb) return;
    thumb.style.width = sel.offsetWidth + "px";
    thumb.style.transform = `translateX(${sel.offsetLeft}px)`;
  }
  function initSegmented(seg) {
    if (seg._lg) return; seg._lg = true;
    seg.setAttribute("role", "tablist");
    if (!$(".thumb", seg)) seg.insertAdjacentHTML("afterbegin", '<span class="thumb" aria-hidden="true"></span>');
    const btns = $$("button", seg);
    if (!btns.some((b) => b.getAttribute("aria-selected") === "true")) btns[0] && btns[0].setAttribute("aria-selected", "true");
    btns.forEach((b) => {
      b.setAttribute("role", "tab");
      if (!b.hasAttribute("aria-selected")) b.setAttribute("aria-selected", "false");
      b.addEventListener("click", () => {
        btns.forEach((x) => x.setAttribute("aria-selected", String(x === b)));
        placeThumb(seg);
        seg.dispatchEvent(new CustomEvent("lg:change", { bubbles: true, detail: { value: b.dataset.value ?? b.textContent.trim(), index: btns.indexOf(b) } }));
      });
    });
    // Position without animating, then enable animation
    const thumb = $(".thumb", seg);
    thumb.style.transition = "none";
    placeThumb(seg);
    requestAnimationFrame(() => requestAnimationFrame(() => (thumb.style.transition = "")));
    "ResizeObserver" in window && new ResizeObserver(() => placeThumb(seg)).observe(seg);
  }

  /* ------------------------------------------------------------- Toasts */
  const ICON = { success: "✓", danger: "!", warning: "!", info: "i" };
  const COLOR = { success: "var(--success)", danger: "var(--danger)", warning: "var(--warning)", info: "var(--info)" };
  LG.toast = function (message, opts = {}) {
    let region = $(".toast-region");
    if (!region) {
      region = document.createElement("div");
      region.className = "toast-region";
      region.setAttribute("role", "status");
      region.setAttribute("aria-live", "polite");
      document.body.appendChild(region);
    }
    const type = opts.type || "info";
    const t = document.createElement("div");
    t.className = "toast glass glass--thick";
    t.style.setProperty("--_c", COLOR[type] || "var(--accent)");
    t.innerHTML = `<span class="t-icon">${ICON[type] || "•"}</span><div class="grow">${opts.title ? `<strong>${esc(opts.title)}</strong><br>` : ""}<span class="muted">${esc(message)}</span></div>` +
      (opts.action ? `<button class="btn btn--sm btn--plain btn--accent">${esc(opts.action)}</button>` : "");
    const close = () => { t.classList.add("is-leaving"); setTimeout(() => t.remove(), 260); };
    if (opts.action) t.querySelector("button").onclick = () => { opts.onAction && opts.onAction(); close(); };
    region.appendChild(t);
    setTimeout(close, opts.timeout || 3800);
    return close;
  };
  function esc(s) { return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c])); }

  /* ------------------------------------------------------ Click handling */
  document.addEventListener("click", (e) => {
    const t = e.target instanceof Element ? e.target : null;
    if (!t) return;
    let el;

    if ((el = t.closest("[data-lg-theme-toggle]"))) LG.setTheme("toggle");
    if ((el = t.closest("[data-lg-accent]"))) LG.setAccent(el.dataset.lgAccent);

    if ((el = t.closest("[data-lg-open]"))) { const d = $(el.dataset.lgOpen); d && d.showModal && d.showModal(); }
    if ((el = t.closest("[data-lg-close]"))) { const d = el.closest("dialog"); d && d.close(el.value || ""); }
    if (t.tagName === "DIALOG" && t.classList.contains("sheet")) {            // backdrop click
      const r = t.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) t.close();
    }

    if ((el = t.closest("[data-lg-toast]"))) LG.toast(el.dataset.lgToast, { type: el.dataset.lgType, title: el.dataset.lgTitle });

    if ((el = t.closest(".chip[aria-pressed], [data-lg-toggle]"))) {
      el.setAttribute("aria-pressed", String(el.getAttribute("aria-pressed") !== "true"));
    }
    if ((el = t.closest("[data-lg-exclusive] > [aria-pressed]"))) {
      $$(":scope > [aria-pressed]", el.parentElement).forEach((b) => b.setAttribute("aria-pressed", String(b === el)));
    }

    if ((el = t.closest("[data-lg-reveal]"))) {
      const inp = el.parentElement.querySelector("input");
      const show = inp.type === "password";
      inp.type = show ? "text" : "password";
      el.setAttribute("aria-label", show ? "Hide password" : "Show password");
      el.setAttribute("aria-pressed", String(show));
    }

    if ((el = t.closest("[data-step]"))) {
      const s = el.closest(".stepper"), out = $("output", s);
      const min = +(s.dataset.min ?? -Infinity), max = +(s.dataset.max ?? Infinity);
      out.value = out.textContent = Math.min(max, Math.max(min, (+out.textContent || 0) + +el.dataset.step));
    }

    // Menus: toggle, and close any open menu on outside click
    const trigger = t.closest("[data-lg-menu]");
    $$(".menu:not([hidden])").forEach((m) => { if (!m.contains(t) && (!trigger || $(trigger.dataset.lgMenu) !== m)) m.hidden = true; });
    if (trigger) {
      const m = $(trigger.dataset.lgMenu);
      if (m) {
        m.hidden = !m.hidden;
        if (!m.hidden) {
          const parent = m.offsetParent || document.body, pr = parent.getBoundingClientRect(), tr = trigger.getBoundingClientRect();
          m.style.left = tr.left - pr.left + "px";
          m.style.top = tr.bottom - pr.top + 8 + "px";
        }
      }
    } else if ((el = t.closest(".menu button, .menu a"))) {
      el.closest(".menu").hidden = true;
    }
  });
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") $$(".menu:not([hidden])").forEach((m) => (m.hidden = true)); });

  /* --------------------------------------------------------- Form bits */
  const syncRange = (r) => {
    const min = +r.min || 0, max = +r.max || 100;
    r.style.setProperty("--val", ((r.value - min) / (max - min)) * 100);
    const out = r.id && $(`output[for="${r.id}"]`);
    if (out) out.textContent = (r.dataset.prefix || "") + r.value + (r.dataset.suffix || "");
  };
  document.addEventListener("input", (e) => { if (e.target.classList && e.target.classList.contains("range")) syncRange(e.target); });

  function initDropzone(z) {
    if (z._lg) return; z._lg = true;
    const input = $("input[type=file]", z), label = $("[data-lg-files]", z);
    const show = (files) => label && (label.textContent = files.length ? Array.from(files).map((f) => f.name).join(", ") : label.dataset.lgFiles);
    z.addEventListener("click", () => input && input.click());
    z.addEventListener("dragover", (e) => { e.preventDefault(); z.classList.add("is-over"); });
    z.addEventListener("dragleave", () => z.classList.remove("is-over"));
    z.addEventListener("drop", (e) => { e.preventDefault(); z.classList.remove("is-over"); show(e.dataTransfer.files); });
    input && input.addEventListener("change", () => show(input.files));
  }

  /* --------------------------------------------------------------- Init */
  LG.init = function (scope = document) {
    $$(".segmented", scope).forEach(initSegmented);
    $$(".range", scope).forEach(syncRange);
    $$(".dropzone", scope).forEach(initDropzone);
    $$(".glass--lens", scope).forEach(LG.lens);
    const accent = root.dataset.accent || "blue";
    $$("[data-lg-accent]", scope).forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.lgAccent === accent)));
  };

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", () => LG.init());
  else LG.init();
})();
