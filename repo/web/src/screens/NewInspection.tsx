import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { Alert, Icon } from "../ui/glass";

/** Step 0: plate. If the plate has an open check-in, offer check-out (L5 extra) — TODO. */
export function NewInspection() {
  const [plate, setPlate] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const nav = useNavigate();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const insp = await api.createInspection(plate.trim());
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
      {error && (
        <div style={{ marginTop: "var(--sp-4)" }}>
          <Alert type="danger" title="No se pudo crear la recepción">{error}</Alert>
        </div>
      )}
      <div className="actions-stack">
        <button className={`btn btn--filled btn--xl btn--block ${busy ? "is-loading" : ""}`} type="submit" disabled={busy || plate.trim().length < 4}>
          Empezar <Icon name="chevron" />
        </button>
      </div>
    </form>
  );
}
