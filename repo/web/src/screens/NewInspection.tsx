import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { getReceptionist, setReceptionist } from "../receptionist";
import { Alert, Icon } from "../ui/glass";
import { getDraft, NEW_INSPECTION, patchDraft, removeDraft, setDraftField, useDraftField } from "../drafts";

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
      const pending = getDraft(NEW_INSPECTION);
      removeDraft(NEW_INSPECTION);
      patchDraft(insp.id, { plate: plate.trim(), ...(pending?.createdBy ? { createdBy: pending.createdBy } : {}) });
      nav(`/i/${insp.id}/ruedas`);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="glass card" onSubmit={submit}>
      <div className="page-head">
        <span className="eyebrow">Paso 1</span>
        <h2>Matrícula del vehículo</h2>
        <p>La verás en el informe del cliente y en la hoja de entrada.</p>
      </div>
      <div className="field">
        <label className="visually-hidden" htmlFor="plate">Matrícula</label>
        <div className="plate-field">
          <span className="plate-eu" aria-hidden="true">E</span>
          <input
            id="plate"
            className="input plate-input"
            value={plate}
            onChange={(e) => setPlate(e.target.value.toUpperCase())}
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
        </div>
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
