import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";

/** Step 0: plate. If the plate has an open check-in, offer check-out (L5 extra) — TODO. */
export function NewInspection() {
  const [plate, setPlate] = useState("");
  const [error, setError] = useState<string | null>(null);
  const nav = useNavigate();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    try {
      const insp = await api.createInspection(plate);
      nav(`/i/${insp.id}/ruedas`);
    } catch (err) {
      setError((err as Error).message);
    }
  }

  return (
    <form onSubmit={submit}>
      <h2>Matrícula</h2>
      <input
        value={plate}
        onChange={(e) => setPlate(e.target.value.toUpperCase())}
        placeholder="6494 MGP"
        autoCapitalize="characters"
        inputMode="text"
        style={{ fontSize: "2rem", width: "100%" }}
        required
      />
      <p><button className="primary" type="submit">Empezar</button></p>
      {error && <p role="alert">{error}</p>}
    </form>
  );
}
