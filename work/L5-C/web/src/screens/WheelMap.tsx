import { Link, useParams } from "react-router-dom";
import type { WheelPos } from "../api/types";

/** Step 1: top view, FL -> FR -> RR -> RL (natural walk). Next wheel pulses (TODO). */
const ORDER: WheelPos[] = ["FL", "FR", "RR", "RL"];
const LABEL: Record<WheelPos, string> = {
  FL: "Delantera izquierda",
  FR: "Delantera derecha",
  RL: "Trasera izquierda",
  RR: "Trasera derecha",
};

export function WheelMap() {
  const { id } = useParams();
  return (
    <section>
      <h2>Ruedas</h2>
      <ol>
        {ORDER.map((pos) => (
          <li key={pos}>
            {LABEL[pos]}: <Link to={`/i/${id}/rueda/${pos}/flanco`}>flanco</Link> ·{" "}
            <Link to={`/i/${id}/rueda/${pos}/banda`}>banda</Link>
          </li>
        ))}
      </ol>
      <Link className="btn primary" to={`/i/${id}/vuelta`}>Vuelta 360°</Link>
    </section>
  );
}
