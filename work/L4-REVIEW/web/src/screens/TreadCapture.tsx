import { useParams } from "react-router-dom";
import { StubScreen } from "../components/StubScreen";

/** Step 3 (x4): protocol overlay of the chosen L3 method (gauge / coin / card), 1–3 shots, 3 bars + traffic light. */
export function TreadCapture() {
  const { pos } = useParams();
  return <StubScreen title={`Banda ${pos}`} level="L3" />;
}
