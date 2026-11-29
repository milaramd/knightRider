import { useEffect, useRef, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { getReceptionist, setReceptionist } from "../receptionist";
import { Alert, Icon, toast } from "../ui/glass";
import { useCapture } from "../capture/CaptureProvider";
import { PlateReadGate, plateChoices, shrinkPhoto } from "../plate";
import { NEW_INSPECTION, patchDraft, removeDraft, setDraftField, useDraftField } from "../drafts";

/** Step 0: plate. If the plate has an open check-in, offer check-out (L5 extra) — TODO.
 *  `?i=<id>` (back arrow from a later step): edit that inspection's plate instead of starting a new one. */
export function NewInspection() {
  const [search] = useSearchParams();
  const existing = search.get("i");
  // Unsubmitted plate survives reloads: in the inspection's draft, or in NEW_INSPECTION before it exists.
  const [plate, setPlate] = useDraftField(existing ?? NEW_INSPECTION, "plateInput", "");
  const [saved, setSaved] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const nav = useNavigate();
  const read = usePlateReader(setPlate);

  useEffect(() => {
    setSaved(null);
    if (!existing) return;
    let live = true;
    api.getInspection(existing).then(
      (a) => {
        if (!live) return;
        setSaved(a.plate);
        setPlate((p) => p || a.plate);
      },
      (e: Error) => live && setError(e.message),
    );
    return () => { live = false; };
  }, [existing]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    read.cancel();
    setError(null);
    setBusy(true);
    try {
      if (existing) {
        if (norm(plate) !== norm(saved ?? "")) await api.setPlate(existing, plate.trim());
        patchDraft(existing, { plate: plate.trim() });
        setDraftField(existing, "plateInput", undefined);
        nav(`/i/${existing}/ruedas`);
        return;
      }
      const insp = await api.createInspection(plate.trim());
      removeDraft(NEW_INSPECTION);
      const who = getReceptionist();
      patchDraft(insp.id, { plate: plate.trim(), kind: "CHECKIN", ...(who ? { createdBy: who } : {}) });
      nav(`/i/${insp.id}/ruedas`);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="glass card" onSubmit={submit}>
      <div className="field">
        <label className="visually-hidden" htmlFor="plate">Matrícula</label>
        <div className="plate-field">
          <span className="plate-eu" aria-hidden="true">E</span>
          <input
            id="plate"
            className="input plate-input"
            value={plate}
            onChange={(e) => { read.typed(); setPlate(e.target.value.toUpperCase()); }}
            placeholder="6494 MGP"
            autoCapitalize="characters"
            autoComplete="off"
            autoCorrect="off"
            spellCheck={false}
            inputMode="text"
            enterKeyHint="go"
            autoFocus
            required
          />
          <button
            type="button"
            className={`btn btn--prominent btn--icon btn--lg plate-read ${read.busy ? "is-loading" : ""}`}
            onClick={read.start}
            disabled={read.busy}
            aria-label="Leer matrícula con la cámara"
            title="Leer matrícula"
          >
            <Icon name="camera" />
          </button>
        </div>
        {read.others.length > 0 && (
          <div className="plate-alts" role="group" aria-label="Otras lecturas de la matrícula">
            <span className="meta">¿O es…?</span>
            {read.others.map((p) => (
              <button key={p} type="button" className="chip" onClick={() => read.pick(p, plate)}>{p}</button>
            ))}
          </div>
        )}
      </div>
      {!existing && <ReceptionistField />}
      {error && (
        <div className="mt-4">
          <Alert type="danger" title={existing ? "No se pudo guardar la matrícula" : "No se pudo crear la recepción"}>{error}</Alert>
        </div>
      )}
      <div className="actions-stack">
        <button className={`btn btn--filled btn--xl btn--block ${busy ? "is-loading" : ""}`} type="submit" disabled={busy || plate.trim().length < 4}>
          {existing ? "Continuar" : "Empezar"} <Icon name="chevron" />
        </button>
      </div>
    </form>
  );
}

/** "Leer matrícula": system camera -> POST /plate/read -> fill the field. Optional and
 *  never blocking: the field stays editable while it reads, and anything typed meanwhile wins
 *  (the reading then only shows up as chips). Failures are a toast, nothing more. */
function usePlateReader(setPlate: (p: string) => void) {
  const capture = useCapture();
  const [busy, setBusy] = useState(false);
  const [others, setOthers] = useState<string[]>([]);
  const gate = useRef(new PlateReadGate()).current;
  // Leaving the screen drops a read in flight: setPlate writes to the draft store even after
  // unmount, and would resurrect a draft that submit just removed.
  useEffect(() => () => gate.cancel(), [gate]);

  async function start() {
    const shot = await capture.systemCamera("photo").catch(() => null);
    if (!shot) return; // backed out of the camera
    const mine = gate.begin();
    setBusy(true);
    setOthers([]);
    try {
      const r = await api.readPlate(await shrinkPhoto(shot.blob), shot.name || "plate.jpg");
      const outcome = gate.outcome(mine);
      if (outcome === "stale") return;
      const { best, others } = plateChoices(r);
      if (!best) {
        toast("No se ha podido leer la matrícula. Escríbela a mano.", { type: "warning" });
        return;
      }
      if (outcome === "chips") {
        setOthers([best, ...others]);
      } else {
        setPlate(best);
        setOthers(others);
      }
    } catch {
      if (gate.isCurrent(mine)) toast("No se pudo leer la matrícula. Escríbela a mano.", { type: "warning" });
    } finally {
      if (gate.isCurrent(mine)) setBusy(false);
    }
  }

  return {
    busy,
    others,
    start,
    typed: () => gate.userEdited(),
    /** Chip tapped: it goes in the field, what was there becomes a chip. A read still
     *  running then only adds chips, it never replaces the plate just chosen. */
    pick: (p: string, current: string) => {
      gate.userEdited();
      setPlate(p);
      setOthers((o) => o.map((x) => (x === p ? current : x)).filter((x) => x.trim()));
    },
    /** Form submitted: whatever is still reading must not touch the field or the draft. */
    cancel: () => {
      gate.cancel();
      setBusy(false);
    },
  };
}

const norm = (p: string) => p.trim().toUpperCase().split(/\s+/).join(" ");

/** Who is doing the check-in (no accounts). Asked once per device, optional, saved as typed;
 *  sent as created_by so Home can group unfinished inspections by person. */
function ReceptionistField() {
  const [name, setName] = useState(getReceptionist);
  const [editing, setEditing] = useState(() => !getReceptionist());

  if (!editing) {
    return (
      <p className="receptionist-line meta">
        Recepcionista: <b>{name}</b>{" "}
        <button type="button" className="btn btn--sm btn--plain receptionist-change" onClick={() => setEditing(true)}>
          Cambiar
        </button>
      </p>
    );
  }
  return (
    <div className="field mt-4">
      <label className="label" htmlFor="receptionist">Tu nombre (opcional)</label>
      <input
        id="receptionist"
        className="input"
        value={name}
        onChange={(e) => { setName(e.target.value); setReceptionist(e.target.value); }}
        onBlur={() => name.trim() && setEditing(false)}
        placeholder="Para encontrar tus recepciones sin terminar"
        autoComplete="name"
        enterKeyHint="next"
        maxLength={40}
      />
    </div>
  );
}
