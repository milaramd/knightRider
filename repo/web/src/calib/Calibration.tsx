import { useCallback, useEffect, useState } from "react";
import { NAME } from "../capture/treadGuide";
import { Alert, Icon, Segmented } from "../ui/glass";
import { calibApi, L2_ZIP, L3_ZIP } from "./api";
import { CalibL2 } from "./CalibL2";
import { CalibL3 } from "./CalibL3";
import { ago, median, mm, summaryGate, type CalibSummary } from "./logic";

type Tab = "l3" | "l2";
const TAB_KEY = "rodi:calib-tab";
const ZONE_SHORT = { INNER: "int", CENTER: "cen", OUTER: "ext" } as const;

/**
 * /calibracion: staff-only bench session with real tyres and the depth gauge (not part of the
 * receptionist flow; reached from a discreet link on Home). Captures go to RODI_CALIB_DIR on the
 * server, never into inspections, and download as the zips rodi-l3-calib / rodi-l2bench read.
 */
export function Calibration() {
  const [tab, setTab] = useState<Tab>(() => {
    try { return localStorage.getItem(TAB_KEY) === "l2" ? "l2" : "l3"; } catch { return "l3"; }
  });
  const [summary, setSummary] = useState<CalibSummary | null>(null);
  const [err, setErr] = useState<string | null>(null);

  // A poll answering after an upload must not put back the older progress (see summaryGate).
  const [gate] = useState(summaryGate);
  const refresh = useCallback(() => {
    const sent = performance.now();
    calibApi.summary().then(
      (s) => {
        if (gate.accept(sent)) setSummary(s);
        setErr(null);
      },
      (e: Error) => setErr(e.message),
    );
  }, [gate]);
  const onSummary = useCallback((s: CalibSummary) => {
    if (gate.accept(performance.now())) setSummary(s);
  }, [gate]);
  // Several phones can capture at once: keep the progress fresh.
  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 15000);
    return () => clearInterval(t);
  }, [refresh]);

  function pick(t: Tab) {
    setTab(t);
    try { localStorage.setItem(TAB_KEY, t); } catch { /* not remembered */ }
  }

  const l3 = summary?.l3;
  const l2 = summary?.l2;
  return (
    <section className="calib stack">
      <div className="page-head">
        <span className="eyebrow">Equipo · banco de pruebas</span>
        <h2>Calibración</h2>
        <p>Neumáticos reales y profundímetro. Nada de esto entra en una recepción.</p>
      </div>

      <Segmented
        label="Nivel"
        options={[{ value: "l3", label: "Banda (L3)" }, { value: "l2", label: "Flanco (L2)" }]}
        value={tab}
        onChange={pick}
      />
      {err && <Alert type="danger" title="Servidor">{err}</Alert>}

      {tab === "l3" ? <CalibL3 summary={summary} onSummary={onSummary} /> : <CalibL2 summary={summary} onSummary={onSummary} />}

      <section className="glass card card--sm calib-progress" aria-label="Progreso">
        <h3 className="mt-0">Progreso</h3>
        {tab === "l3" && l3 && (
          <>
            <ul className="list">
              {l3.methods.map((m) => (
                <li key={m.method} className="list-item glass-inset">
                  <span className="grow">
                    <b>{NAME[m.method]}</b>
                    <span className="meta num">
                      {m.photos} fotos · int {m.zones.INNER} · cen {m.zones.CENTER} · ext {m.zones.OUTER}
                    </span>
                  </span>
                  <span className="badge num" title="Neumáticos con los 3 surcos">
                    {m.tyres_complete}/{l3.tyres.length} neum.
                  </span>
                </li>
              ))}
            </ul>
            <p className="small muted mb-0 num">
              {l3.labelled_zones} surcos con profundímetro · {l3.timed_passes} pasadas cronometradas ·{" "}
              {l3.last ? `última: ${l3.last.tyre} ${NAME[l3.last.method]} ${ZONE_SHORT[l3.last.zone]}, ${ago(l3.last_at)}` : "sin fotos"}
            </p>
            {l3.tyres.length > 0 && (
              <details className="manual glass-inset calib-tyres">
                <summary>Neumáticos ({l3.tyres.length})</summary>
                <ul className="list">
                  {[...l3.tyres].reverse().map((t) => (
                    <li key={t.id} className="list-item">
                      <span className="grow">
                        <b>{t.id}</b>{t.tyre_size ? ` · ${t.tyre_size}` : ""}
                        <span className="meta num">
                          {(["INNER", "CENTER", "OUTER"] as const).map((z) => {
                            const v = median(t.gauge[z] ?? []);
                            return `${ZONE_SHORT[z]} ${v != null ? mm(v) : "—"}`;
                          }).join(" · ")} mm
                        </span>
                      </span>
                      <span className="meta">
                        {[...new Set(t.sessions.filter((s) => s.zones.length === 3).map((s) => NAME[s.method]))].join(", ") || "incompleto"}
                      </span>
                    </li>
                  ))}
                </ul>
              </details>
            )}
          </>
        )}
        {tab === "l2" && l2 && (
          <p className="small muted mb-0 num">
            {l2.elements} flancos · {l2.photos} fotos · {l2.last_at ? `último ${ago(l2.last_at)}` : "sin fotos"}
          </p>
        )}
        {!summary && !err && <p className="small muted mb-0">Cargando…</p>}
      </section>

      <section className="glass card card--sm calib-downloads" aria-label="Descargas">
        <h3 className="mt-0">Descargar para el banco</h3>
        <a className="btn btn--lg btn--block" href={L3_ZIP} download>
          <Icon name="download" /> Banda (L3): calib-data.zip
        </a>
        <a className="btn btn--lg btn--block" href={L2_ZIP} download>
          <Icon name="download" /> Flanco (L2): l2-photos.zip
        </a>
        <p className="hint mb-0">
          Descomprime en <code>repo/</code> y ejecuta <code>make l3-calib</code> (lee <code>calib-data/</code>) o{" "}
          <code>make l2-bench IN=l2-photos</code>. Ver README, «Sesión de calibración».
        </p>
      </section>
    </section>
  );
}
