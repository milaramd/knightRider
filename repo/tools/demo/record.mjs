// Backup recording of the live demo: drives the phone web app end to end at phone size
// (390x844, dark) with Playwright/Chromium, records a video and screenshots every screen.
//
//   node record.mjs        (normally through `make demo-backup`, which starts a scratch stack)
//
// Env:
//   DEMO_URL     app root (API serving the built SPA)       default http://127.0.0.1:8196
//   DEMO_OUT     output dir (git-ignored!)                  default ../../data/demo
//   DEMO_MEDIA   synthetic stills (plate.jpg, damage.jpg, sidewall/syn-0001-easy/{size,dot}.jpg)
//                                                           default $DEMO_OUT/media
//   DEMO_VIDEO   walk-around video (RODI data: referenced by path, never copied into the repo)
//   DEMO_VIDEO_OUT  check-out walk-around video             default $DEMO_VIDEO
//   DEMO_PLATE   plate typed if the plate photo cannot be read   default "4821 KLM"
//   DEMO_PACE    multiplier of the pauses between actions   default 1
//   DEMO_FAST    speed-up factor of the analysis waits in the edited video (0 = keep real time)
//                                                           default 8
//   DEMO_HEADED  1 = show the browser window
//
// Output: $DEMO_OUT/backup.mp4 (edited: analysis waits sped up), $DEMO_OUT/raw.webm (real time),
//         $DEMO_OUT/shots/NN-<screen>.png, $DEMO_OUT/timing.json, $DEMO_OUT/glitches.txt,
//         $DEMO_OUT/report.pdf (when the API can render PDFs).
import { chromium } from "playwright";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const BASE = (process.env.DEMO_URL ?? "http://127.0.0.1:8196").replace(/\/$/, "");
const OUT = path.resolve(process.env.DEMO_OUT ?? path.join(here, "../../data/demo"));
const MEDIA = path.resolve(process.env.DEMO_MEDIA ?? path.join(OUT, "media"));
const VIDEO = process.env.DEMO_VIDEO;
const VIDEO_OUT = process.env.DEMO_VIDEO_OUT || VIDEO;
const PLATE = process.env.DEMO_PLATE ?? "4821 KLM";
const PACE = Number(process.env.DEMO_PACE ?? 1);
const FAST = Number(process.env.DEMO_FAST ?? 8);
const SIDEWALL = path.join(MEDIA, "sidewall/syn-0001-easy");

if (!VIDEO || !fs.existsSync(VIDEO)) {
  console.error(`DEMO_VIDEO must point at a walk-around video (got ${VIDEO ?? "nothing"})`);
  process.exit(2);
}
for (const f of [path.join(MEDIA, "plate.jpg"), path.join(MEDIA, "damage.jpg"), path.join(SIDEWALL, "size.jpg"), path.join(SIDEWALL, "dot.jpg")]) {
  if (!fs.existsSync(f)) {
    console.error(`missing ${f}: run make_media.py and synth_sidewall.py first (make demo-backup does)`);
    process.exit(2);
  }
}

const SHOTS = path.join(OUT, "shots");
fs.rmSync(SHOTS, { recursive: true, force: true });
fs.mkdirSync(SHOTS, { recursive: true });
const VIDDIR = path.join(OUT, ".video");
fs.rmSync(VIDDIR, { recursive: true, force: true });

// ---------------------------------------------------------------- helpers
const glitches = [];
const glitch = (msg) => {
  glitches.push(msg);
  console.log(`  ! ${msg}`);
};
const wait = (ms) => new Promise((r) => setTimeout(r, ms * PACE));

/** Stage timing: wall-clock seconds per stage. kind: "rx" = receptionist works (check-in),
 *  "wait" = the check-in waits on the server (OCR, video analysis), "" = outside the check-in. */
const stages = [];
let cur = null;
function stage(name, kind = "") {
  const now = Date.now();
  if (cur) cur.s = (now - cur.t0) / 1000;
  cur = name ? { name, kind, t0: now } : null;
  if (cur) {
    stages.push(cur);
    console.log(`> ${name}`);
  }
}
/** Analysis waits (server-side work, no receptionist input): sped up in the edited video. */
const fastSegs = [];
let videoT0 = 0;
const vt = () => (Date.now() - videoT0) / 1000;

