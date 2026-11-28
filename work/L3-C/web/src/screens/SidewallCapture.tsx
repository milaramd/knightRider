import { useParams } from "react-router-dom";
import { StubScreen } from "../components/StubScreen";

/** Step 2 (x4): ghost arc + "pon el código aquí" box, torch, auto-shutter on quality gate; decoded preview with ✓ / Editar. */
export function SidewallCapture() {
  const { pos } = useParams();
  return <StubScreen title={`Flanco ${pos}`} level="L2" />;
}
