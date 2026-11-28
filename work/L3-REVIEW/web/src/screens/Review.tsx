import zones from "../../../schemas/zones.json";
import { StubScreen } from "../components/StubScreen";

/** Step 5: wheels table + damage list; Confirmar / Pendiente / Descartar; "Añadir daño" by tapping the diagram. */
export function Review() {
  return (
    <StubScreen title="Revisión" level="L4 + L5">
      <p>{zones.parts.length} zonas en el diagrama (schemas/zones.json, compartido con Go).</p>
    </StubScreen>
  );
}