let n = 0;
async function shot(page, name) {
  n++;
  const f = path.join(SHOTS, `${String(n).padStart(2, "0")}-${name}.png`);
  await page.evaluate(() => document.getElementById("__demo_cap")?.style.setProperty("visibility", "hidden")).catch(() => {});
  await page.screenshot({ path: f });
  await page.evaluate(() => document.getElementById("__demo_cap")?.style.setProperty("visibility", "visible")).catch(() => {});
}

/** On-screen caption (pill above the tab bar); survives in-app navigation, re-set after page loads. */
const CAPTION_JS = `
window.__caption = (t) => {
  let el = document.getElementById("__demo_cap");
  if (!el) {
    el = document.createElement("div");
    el.id = "__demo_cap";
    el.style.cssText = "position:fixed;left:12px;right:12px;top:68px;z-index:2147483647;pointer-events:none;" +
      "padding:7px 12px;border-radius:14px;background:rgba(10,12,20,.82);color:#fff;font:600 13px/1.3 system-ui,sans-serif;" +
      "text-align:center;box-shadow:0 4px 18px rgba(0,0,0,.4);border:1px solid rgba(255,255,255,.18);transition:opacity .3s";
    document.documentElement.appendChild(el);
  }
  el.textContent = t;
  el.style.opacity = t ? "1" : "0";
};`;
let lastCaption = "";
async function caption(page, text) {
  lastCaption = text;
  await page.evaluate((t) => window.__caption?.(t), text).catch(() => {});
}

/** Clicks something that opens a file input (the app creates <input type=file> on the fly). */
async function pickFiles(page, click, files) {
  const [fc] = await Promise.all([page.waitForEvent("filechooser", { timeout: 15_000 }), click()]);
  await fc.setFiles(files);
}

async function visible(loc, ms = 1500) {
  try {
    await loc.first().waitFor({ state: "visible", timeout: ms });
    return true;
  } catch {
    return false;
  }
}

/** Smooth scroll through the page so a viewer can read it. */
async function scrollThrough(page, { step = 380, pause = 900, max = 14 } = {}) {
  for (let i = 0; i < max; i++) {
    const done = await page.evaluate((s) => {
      const before = window.scrollY;
      window.scrollBy({ top: s, behavior: "smooth" });
      return before + window.innerHeight >= document.documentElement.scrollHeight - 4;
    }, step);
    await wait(pause);
    if (done) break;
  }
}
const toTop = (page) => page.evaluate(() => window.scrollTo({ top: 0, behavior: "smooth" }));

async function stepper(page, label, target) {
  const group = page.getByRole("group", { name: label, exact: true });
  const read = async () => Number((await group.locator("output").innerText()).replace(",", ".").replace(/[^0-9.]/g, ""));
  let v = await read();
  const btn = group.getByRole("button", { name: target > v ? `${label}: más` : `${label}: menos` });
  const clicks = Math.round(Math.abs(target - v) * 10);
  for (let i = 0; i < clicks; i++) await btn.click({ delay: 10 });
  v = await read();
  if (Math.abs(v - target) > 0.05) glitch(`tread stepper ${label}: wanted ${target}, shows ${v}`);
}

// ---------------------------------------------------------------- run
const browser = await chromium.launch({ headless: process.env.DEMO_HEADED !== "1" });
const context = await browser.newContext({
  viewport: { width: 390, height: 844 },
  deviceScaleFactor: 2,
  isMobile: true,
  hasTouch: true,
  colorScheme: "dark",
  locale: "es-ES",
  timezoneId: "Europe/Madrid",
  userAgent:
    "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Mobile Safari/537.36",
  recordVideo: { dir: VIDDIR, size: { width: 390, height: 844 } },
});
await context.addInitScript(CAPTION_JS);
const page = await context.newPage();
videoT0 = Date.now();
page.on("pageerror", (e) => glitch(`JS error on ${new URL(page.url()).pathname}: ${e.message}`));
page.on("console", (m) => {
  if (m.type() === "error" && !/favicon/.test(m.text())) glitch(`console error on ${new URL(page.url()).pathname}: ${m.text().slice(0, 200)}`);
});
page.on("response", (r) => {
  const u = new URL(r.url());
  if (u.pathname.startsWith("/api/") && r.status() >= 400) glitch(`HTTP ${r.status()} ${r.request().method()} ${u.pathname}`);
});
page.on("dialog", (d) => {
  glitch(`dialog: ${d.message()}`);
  void d.accept();
});
page.on("load", () => void (lastCaption && caption(page, lastCaption)));

