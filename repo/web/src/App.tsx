import { useEffect, useState } from "react";
import { Link, matchPath, Route, Routes, useLocation } from "react-router-dom";
import { routes } from "./routes";
import { SideLegend } from "./components/SideLegend";
import { Icon, useLens } from "./ui/glass";

/** Receptionist flow stages shown in the top bar (route `step` → stage). */
const STAGES = ["Matrícula", "Ruedas", "Vuelta", "Revisión", "Entregar"] as const;
const STAGE_OF: Record<number, number> = { 0: 0, 1: 1, 2: 1, 3: 1, 4: 2, 5: 3, 6: 4 };
const TARGET_S = 180;

function useCurrentRoute() {
  const { pathname } = useLocation();
  for (const r of routes) {
    const m = matchPath(r.path, pathname);
    if (m) return { route: r, params: m.params };
  }
  return { route: undefined, params: {} as Record<string, string | undefined> };
}

/** Elapsed time since the inspection started on this device (the < 3 min goal). */
function useFlowTimer(id: string | undefined) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!id) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [id]);
  if (!id) return null;
  const key = `rodi:t0:${id}`;
  let t0 = Number(safeGet(key));
  if (!t0) {
    t0 = Date.now();
    safeSet(key, String(t0));
  }
  return Math.max(0, Math.round((now - t0) / 1000));
}
function safeGet(k: string) {
  try { return localStorage.getItem(k); } catch { return null; }
}
function safeSet(k: string, v: string) {
  try { localStorage.setItem(k, v); } catch { /* private mode */ }
}

function FlowBar({ step, seconds }: { step: number; seconds: number | null }) {
  const stage = STAGE_OF[step] ?? 0;
  const over = seconds != null && seconds > TARGET_S;
  return (
    <div className="flowbar" aria-label={`Paso ${stage + 1} de ${STAGES.length}: ${STAGES[stage]}`}>
      <ol className="flow-steps">
        {STAGES.map((s, i) => (
          <li key={s} className={i < stage ? "is-done" : i === stage ? "is-current" : ""} title={s}>
            <span className="flow-dot">{i < stage ? <Icon name="check" /> : i + 1}</span>
            <span className="flow-label">{s}</span>
          </li>
        ))}
      </ol>
      {seconds != null && (
        <span className={`badge num ${over ? "badge--warning" : ""}`} title="Objetivo: menos de 3 minutos por vehículo">
          {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")}
        </span>
      )}
    </div>
  );
}

const TABS = [
  { to: "/", icon: "home", label: "Inicio", match: (p: string) => p === "/" },
  { to: "/recepcion/nueva", icon: "plus", label: "Nueva", match: (p: string) => p.startsWith("/recepcion") },
  { to: "/subir", icon: "upload", label: "Subir", match: (p: string) => p.startsWith("/subir") },
  { to: "/l5", icon: "video", label: "Vueltas", match: (p: string) => p.startsWith("/l5") },
];

function TabBar() {
  const { pathname } = useLocation();
  const ref = useLens<HTMLElement>();
  return (
    <nav ref={ref} className="tabbar glass glass--lens glass--float app-tabbar" aria-label="Secciones">
      {TABS.map((t) => (
        <Link key={t.to} to={t.to} className={t.match(pathname) ? "is-active" : ""} aria-current={t.match(pathname) ? "page" : undefined}>
          <Icon name={t.icon} />
          {t.label}
        </Link>
      ))}
    </nav>
  );
}

function TopBar({ step, id }: { step?: number; id?: string }) {
  const ref = useLens<HTMLElement>();
  const seconds = useFlowTimer(step != null && step > 0 ? id : undefined);
  return (
    <header ref={ref} className="navbar glass glass--lens glass--float app-navbar">
      <Link className="brand" to="/" aria-label="Rodi Vision, inicio">
        <span className="brand-mark rodi-mark" aria-hidden="true" />
        <span className="brand-name">Rodi<span className="brand-accent"> Vision</span></span>
      </Link>
      {step != null ? <FlowBar step={step} seconds={seconds} /> : <span className="grow" />}
      <div className="nav-actions">
        <SideLegend />
      </div>
    </header>
  );
}

export function App() {
  const { pathname } = useLocation();
  const { route, params } = useCurrentRoute();
  // The customer page (/r/:token) is public and has its own header: no receptionist chrome.
  const customer = pathname.startsWith("/r/");
  const inFlow = route?.step != null;

  useEffect(() => {
    document.title = route ? `${route.title} · Rodi Vision` : "Rodi Vision";
    window.scrollTo({ top: 0 });
  }, [route]);

  return (
    <div className={customer ? "app app-customer" : inFlow ? "app app-flow" : "app app-home"}>
      {!customer && <TopBar step={route?.step} id={params.id} />}
      <main>
        <Routes>
          {routes.map(({ path, component: C }) => (
            <Route key={path} path={path} element={<C />} />
          ))}
          <Route
            path="*"
            element={
              <section className="glass card empty">
                <h2>Página no encontrada</h2>
                <Link className="btn btn--filled" to="/">Volver al inicio</Link>
              </section>
            }
          />
        </Routes>
      </main>
      {!customer && !inFlow && <TabBar />}
    </div>
  );
}
