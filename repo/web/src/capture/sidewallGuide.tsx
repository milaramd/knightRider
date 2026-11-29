/**
 * L2 sidewall capture guide shared by the receptionist screen (screens/SidewallCapture.tsx) and
 * the staff calibration bench (calib/CalibL2.tsx), so bench photos match production ones:
 *   shot 1 "MEDIDA": size string inside the guide box (e.g. 205/55 R16 91V)
 *   shot 2 "DOT":    the DOT line / date oval (e.g. DOT XXXX XXXX 3423)
 * Phone 20–30 cm from the sidewall, torch ON, light raking the letters at 30–45°.
 */
export const SIDEWALL_SHOTS = [
  { key: "size", label: "MEDIDA", hint: "Encuadra 205/55 R16 91V dentro del recuadro" },
  { key: "dot", label: "DOT", hint: "Encuadra el código DOT (4 cifras en el óvalo)" },
] as const;

/** Dashed guide box over the live preview. */
export function SidewallOverlay() {
  return (
    <svg className="overlay" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
      <rect x="8" y="38" width="84" height="24" rx="2" className="ov-guide" strokeWidth="2" strokeDasharray="8 5" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}