let inspectionId = "";
let reportUrl = "";
let token = "";
let failed = null;
try {
  // ---- Home
  stage("Inicio");
  await page.goto(BASE + "/");
  await page.getByRole("link", { name: /Nueva recepción/ }).first().waitFor();
  await caption(page, "Recepción de un vehículo con el móvil: objetivo < 3 min");
  await wait(2500);
  await shot(page, "inicio");

  // ---- Plate
  stage("Matrícula", "rx");
  await page.getByRole("link", { name: /Nueva recepción/ }).first().click();
  await page.locator("#plate").waitFor();
  await caption(page, "1 · Matrícula: foto con la cámara (o se escribe)");
  const who = page.locator("#receptionist");
  if (await visible(who, 800)) {
    await who.fill("Laura");
    await page.locator("#plate").focus();
  }
  await wait(800);
  await pickFiles(page, () => page.getByRole("button", { name: "Leer matrícula con la cámara" }).click(), path.join(MEDIA, "plate.jpg"));
  stage("Lectura de la matrícula (servidor)", "wait");
  await caption(page, "Leyendo la matrícula… (vídeo acelerado)");
  let plateRead = "";
  const p0 = Date.now(), pv = vt();
  for (let i = 0; i < 120 && !plateRead; i++) {
    await new Promise((r) => setTimeout(r, 500));
    plateRead = (await page.locator("#plate").inputValue()).trim();
  }
  fastSegs.push([pv + 1, vt() - 0.5]);
  const plateS = (Date.now() - p0) / 1000;
  if (plateRead && plateS > 10) glitch(`plate read took ${plateS.toFixed(0)} s`);
  stage("Matrícula (confirmar)", "rx");
  await caption(page, "Matrícula leída de la foto");
  if (!plateRead) {
    glitch("plate photo not read within 60 s: typed by hand");
    await page.locator("#plate").pressSequentially(PLATE, { delay: 90 });
  } else if (plateRead.replace(/\s/g, "") !== PLATE.replace(/\s/g, "")) {
    glitch(`plate read as "${plateRead}" (expected "${PLATE}")`);
  }
  await wait(1200);
  await shot(page, "matricula");
  await page.getByRole("button", { name: /Empezar/ }).click();
  await page.waitForURL(/\/i\/[^/]+\/ruedas/);
  inspectionId = page.url().match(/\/i\/([^/]+)\//)[1];

  // ---- Wheel map
  stage("Mapa de ruedas", "rx");
  await caption(page, "2 · Las 4 ruedas: flanco (medida, DOT) + banda (profundidad)");
  await wait(2000);
  await shot(page, "ruedas");

  // ---- Sidewall FL: two photos (size + DOT)
  stage("Flanco FL (2 fotos)", "rx");
  await page.locator(".wt-FL").getByRole("link", { name: /Flanco/ }).click();
  await page.waitForURL(/\/rueda\/FL\/flanco/);
  await caption(page, "Flanco: foto de la medida y foto del DOT");
  await wait(1200);
  await shot(page, "flanco-origen");
  for (const [label, file] of [[/Subir foto/, "size.jpg"], [/Añadir foto DOT/, "dot.jpg"]]) {
    await pickFiles(page, () => page.getByRole("button", { name: label }).click(), path.join(SIDEWALL, file));
    const force = page.getByRole("button", { name: "Usar igualmente" });
    if (await visible(force, 1500)) {
      glitch(`sidewall ${file}: blur gate asked for "Usar igualmente"`);
      await force.click();
    }
    await wait(800);
  }
  stage("Lectura del flanco (servidor)", "wait");
  await caption(page, "Leyendo el flanco (OCR)… (vídeo acelerado)");
  const result = page.locator(".sidewall-result");
  const t0 = Date.now();
  const s0 = vt();
  const readOk = await visible(result, 180_000);
  const readS = (Date.now() - t0) / 1000;
  fastSegs.push([s0 + 1, vt() - 0.5]);
  console.log(`  sidewall read in ${readS.toFixed(1)} s`);
  if (readS > 20) glitch(`sidewall FL: OCR of the 2 photos took ${readS.toFixed(0)} s`);
  stage("Flanco FL (resultado)", "rx");
  if (!readOk) {
    glitch("sidewall FL: no read within 180 s, typed by hand");
    await page.locator("#sw-manual").fill("225/70 R17 91Y DOT 1317");
    await page.getByRole("button", { name: /Editar/ }).click();
    await visible(result, 10_000);
  } else {
    const txt = await result.innerText();
    if (!/225\/70/.test(txt)) glitch(`sidewall FL read "${txt.replace(/\s+/g, " ")}" (synthetic photo says 225/70 R17 91Y, DOT 1317)`);
  }
  await caption(page, "Medida, carga/velocidad y antigüedad leídas del flanco");
  await wait(2500);
  await shot(page, "flanco-leido");
  await page.getByRole("button", { name: /Correcto/ }).click();

  // ---- Tread FL..RL: manual depth gauge entry (no reference photo in the backup run)
  const depths = {
    FL: [6.2, 6.6, 6.3],
    FR: [6.0, 6.4, 6.1],
    RR: [2.8, 3.4, 2.6],
    RL: [2.9, 3.3, 2.7],
  };
  for (const pos of ["FL", "FR", "RR", "RL"]) {
    stage(pos === "FR" ? "Flanco FR a mano + banda FR" : `Banda ${pos} (manual)`, "rx");
    if (pos !== "FL") {
      if (pos === "FR") {
        // FR sidewall: the typed fallback (unreadable sidewall)
        await page.locator(".wt-FR").getByRole("link", { name: /Flanco/ }).click();
        await page.waitForURL(/\/rueda\/FR\/flanco/);
        await caption(page, "Flanco ilegible: se salta y se escribe el código a mano");
        await wait(900);
        await page.getByRole("button", { name: "Saltar" }).click();
        await page.locator("#sw-manual").pressSequentially("205/55 R16 91V DOT 3423", { delay: 40 });
        await page.getByRole("button", { name: /Editar/ }).click();
        if (!(await visible(result, 10_000))) glitch("FR manual sidewall code not accepted");
        await wait(1500);
        await shot(page, "flanco-manual");
        await page.getByRole("button", { name: /Correcto/ }).click();
      } else {
        await page.locator(`.wt-${pos}`).getByRole("link", { name: /Banda/ }).click();
      }
    }
    await page.waitForURL(new RegExp(`/rueda/${pos}/banda`));
    await caption(page, pos === "FL" ? "Banda: 3 surcos (interior, centro, exterior); aquí con profundímetro" : `Banda ${pos}: profundímetro`);
    if (pos === "FL") {
      await wait(1500);
      await shot(page, "banda-guia");
    }
    await page.locator("details.manual summary").click();
    await page.locator("details.manual .manual-body").scrollIntoViewIfNeeded();
    const [a, b, c] = depths[pos];
    await stepper(page, "interior", a);
    await stepper(page, "centro", b);
    await stepper(page, "exterior", c);
    if (pos === "FL" || pos === "RR") await shot(page, `banda-${pos}`);
    await page.getByRole("button", { name: "Guardar medida manual" }).click();
    if (!(await visible(page.getByText("Medida manual guardada"), 5000))) glitch(`tread ${pos}: no "guardada" toast`);
    await wait(900);
    await page.getByRole("link", { name: /Volver a ruedas|Siguiente rueda/ }).click();
    await page.waitForURL(/\/ruedas$/);
  }
  stage("Ruedas completas", "rx");
  await caption(page, "Semáforo por rueda: delantero bien, trasero a cambiar");
  await page.locator(".tone-pill").first().waitFor({ timeout: 10_000 }).catch(() => glitch("wheel map: no traffic-light pills after manual tread"));
  await wait(2500);
  await shot(page, "ruedas-completas");

  // ---- Walk-around upload + analysis
  stage("Vuelta 360° (subida)", "rx");
  await page.locator(`a[href$="/vuelta"]`).first().click();
  await page.waitForURL(/\/vuelta$/);
  await caption(page, "3 · Vuelta 360°: un vídeo alrededor del coche");
  await wait(1500);
  await shot(page, "vuelta-origen");
  await pickFiles(page, () => page.getByRole("button", { name: /Subir un vídeo/ }).click(), VIDEO);
  await page.getByText("Buscando daños en el vídeo").waitFor({ timeout: 120_000 });
  stage("Análisis del vídeo (servidor)", "wait");
  await caption(page, "La IA busca daños en el vídeo (vídeo acelerado)");
  await wait(1500);
  await shot(page, "vuelta-analizando");
  const a0 = vt();
  await page.waitForURL(/\/revision$/, { timeout: 15 * 60_000 });
  fastSegs.push([a0 + 1, vt() - 1]);

  // ---- Damage review
  stage("Revisión de daños", "rx");
  await caption(page, "4 · Revisión: la IA propone, la recepcionista confirma");
  const ok = page.getByRole("button", { name: "Entendido" });
  if (await visible(ok, 8000)) {
    await wait(1200);
    await shot(page, "revision-intro");
    await ok.click();
  }
  await page.locator(".diagram-card").waitFor();
  await wait(1500);
  await shot(page, "revision");
  const rows = page.locator(".dmg-list > li");
  const proposals = await rows.count();
  console.log(`  ${proposals} damage proposals`);
  if (proposals === 0) glitch("walk-around analysis proposed no damage");
  if (proposals > 0) {
    await rows.nth(0).scrollIntoViewIfNeeded();
    await caption(page, "Propuesta 1: confirmada");
    await rows.nth(0).getByRole("button", { name: "Confirmado" }).click();
    await wait(1300);
  }
  if (proposals > 1) {
    await rows.nth(1).scrollIntoViewIfNeeded();
    await caption(page, "Propuesta 2: descartada (falso positivo)");
    await rows.nth(1).getByRole("button", { name: "Descartar" }).click();
    await wait(1300);
  }
  // add one by hand: tap the diagram (front-left door area), pick the type, attach a photo
  await toTop(page);
  await wait(600);
  await caption(page, "Daño añadido a mano: toque en el diagrama + tipo + foto");
  const diag = page.locator("svg.car-diagram");
  await diag.scrollIntoViewIfNeeded();
  const box = await diag.boundingBox();
  await diag.click({ position: { x: box.width * 0.22, y: box.height * 0.42 } });
  const sheet = page.getByRole("dialog", { name: "Añadir daño" });
  await sheet.waitFor();
  await wait(1000);
  await sheet.getByRole("combobox", { name: "Tipo de daño" }).click();
  await page.getByRole("option", { name: "Rayada" }).click();
  await pickFiles(page, () => sheet.getByRole("button", { name: /Subir/ }).click(), path.join(MEDIA, "damage.jpg"));
  await sheet.locator(".media-attached").waitFor();
  await wait(1000);
  await shot(page, "revision-anadir");
  await sheet.getByRole("button", { name: "Añadir daño" }).click();
  await sheet.waitFor({ state: "detached", timeout: 30_000 });
  // any live damage without evidence blocks "next": give it a photo
  for (let i = 0; i < 10; i++) {
    const foto = page.locator(".dmg-list").getByRole("button", { name: /^Foto$/ }).first();
    if (!(await visible(foto, 500))) break;
    glitch("a damage had no photo/keyframe: attached one so the flow could go on");
    await pickFiles(page, () => foto.click(), path.join(MEDIA, "damage.jpg"));
    await wait(1500);
  }
  await page.locator(".dmg-list").scrollIntoViewIfNeeded();
  await wait(1800);
  await shot(page, "revision-lista");

  // ---- Deliver
  stage("Entregar (QR)", "rx");
  await page.getByRole("button", { name: "Paso siguiente" }).click();
  await page.waitForURL(/\/entregar$/, { timeout: 10_000 }).catch(async () => {
    glitch("review → deliver arrow did not navigate (blocked?)");
    await page.goto(`${BASE}/i/${inspectionId}/entregar`);
  });
  await caption(page, "5 · Entregar: el cliente escanea el QR");
  await page.locator(".qr-box").waitFor({ timeout: 60_000 });
  await wait(2500);
  await shot(page, "entregar");
  await scrollThrough(page, { max: 3 });
  stage(null);
  reportUrl = await page.getByRole("link", { name: /Ver como el cliente/ }).getAttribute("href");
  token = reportUrl.split("/r/")[1];

  // ---- Customer report
  stage("Informe del cliente");
  // Same tab (the app opens a new one): keeps one continuous recording.
  await page.goto(reportUrl.startsWith("http") ? reportUrl.replace(/^https?:\/\/[^/]+/, BASE) : BASE + reportUrl);
  await caption(page, "Informe del cliente (/r/…): semáforo y recomendación por eje");
  await page.waitForLoadState("networkidle");
  await wait(2500);
  await shot(page, "cliente");
  await scrollThrough(page, { pause: 1300 });
  await shot(page, "cliente-final");
  const pdfLink = page.getByRole("link", { name: /Descargar PDF|Informe para imprimir/ });
  if (await visible(pdfLink, 2000)) {
    const href = await pdfLink.getAttribute("href");
    const res = await page.request.get(new URL(href, BASE).toString());
    const ct = res.headers()["content-type"] ?? "";
    if (res.ok() && ct.includes("pdf")) {
      fs.writeFileSync(path.join(OUT, "report.pdf"), await res.body());
      console.log(`  PDF saved (${(await res.body()).length} bytes)`);
    } else if (/pdf/.test(href)) glitch(`PDF link ${href}: HTTP ${res.status()} ${ct}`);
  } else glitch("customer report: no PDF/print link");
  // the RODI-style printable sheet, shown in the recording
  await caption(page, "Versión imprimible para firmar (también en PDF)");
  await page.goto(`${BASE}/api/v1/public/${token}/report.html`);
  await page.waitForLoadState("networkidle");
  await wait(2000);
  await shot(page, "imprimible");
  await scrollThrough(page, { max: 5, pause: 1000 });

  // ---- Reports log + check-out
  stage("Informes → Salida");
  await page.goto(BASE + "/informes");
  await caption(page, "Informes entregados. Al devolver el coche: «Salida»");
  await page.locator(".report-row").first().waitFor();
  await wait(2200);
  await shot(page, "informes");
  const plateNow = (await page.locator(".report-row b").first().innerText()).trim();
  await page.getByRole("button", { name: `Registrar salida de ${plateNow}` }).click();
  await page.waitForURL(/\/vuelta$/);
  await caption(page, "Salida: solo otra vuelta 360°");
  await wait(1500);
  await shot(page, "salida-vuelta");
  await pickFiles(page, () => page.getByRole("button", { name: /Subir un vídeo/ }).click(), VIDEO_OUT);
  await page.getByText("Buscando daños en el vídeo").waitFor({ timeout: 120_000 });
  stage("Análisis salida (servidor)");
  await caption(page, "Analizando la vuelta de salida (vídeo acelerado)");
  const b0 = vt();
  await page.waitForURL(/\/comparar$/, { timeout: 15 * 60_000 });
  fastSegs.push([b0 + 1, vt() - 1]);

  // ---- Comparison
  stage("Entrada vs salida");
  await caption(page, "Entrada vs salida: nuevo, ya estaba, no visto");
  await page.locator(".cmp-cols").waitFor({ timeout: 60_000 }).catch(() => glitch("comparison did not render"));
  await wait(2500);
  await shot(page, "comparacion");
  await scrollThrough(page, { pause: 1200, max: 8 });
  await shot(page, "comparacion-sectores");
  await toTop(page);
  await caption(page, "Fin · Rodi Vision");
  await wait(2500);
  stage(null);
} catch (e) {
  failed = e;
  console.error(`\nFAILED at "${cur?.name ?? "?"}" (${page.url()}): ${e.message}`);
  await page.screenshot({ path: path.join(SHOTS, `zz-failure.png`) }).catch(() => {});
  stage(null);
}

const video = page.video();
await context.close();
await browser.close();

// ---------------------------------------------------------------- video
const raw = path.join(OUT, "raw.webm");
const mp4 = path.join(OUT, "backup.mp4");
if (video) {
  fs.copyFileSync(await video.path(), raw);
  fs.rmSync(VIDDIR, { recursive: true, force: true });
  try {
    // Speed up the analysis waits (no receptionist action there); everything else in real time.
    const segs = FAST > 0 ? fastSegs.filter(([a, b]) => b - a > 4) : [];
    const parts = [];
    let t = 0;
    for (const [a, b] of segs) {
      parts.push([t, a, 1]);
      parts.push([a, b, FAST]);
      t = b;
    }
    parts.push([t, null, 1]);
    const filters = parts.map(([a, b, k], i) =>
      `[0:v]trim=start=${a.toFixed(2)}${b != null ? `:end=${b.toFixed(2)}` : ""},setpts=(PTS-STARTPTS)/${k}[v${i}]`);
    const fc = `${filters.join(";")};${parts.map((_, i) => `[v${i}]`).join("")}concat=n=${parts.length}:v=1:a=0,fps=30,format=yuv420p[out]`;
    execFileSync("ffmpeg", ["-y", "-loglevel", "error", "-i", raw, "-filter_complex", fc, "-map", "[out]",
      "-c:v", "libx264", "-crf", "20", "-preset", "medium", "-movflags", "+faststart", mp4], { stdio: "inherit" });
  } catch (e) {
    glitch(`ffmpeg edit failed (${e.message}); raw.webm is still there`);
  }
}
const dur = (f) => {
  try {
    return Number(execFileSync("ffprobe", ["-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", f]).toString().trim());
  } catch {
    return null;
  }
};

// ---------------------------------------------------------------- report
const sum = (k) => stages.filter((s) => s.kind === k).reduce((a, s) => a + (s.s ?? 0), 0);
const rx = sum("rx"), waits = sum("wait"), checkin = rx + waits;
const lines = stages.map((s) => `  ${{ rx: "*", wait: "w" }[s.kind] ?? " "} ${s.name.padEnd(32)} ${(s.s ?? 0).toFixed(1).padStart(6)} s`);
const summary = [
  "",
  `Timing per stage (* = receptionist check-in work, w = check-in waiting on the server; pace x${PACE}):`,
  ...lines,
  `  check-in: receptionist ${rx.toFixed(1)} s + server waits ${waits.toFixed(1)} s = ${checkin.toFixed(1)} s (${checkin <= 180 ? "under" : "OVER"} 3 min; receptionist part ${rx <= 180 ? "under" : "OVER"} 3 min)`,
  `  video: raw ${dur(raw)?.toFixed(0) ?? "?"} s, edited ${fs.existsSync(mp4) ? dur(mp4)?.toFixed(0) : "?"} s (analysis waits x${FAST})`,
  `  inspection ${inspectionId}  report ${reportUrl}`,
  "",
  glitches.length ? `Glitches seen (${glitches.length}):\n${glitches.map((g) => `  - ${g}`).join("\n")}` : "No glitches seen.",
  "",
  `Output: ${mp4}\n        ${raw}\n        ${SHOTS}/ (${fs.readdirSync(SHOTS).length} screenshots)`,
];
console.log(summary.join("\n"));
fs.writeFileSync(path.join(OUT, "timing.json"), JSON.stringify({
  pace: PACE,
  stages: stages.map(({ name, kind, s }) => ({ name, kind, seconds: s })),
  checkin_receptionist_seconds: rx, checkin_server_wait_seconds: waits, checkin_seconds: checkin, fast_segments: fastSegs, inspection: inspectionId, report: reportUrl, glitches,
}, null, 2));
fs.writeFileSync(path.join(OUT, "glitches.txt"), glitches.join("\n") + "\n");
if (failed) process.exit(1);
