import { useEffect, useState } from "react";
import { Link, matchPath, Route, Routes, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { routes } from "./routes";
import { confirmLeave, flowKind, flowTargets, nextBlocked, stageOf, stagesFor, useFlowKind } from "./flow";
import { SideLegend } from "./components/SideLegend";
import { Icon, dismissToasts, toast, useLens } from "./ui/glass";
import { useHideOnScroll, useTabBarForcedHidden } from "./ui/scrollHide";
import { ensureDraft, getDraft, patchDraft, pruneDrafts } from "./drafts";
import { TABS } from "./tabs";
import { isWaiting, waitedMs } from "./waits";

const TARGET_S = 180;
const fmt = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;

function useCurrentRoute() {
  const { pathname } = useLocation();
  for (const r of routes) {
    const m = matchPath(r.path, pathname);
    if (m) return { route: r, params: m.params };
  }
  return { route: undefined, params: {} as Record<string, string | undefined> };
}

/** Elapsed time since the inspection started on this device, and the receptionist's share of
 *  it: the < 3 min goal leaves out the time spent only waiting for the server (waits.ts). */
function useFlowTimer(id: string | undefined): { seconds: number; work: number; waiting: boolean } | null {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!id) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [id]);
  if (!id) return null;
  const t0 = (getDraft(id) ?? ensureDraft(id)).startedAt;
  const seconds = Math.max(0, Math.round((now - t0) / 1000));
  const work = Math.max(0, Math.round((now - t0 - waitedMs(id, now)) / 1000));
  return { seconds, work, waiting: isWaiting(id) };
}

/** Remembers the last flow page of the inspection, so it can be resumed after a reload. */
function useTrackFlowPath(id: string | undefined, step: number | undefined) {
  const { pathname, search } = useLocation();
  useEffect(() => {
    if (!id || step == null || id.startsWith("demo-")) return;
    const path = pathname + search;
    const d = getDraft(id);
    if (d?.path !== path || d.step !== step) patchDraft(id, { path, step });
  }, [id, step, pathname, search]);
}

function FlowArrow({ to, dir }: { to: string | null; dir: "prev" | "next" }) {
  const nav = useNavigate();
  const label = dir === "prev" ? "Paso anterior" : "Paso siguiente";
  return (
    <button
      type="button"
      className={`btn btn--icon btn--sm btn--plain flow-arrow flow-arrow--${dir}`}
      aria-label={label}
      title={label}
      disabled={!to}
      onClick={() => {
        if (!to) return;
        const block = dir === "next" ? nextBlocked() : null;
        if (block) toast(block, { type: "warning" });
        else if (confirmLeave()) nav(to);
      }}
    >
      <Icon name={dir === "prev" ? "back" : "chevron"} />
    </button>
  );
}

function FlowBar({ step, id, timer }: { step: number; id?: string; timer: ReturnType<typeof useFlowTimer> }) {
  // A check-out has its own short flow (walk-around, review, comparison): see flow.ts.
  const kind = flowKind(step, useFlowKind(id));
  const stages = stagesFor(kind);
  const stage = stageOf(step, kind);
  const at = stage ?? -1;
  // Amber only for receptionist time over 3 min: server waits (video analysis…) don't count.
  const over = timer != null && timer.work > TARGET_S;
  const { prev, next } = flowTargets(step, id, kind);
  const label = kind === "CHECKOUT" ? "Salida, paso" : "Paso";
  return (
    <div
      className="flowbar"
      aria-label={stage == null ? "Fuera del recorrido" : `${label} ${stage + 1} de ${stages.length}: ${stages[stage]}`}
    >
      <FlowArrow to={prev} dir="prev" />
      <ol className="flow-steps">
        {stages.map((s, i) => (
          <li key={s} className={i < at ? "is-done" : i === at ? "is-current" : ""} title={s}>
            <span className="flow-dot">{i < at ? <Icon name="check" /> : i + 1}</span>
            <span className="flow-label">{s}</span>
          </li>
        ))}
      </ol>
      <FlowArrow to={next} dir="next" />
      {timer != null && (
        <span
          className={`badge num flow-timer ${over ? "badge--warning" : ""} ${timer.waiting ? "is-waiting" : ""}`}
          title={`Objetivo: menos de 3 minutos por vehículo. Tu tiempo: ${fmt(timer.work)} (sin las esperas al servidor)`}
        >
          {fmt(timer.seconds)}
        </span>
      )}
    </div>
  );
}

