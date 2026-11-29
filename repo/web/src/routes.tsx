import type { ComponentType } from "react";
import { Home } from "./screens/Home";
import { NewInspection } from "./screens/NewInspection";
import { WheelMap } from "./screens/WheelMap";
import { SidewallCapture } from "./screens/SidewallCapture";
import { TreadCapture } from "./screens/TreadCapture";
import { Walkaround } from "./screens/Walkaround";
import { Review } from "./screens/Review";
import { Deliver } from "./screens/Deliver";
import { UploadExisting } from "./screens/UploadExisting";
import { CustomerReport } from "./screens/CustomerReport";
import { Compare } from "./screens/Compare";
import { PastReports, StaffReport } from "./screens/PastReports";
import { L5Index } from "./l5/L5Index";
import { Calibration } from "./calib/Calibration";

export interface RouteDef {
  path: string;
  title: string;
  component: ComponentType;
  /** Step number in the receptionist flow (ARCHITECTURE.md §6), undefined = not a flow step. */
  step?: number;
}

// Receptionist flow (target < 3 min, zero training):
// 0 plate -> 1 wheel map -> 2 sidewall x4 -> 3 tread x4 -> 4 walk-around -> 5 review -> 6 deliver
export const routes: RouteDef[] = [
  { path: "/", title: "Inicio", component: Home },
  { path: "/recepcion/nueva", title: "Nueva recepción", component: NewInspection, step: 0 },
  { path: "/i/:id/ruedas", title: "Ruedas", component: WheelMap, step: 1 },
  { path: "/i/:id/rueda/:pos/flanco", title: "Flanco", component: SidewallCapture, step: 2 },
  { path: "/i/:id/rueda/:pos/banda", title: "Banda de rodadura", component: TreadCapture, step: 3 },
  { path: "/i/:id/vuelta", title: "Vuelta 360°", component: Walkaround, step: 4 },
  { path: "/i/:id/revision", title: "Revisión", component: Review, step: 5 },
  { path: "/i/:id/entregar", title: "Entregar", component: Deliver, step: 6 },
  // Check-out flow: 4 walk-around -> 5 review (optional) -> 7 comparison (flow.ts CHECKOUT_STAGES).
  { path: "/i/:id/comparar", title: "Entrada vs salida", component: Compare, step: 7 },
  { path: "/subir", title: "Subir fotos o vídeo", component: UploadExisting },
  { path: "/r/:token", title: "Informe", component: CustomerReport },
  // Staff log of finalized reports; a row opens the same customer view, with the app chrome kept.
  { path: "/informes", title: "Informes", component: PastReports },
  { path: "/informes/:token", title: "Informe", component: StaffReport },
  // L5 option C demo routes (no DB): videos processed by `rodi-grade l5` into out/l5.
  { path: "/l5", title: "Vueltas 360° procesadas", component: L5Index },
  { path: "/l5/comparar", title: "Entrada vs salida", component: Compare },
  { path: "/l5/:element", title: "Revisión de daños", component: Review },
  // Staff bench session (real tyres + depth gauge): L3/L2 calibration data, outside inspections.
  { path: "/calibracion", title: "Calibración", component: Calibration },
];
