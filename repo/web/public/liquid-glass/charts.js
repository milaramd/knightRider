/* ==========================================================================
   Liquid Glass — Charts
   Tiny, dependency-free SVG charts that wear the design tokens. Colors are
   CSS variables (var(--chart-n)), so theme/accent switches restyle charts
   live without re-rendering. Every chart: responsive (ResizeObserver),
   hover tooltip, legend for ≥2 series, and a screen-reader data table.

   LG.chart.line(el,  { labels, series:[{name,data,color?}], area?, smooth?, height?, yFormat?, yMax? })
   LG.chart.bar(el,   { labels, series, stacked?, highlight?, rounded?:'pill'|number, height?, yFormat? })
   LG.chart.donut(el, { data:[{label,value,color?}], thickness?, center?:{value,label}, format? })
   LG.chart.radar(el, { axes:[...], series:[{name,data}], max?, height? })
   LG.chart.sparkline(el, data, { color?, height?, area? })
   Each returns { update(newOpts), destroy() }.
   ========================================================================== */
(function () {
  "use strict";
  const LG = (window.LG = window.LG || {});
  const NS = "http://www.w3.org/2000/svg";
  let uid = 0;

  const colorOf = (s, i) => s.color || `var(--chart-${(i % 6) + 1})`;
  const fmtDefault = (v) => (Math.abs(v) >= 1000 ? (v / 1000).toFixed(v % 1000 === 0 ? 0 : 1) + "k" : String(+v.toFixed(2)));
  const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c]));

  function niceMax(v, ticks = 4) {
    if (v <= 0) return 1;
    const raw = v / ticks, mag = Math.pow(10, Math.floor(Math.log10(raw)));
    const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw);
    return step * ticks;
  }

  function smoothPath(pts) {
    if (pts.length < 2) return "";
    let d = `M${pts[0][0]},${pts[0][1]}`;
    for (let i = 0; i < pts.length - 1; i++) {
      const p0 = pts[i - 1] || pts[i], p1 = pts[i], p2 = pts[i + 1], p3 = pts[i + 2] || p2;
      const t = 0.18;
      const c1 = [p1[0] + (p2[0] - p0[0]) * t, p1[1] + (p2[1] - p0[1]) * t];
      const c2 = [p2[0] - (p3[0] - p1[0]) * t, p2[1] - (p3[1] - p1[1]) * t];
      d += ` C${c1[0]},${c1[1]} ${c2[0]},${c2[1]} ${p2[0]},${p2[1]}`;
    }
    return d;
  }
  const linePath = (pts) => pts.map((p, i) => (i ? "L" : "M") + p[0] + "," + p[1]).join(" ");

  /* Bar shape with rounded data-end only (anchored flat to the baseline) */
  function barPath(x, y, w, h, r) {
    if (h <= 0) return "";
    r = Math.min(r, w / 2, h);
    return `M${x},${y + h} V${y + r} Q${x},${y} ${x + r},${y} H${x + w - r} Q${x + w},${y} ${x + w},${y + r} V${y + h} Z`;
  }

  /* Shared scaffolding: legend + svg + tooltip + sr-table + resize */
  function mount(el, opts, render) {
    el.classList.add("chart");
    let state = { opts, animate: true };
    const draw = () => {
      el.innerHTML = "";
      const series = state.opts.series || [];
      if (series.length >= 2 && state.opts.legend !== false) {
        const lg = document.createElement("div");
        lg.className = "legend";
        lg.style.marginBottom = "12px";
        lg.innerHTML = series.map((s, i) => `<span><i style="--c:${colorOf(s, i)}"></i>${esc(s.name)}</span>`).join("");
        el.appendChild(lg);
      }
      const W = Math.max(120, el.clientWidth);
      const H = state.opts.height || 240;
      const svg = document.createElementNS(NS, "svg");
      svg.setAttribute("viewBox", `0 0 ${W} ${H}`);
      svg.setAttribute("height", H);
      svg.setAttribute("role", "img");
      svg.setAttribute("aria-label", state.opts.title || "Chart");
      el.appendChild(svg);
      const tip = document.createElement("div");
      tip.className = "chart-tooltip";
      el.appendChild(tip);
      render({ el, svg, tip, W, H, opts: state.opts, animate: state.animate });
      if (state.opts.table !== false) el.appendChild(srTable(state.opts));
      state.animate = false;
    };
    draw();
    let lastW = el.clientWidth;
    const ro = "ResizeObserver" in window ? new ResizeObserver(() => {
      if (Math.abs(el.clientWidth - lastW) > 2) { lastW = el.clientWidth; draw(); }
    }) : null;
    ro && ro.observe(el);
    return {
      update(o) { state.opts = Object.assign({}, state.opts, o); state.animate = true; draw(); },
      destroy() { ro && ro.disconnect(); el.innerHTML = ""; },
    };
  }

  function srTable(o) {
    const t = document.createElement("table");
    t.className = "sr-only";
    if (o.data) {
      t.innerHTML = "<tr><th>Label</th><th>Value</th></tr>" + o.data.map((d) => `<tr><td>${esc(d.label)}</td><td>${d.value}</td></tr>`).join("");
    } else if (o.series) {
      const cols = o.labels || o.axes || [];
      t.innerHTML = `<tr><th></th>${cols.map((c) => `<th>${esc(c)}</th>`).join("")}</tr>` +
        o.series.map((s) => `<tr><th>${esc(s.name)}</th>${s.data.map((v) => `<td>${v}</td>`).join("")}</tr>`).join("");
    }
    return t;
  }

  function showTip(tip, el, x, y, html) {
    tip.innerHTML = html;
    tip.classList.add("is-on");
    const tw = tip.offsetWidth, th = tip.offsetHeight, W = el.clientWidth;
    let left = x + 14;
    if (left + tw > W) left = x - tw - 14;
    tip.style.left = Math.max(0, left) + "px";
    tip.style.top = Math.max(0, y - th / 2) + "px";
  }
  const hideTip = (tip) => tip.classList.remove("is-on");
  const tipRows = (rows) => rows.map((r) => `<div class="tt-row"><i style="--c:${r.c}"></i><span>${esc(r.n)}</span><b>${esc(r.v)}</b></div>`).join("");

  function node(tag, attrs, parent) {
    const n = document.createElementNS(NS, tag);
    for (const k in attrs) n.setAttribute(k, attrs[k]);
    parent && parent.appendChild(n);
    return n;
  }

  function axes(svg, { W, H, pad, yMax, labels, yFormat, everyX }) {
    const g = node("g", {}, svg);
    const ticks = 4;
    for (let i = 0; i <= ticks; i++) {
      const v = (yMax / ticks) * i, y = pad.t + (H - pad.t - pad.b) * (1 - i / ticks);
      node("line", { class: "grid-line", x1: pad.l, x2: W - pad.r, y1: y, y2: y }, g);
      const t = node("text", { class: "axis-label", x: pad.l - 8, y: y + 4, "text-anchor": "end" }, g);
      t.textContent = yFormat(v);
    }
    return g;
  }

  /* ----------------------------------------------------------- Line */
  function line(el, opts) {
    return mount(el, opts, ({ el, svg, tip, W, H, opts, animate }) => {
      const fmt = opts.yFormat || fmtDefault;
      const labels = opts.labels, n = labels.length;
      const max = opts.yMax || niceMax(Math.max(...opts.series.flatMap((s) => s.data)));
      const pad = { l: 40, r: 10, t: 10, b: 26 };
      const iw = W - pad.l - pad.r, ih = H - pad.t - pad.b;
      const X = (i) => pad.l + (n === 1 ? iw / 2 : (iw * i) / (n - 1));
      const Y = (v) => pad.t + ih * (1 - v / max);
      axes(svg, { W, H, pad, yMax: max, labels, yFormat: fmt });
      const every = Math.ceil(n / Math.max(2, Math.floor(iw / 64)));
      labels.forEach((l, i) => {
        if (i % every) return;
        const t = node("text", { class: "axis-label", x: X(i), y: H - 6, "text-anchor": "middle" }, svg);
        t.textContent = l;
      });
      const defs = node("defs", {}, svg);
      opts.series.forEach((s, si) => {
        const c = colorOf(s, si), id = "lgg" + ++uid;
        const pts = s.data.map((v, i) => [X(i), Y(v)]);
        const d = opts.smooth === false ? linePath(pts) : smoothPath(pts);
        if (opts.area !== false) {
          const gr = node("linearGradient", { id, x1: 0, y1: 0, x2: 0, y2: 1 }, defs);
          node("stop", { offset: "0%", style: `stop-color:${c};stop-opacity:${opts.series.length > 1 ? 0.18 : 0.32}` }, gr);
          node("stop", { offset: "100%", style: `stop-color:${c};stop-opacity:0` }, gr);
          node("path", { d: `${d} L${X(n - 1)},${Y(0)} L${X(0)},${Y(0)} Z`, fill: `url(#${id})`, class: animate ? "fade" : "" }, svg);
        }
        const p = node("path", { d, class: "series-line", style: `stroke:${c}` }, svg);
        if (animate) { const len = p.getTotalLength(); p.style.setProperty("--len", len); p.classList.add("draw"); }
      });
      // Hover: crosshair + dots + tooltip
      const cross = node("line", { class: "crosshair", y1: pad.t, y2: H - pad.b, opacity: 0 }, svg);
      const dots = opts.series.map((s, si) => node("circle", { class: "dot", r: 5, style: `fill:${colorOf(s, si)}`, opacity: 0 }, svg));
      const hit = node("rect", { class: "hit", x: pad.l, y: pad.t, width: iw, height: ih }, svg);
      const move = (e) => {
        const r = svg.getBoundingClientRect();
        const mx = ((e.clientX - r.left) / r.width) * W;
        const i = Math.max(0, Math.min(n - 1, Math.round(((mx - pad.l) / iw) * (n - 1))));
        cross.setAttribute("x1", X(i)); cross.setAttribute("x2", X(i)); cross.setAttribute("opacity", 1);
        dots.forEach((d, si) => { d.setAttribute("cx", X(i)); d.setAttribute("cy", Y(opts.series[si].data[i])); d.setAttribute("opacity", 1); });
        const topY = Math.min(...opts.series.map((s) => Y(s.data[i])));
        showTip(tip, el, (X(i) / W) * r.width, (topY / H) * r.height + svg.offsetTop,
          `<div class="tt-title">${esc(labels[i])}</div>` + tipRows(opts.series.map((s, si) => ({ c: colorOf(s, si), n: s.name, v: fmt(s.data[i]) }))));
      };
      hit.addEventListener("pointermove", move);
      hit.addEventListener("pointerleave", () => { cross.setAttribute("opacity", 0); dots.forEach((d) => d.setAttribute("opacity", 0)); hideTip(tip); });
    });
  }

  /* ------------------------------------------------------------ Bar */
  function bar(el, opts) {
    return mount(el, opts, ({ el, svg, tip, W, H, opts, animate }) => {
      const fmt = opts.yFormat || fmtDefault;
      const labels = opts.labels, n = labels.length, S = opts.series, k = S.length;
      const totals = labels.map((_, i) => S.reduce((a, s) => a + s.data[i], 0));
      const max = opts.yMax || niceMax(opts.stacked ? Math.max(...totals) : Math.max(...S.flatMap((s) => s.data)));
      const showAxis = opts.axis !== false;
      const pad = { l: showAxis ? 40 : 4, r: 4, t: 10, b: 26 };
      const iw = W - pad.l - pad.r, ih = H - pad.t - pad.b;
      const gw = iw / n;
      const cols = opts.stacked ? 1 : k;
      const bw = Math.max(4, Math.min(opts.barWidth || 36, (gw * 0.64 - (cols - 1) * 2) / cols));
      const Y = (v) => (ih * v) / max;
      const rad = opts.rounded === "pill" ? bw / 2 : opts.rounded ?? 4;
      if (showAxis) axes(svg, { W, H, pad, yMax: max, labels, yFormat: fmt });
      const groups = [];
      labels.forEach((l, i) => {
        const g = node("g", { class: "bar" }, svg);
        const gx = pad.l + gw * i + (gw - (bw * cols + (cols - 1) * 2)) / 2;
        let acc = 0;
        S.forEach((s, si) => {
          const v = s.data[i], h = Y(v);
          const x = opts.stacked ? gx : gx + si * (bw + 2);
          const yb = pad.t + ih - (opts.stacked ? Y(acc) : 0);
          const top = opts.stacked && si < k - 1 ? 0 : rad;     // only the data-end is rounded
          const gap = opts.stacked && si > 0 ? 2 : 0;          // 2px surface gap between segments
          const p = node("path", { d: barPath(x, yb - h + gap, bw, Math.max(0, h - gap), top), style: `fill:${colorOf(s, si)}` }, g);
          if (opts.highlight != null && opts.highlight !== i && k === 1) p.style.opacity = 0.38;
          acc += v;
        });
        if (animate) { g.classList.add("grow-y"); g.style.animationDelay = i * 40 + "ms"; }
        const t = node("text", { class: "axis-label", x: pad.l + gw * i + gw / 2, y: H - 6, "text-anchor": "middle" }, svg);
        t.textContent = l;
        const hit = node("rect", { class: "hit", x: pad.l + gw * i, y: pad.t, width: gw, height: ih, style: "cursor:pointer" }, svg);
        hit.addEventListener("pointerenter", () => {
          groups.forEach((gg, j) => gg.classList.toggle("is-dim", j !== i));
          const r = svg.getBoundingClientRect();
          const rows = S.map((s, si) => ({ c: colorOf(s, si), n: s.name, v: fmt(s.data[i]) }));
          if (opts.stacked && k > 1) rows.push({ c: "transparent", n: "Total", v: fmt(totals[i]) });
          showTip(tip, el, ((pad.l + gw * i + gw / 2) / W) * r.width, ((pad.t + ih - Y(opts.stacked ? totals[i] : Math.max(...S.map((s) => s.data[i])))) / H) * r.height + svg.offsetTop,
            `<div class="tt-title">${esc(l)}</div>` + tipRows(rows));
        });
        hit.addEventListener("pointerleave", () => { groups.forEach((gg) => gg.classList.remove("is-dim")); hideTip(tip); });
        groups.push(g);
      });
    });
  }

  /* ---------------------------------------------------------- Donut */
  function donut(el, opts) {
    return mount(el, Object.assign({ height: 220 }, opts), ({ el, svg, tip, W, H, opts, animate }) => {
      const fmt = opts.format || fmtDefault;
      const total = opts.data.reduce((a, d) => a + d.value, 0);
      const R = Math.min(W, H) / 2 - 6, th = opts.thickness || Math.max(14, R * 0.22);
      const cx = W / 2, cy = H / 2, r = R - th / 2, C = 2 * Math.PI * r;
      const gapLen = opts.data.length > 1 ? 4 : 0;               // surface gap between slices
      node("circle", { cx, cy, r, fill: "none", style: "stroke:var(--chart-grid)", "stroke-width": th }, svg);
      let off = 0;
      const ring = node("g", { transform: `rotate(-90 ${cx} ${cy})` }, svg);   // start at 12 o'clock
      opts.data.forEach((d, i) => {
        const len = (d.value / total) * C;
        const c = d.color || `var(--chart-${(i % 6) + 1})`;
        const s = node("circle", {
          class: "slice", cx, cy, r, fill: "none", "stroke-width": th, "stroke-linecap": "butt",
          style: `stroke:${c}`, "stroke-dasharray": `${Math.max(0, len - gapLen)} ${C}`, "stroke-dashoffset": -off,
        }, ring);
        s.style.transformOrigin = `${cx}px ${cy}px`;
        if (animate) {
          s.animate([{ strokeDasharray: `0 ${C}` }, { strokeDasharray: `${Math.max(0, len - gapLen)} ${C}` }],
            { duration: 900, delay: i * 90, easing: "cubic-bezier(.22,1,.36,1)", fill: "backwards" });
        }
        s.addEventListener("pointermove", (e) => {
          const b = el.getBoundingClientRect();
          showTip(tip, el, e.clientX - b.left, e.clientY - b.top,
            `<div class="tt-title">${esc(d.label)}</div>` + tipRows([{ c, n: fmt(d.value), v: ((d.value / total) * 100).toFixed(1) + "%" }]));
        });
        s.addEventListener("pointerleave", () => hideTip(tip));
        off += len;
      });
      if (opts.center) {
        const c = document.createElement("div");
        c.className = "chart-center";
        c.style.top = svg.offsetTop + "px"; c.style.height = H + "px"; c.style.bottom = "auto";
        c.innerHTML = `<div class="num" style="font-size:${Math.max(18, R * 0.32)}px;font-weight:600;letter-spacing:-.03em">${esc(opts.center.value)}</div><div class="xsmall subtle">${esc(opts.center.label || "")}</div>`;
        el.appendChild(c);
      }
    });
  }

  /* ---------------------------------------------------------- Radar */
  function radar(el, opts) {
    return mount(el, Object.assign({ height: 280 }, opts), ({ el, svg, tip, W, H, opts, animate }) => {
      const A = opts.axes, n = A.length;
      const max = opts.max || niceMax(Math.max(...opts.series.flatMap((s) => s.data)));
      const cx = W / 2, cy = H / 2 + 4, R = Math.min(W, H) / 2 - 34;
      const P = (i, v) => { const a = -Math.PI / 2 + (2 * Math.PI * i) / n; return [cx + Math.cos(a) * R * (v / max), cy + Math.sin(a) * R * (v / max)]; };
      for (let ring = 1; ring <= 4; ring++) {
        node("polygon", { class: "grid-line", fill: "none", points: A.map((_, i) => P(i, (max * ring) / 4).join(",")).join(" ") }, svg);
      }
      A.forEach((a, i) => {
        const [x, y] = P(i, max);
        node("line", { class: "grid-line", x1: cx, y1: cy, x2: x, y2: y }, svg);
        const [lx, ly] = P(i, max * 1.14);
        const t = node("text", { class: "axis-label", x: lx, y: ly + 4, "text-anchor": Math.abs(lx - cx) < 4 ? "middle" : lx > cx ? "start" : "end" }, svg);
        t.textContent = a;
      });
      opts.series.forEach((s, si) => {
        const c = colorOf(s, si);
        const g = node("g", { class: animate ? "fade" : "" }, svg);
        if (animate) { g.style.transformOrigin = `${cx}px ${cy}px`; g.animate([{ transform: "scale(.2)", opacity: 0 }, { transform: "scale(1)", opacity: 1 }], { duration: 900, delay: si * 120, easing: "cubic-bezier(.34,1.56,.64,1)", fill: "backwards" }); }
        node("polygon", { points: s.data.map((v, i) => P(i, v).join(",")).join(" "), style: `fill:${c};fill-opacity:.16;stroke:${c};stroke-width:2;stroke-linejoin:round` }, g);
        s.data.forEach((v, i) => {
          const [x, y] = P(i, v);
          node("circle", { class: "dot", cx: x, cy: y, r: 4, style: `fill:${c}` }, g);
          const h = node("circle", { cx: x, cy: y, r: 12, fill: "transparent", style: "cursor:pointer" }, svg);
          h.addEventListener("pointerenter", () => {
            const r = svg.getBoundingClientRect();
            showTip(tip, el, (x / W) * r.width, (y / H) * r.height + svg.offsetTop, `<div class="tt-title">${esc(A[i])}</div>` + tipRows([{ c, n: s.name, v: String(v) }]));
          });
          h.addEventListener("pointerleave", () => hideTip(tip));
        });
      });
    });
  }

  /* ------------------------------------------------------ Sparkline */
  function sparkline(el, data, o = {}) {
    return mount(el, { series: [{ name: o.name || "", data, color: o.color }], height: o.height || 44, legend: false, table: false, title: o.title || "Trend" },
      ({ svg, W, H, opts, animate }) => {
        const d = opts.series[0].data, c = colorOf(opts.series[0], 0);
        const min = Math.min(...d), max = Math.max(...d), span = max - min || 1;
        const pts = d.map((v, i) => [3 + ((W - 6) * i) / (d.length - 1), 4 + (H - 8) * (1 - (v - min) / span)]);
        const path = smoothPath(pts), id = "lgs" + ++uid;
        if (o.area !== false) {
          const gr = node("linearGradient", { id, x1: 0, y1: 0, x2: 0, y2: 1 }, node("defs", {}, svg));
          node("stop", { offset: "0%", style: `stop-color:${c};stop-opacity:.28` }, gr);
          node("stop", { offset: "100%", style: `stop-color:${c};stop-opacity:0` }, gr);
          node("path", { d: `${path} L${W - 3},${H} L3,${H} Z`, fill: `url(#${id})` }, svg);
        }
        const p = node("path", { d: path, class: "series-line", style: `stroke:${c}` }, svg);
        if (animate) { p.style.setProperty("--len", p.getTotalLength()); p.classList.add("draw"); }
        const last = pts[pts.length - 1];
        node("circle", { cx: last[0], cy: last[1], r: 3.5, style: `fill:${c}`, class: "dot" }, svg);
      });
  }

  LG.chart = { line, bar, donut, radar, sparkline, niceMax };
})();