/** Bottom tab bar on every staff screen. Slides away while scrolling down, back on scroll up,
 *  and stays away while a capture screen has a live camera (see useHideTabBar). */
function TabBar({ step }: { step?: number }) {
  const { pathname } = useLocation();
  const ref = useLens<HTMLElement>();
  const [scrolledAway, show] = useHideOnScroll(pathname);
  const forced = useTabBarForcedHidden();
  const hidden = scrolledAway || forced;
  return (
    <nav
      ref={ref}
      className={`tabbar glass glass--lens glass--float app-tabbar${hidden ? " is-hidden" : ""}`}
      aria-label="Secciones"
      aria-hidden={forced || undefined}
      onFocus={show}
    >
      {TABS.map((t) => {
        const active = t.match(pathname);
        return (
          <Link
            key={t.to}
            to={t.to}
            className={active ? "is-active" : ""}
            aria-current={active ? "page" : undefined}
            tabIndex={forced ? -1 : undefined}
            onClick={(e) => {
              // Already at the tab's root, or "Nueva" mid-inspection: don't reset the flow or
              // drop ?i=, just scroll to the top like a native tab bar. Sub-pages (/l5/:element,
              // /i/:id/comparar, /i/:id/entregar) still navigate, so the tab leads back.
              if (t.stays(pathname, step)) {
                e.preventDefault();
                window.scrollTo({ top: 0, behavior: "smooth" });
                return;
              }
              // Same leave guard as the top-bar arrows (e.g. a video being recorded).
              if (!confirmLeave()) e.preventDefault();
            }}
          >
            <Icon name={t.icon} />
            {t.label}
          </Link>
        );
      })}
    </nav>
  );
}

function TopBar({ step, id }: { step?: number; id?: string }) {
  const ref = useLens<HTMLElement>();
  const timer = useFlowTimer(step != null ? id : undefined);
  return (
    <header ref={ref} className="navbar glass glass--lens glass--float app-navbar">
      <Link className="brand" to="/" aria-label="Rodi Vision, inicio" onClick={(e) => !confirmLeave() && e.preventDefault()}>
        <span className="brand-mark rodi-mark" aria-hidden="true" />
        <span className="brand-name">Rodi<span className="brand-accent"> Vision</span></span>
      </Link>
      {step != null ? <FlowBar step={step} id={id} timer={timer} /> : <span className="grow" />}
      <div className="nav-actions">
        <SideLegend />
      </div>
    </header>
  );
}

export function App() {
  const { pathname } = useLocation();
  const { route, params } = useCurrentRoute();
  // Plate step reached with the arrows: /recepcion/nueva?i=<id> keeps the same inspection.
  const [search] = useSearchParams();
  const flowId = params.id ?? search.get("i") ?? undefined;
  // The customer page (/r/:token) is public and has its own header: no receptionist chrome.
  const customer = pathname.startsWith("/r/");
  const inFlow = route?.step != null;
  useTrackFlowPath(inFlow ? flowId : undefined, route?.step);
  useEffect(() => { pruneDrafts(); }, []);

  // A toast belongs to the screen that raised it: leaving the screen closes it.
  useEffect(() => dismissToasts(300), [pathname]);

  useEffect(() => {
    document.title = route ? `${route.title} · Rodi Vision` : "Rodi Vision";
    window.scrollTo({ top: 0 });
  }, [route]);

  return (
    <div className={customer ? "app app-customer" : inFlow ? "app app-flow" : "app"}>
      {!customer && <TopBar step={route?.step} id={flowId} />}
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
      {!customer && <TabBar step={route?.step} />}
    </div>
  );
}
