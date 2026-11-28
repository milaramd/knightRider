import { useEffect, useState } from "react";
import { l5api, draft } from "../l5/api";
import type { Compare as CompareT, CompareItem, Intake, VideoEntry, View } from "../l5/types";
import { VIEW_ES } from "../l5/types";
import { zoneLabel } from "../l5/zonemap";
import "../l5/l5.css";

/** L5 extra: check-in vs check-out. Red = possible new damage (PENDING, a human decides),
 *  grey = already at check-in, dashed = in check-in but not seen at check-out (occlusion, not a repair).
 *  Below: the same sector side by side from both videos for the human decision. */
export function Compare() {
  const [videos, setVideos] = useState<VideoEntry[]>([]);
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const [pair, setPair] = useState<{ ci: Intake; co: Intake } | null>(null);
  const [res, setRes] = useState<CompareT | null>(null);
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    l5api.videos().then(setVideos, (e: Error) => setErr(e.message));
  }, []);

  const run = async () => {
    setErr(null);
    try {
      // the reviewed drafts (if any) are what the receptionist actually signed
      const ci = draft.load(a) ?? (await l5api.intake(a));
      const co = draft.load(b) ?? (await l5api.intake(b));
      setPair({ ci, co });
      setRes(await l5api.compare(ci, co));
    } catch (e) {
      setErr((e as Error).message);
    }
  };

  const img = (p: string | null) => (p ? <img src={l5api.fileURL(p)} alt="" /> : <div className="muted">sin fotograma</div>);
  const list = (items: CompareItem[], cls: string, title: string) => (
    <div>
      <h3>{title} ({items.length})</h3>
      {items.map((it, i) => (
        <div key={i} className={`cmp-item ${cls}`}>
          {img(it.checkin_frame)}
          {img(it.checkout_frame)}
          <div className="cap">
            {zoneLabel(it.part, it.side, "")} · entrada #{it.checkin_n ?? "—"} · salida #{it.checkout_n ?? "—"}
            {it.match_score != null && ` · coincidencia ${Math.round(it.match_score * 100)} %`}
          </div>
        </div>
      ))}
    </div>
  );
  const views: View[] = ["FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"];
  const best = (i: Intake, v: View) =>
    (i.walk.keyframes ?? []).filter((k) => k.view === v && k.path).sort((x, y) => (y.sharpness ?? 0) - (x.sharpness ?? 0))[0];

  return (
    <section className="l5">
      <div className="page-head">
        <span className="eyebrow">L5 · extra</span>
        <h2>Entrada vs salida</h2>
      </div>
      <div className="glass card card--sm bar">
        <label className="field grow"><span className="label">Entrada</span><select className="select" value={a} onChange={(e) => setA(e.target.value)}><option value="">—</option>{videos.map((v) => <option key={v.element}>{v.element}</option>)}</select></label>
        <label className="field grow"><span className="label">Salida</span><select className="select" value={b} onChange={(e) => setB(e.target.value)}><option value="">—</option>{videos.map((v) => <option key={v.element}>{v.element}</option>)}</select></label>
        <button className="btn btn--filled btn--lg" disabled={!a || !b} onClick={run}>Comparar</button>
      </div>
      <p className="small muted mb-0">Empareja daños por pieza + lado (y cercanía en el diagrama). Sin registro de imagen todavía: lo nuevo queda «Pendiente» para decisión humana.</p>
      {err && <p className="banner alert alert--danger">{err}</p>}
      {res && (
        <div className="cmp-cols glass card">
          {list(res.new, "new", "Posible daño nuevo")}
          {list(res.existing, "existing", "Ya estaba a la entrada")}
          {list(res.not_seen, "not_seen", "No visto a la salida")}
        </div>
      )}
      {pair && (
        <div className="glass card">
          <h3>Mismo sector, lado a lado</h3>
          {views.map((v) => {
            const x = best(pair.ci, v), y = best(pair.co, v);
            if (!x && !y) return null;
            return (
              <div key={v} className="cmp-item existing">
                {img(x?.path ?? null)}
                {img(y?.path ?? null)}
                <div className="cap">{VIEW_ES[v]}</div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
