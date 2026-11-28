// Customer-facing wording (Spanish). Presentation only: every decision and
// number comes from rodi.report.v1 (Go rule engine). No statistics are quoted
// here on purpose: the page must not claim anything we have not measured.
import type { Priority, TreadStatus, ValueSource, WearPattern, WheelPos } from "../api/types";

export const STATUS: Record<TreadStatus, { label: string; range: string; tone: string }> = {
  OK: { label: "Bien", range: "más de 4 mm", tone: "ok" },
  PLAN: { label: "Planificar", range: "de 3 a 4 mm", tone: "plan" },
  CHANGE: { label: "Cambiar", range: "de 1,6 a 3 mm", tone: "change" },
  ILLEGAL: { label: "Ilegal", range: "menos de 1,6 mm", tone: "illegal" },
  UNKNOWN: { label: "Sin medir", range: "sin dato", tone: "unknown" },
};

/** "¿Qué significa para mí?" — one paragraph per overall status. */
export const MEANING: Record<TreadStatus, string> = {
  OK: "Puede circular con tranquilidad. Sus neumáticos tienen dibujo de sobra para evacuar el agua. Le recomendamos volver a revisarlos en su próxima visita.",
  PLAN: "Hoy funcionan bien, pero se acercan al final de su vida útil. No hace falta cambiarlos ahora; conviene prever el cambio y revisarlos de nuevo en la próxima visita.",
  CHANGE: "Todavía son legales, pero con menos de 3 mm el neumático evacua peor el agua: en mojado el coche necesita más distancia para frenar y es más fácil perder adherencia. Le recomendamos cambiarlos pronto.",
  ILLEGAL: "Con menos de 1,6 mm el neumático no es legal: puede suponer una multa y no pasar la ITV. Sobre todo, en mojado el coche puede perder adherencia. No le recomendamos circular hasta cambiarlos.",
  UNKNOWN: "No hemos podido medir todas las ruedas. Pida al técnico que las revise con un profundímetro antes de decidir.",
};

export const WEAR: Record<WearPattern, string> = {
  EVEN: "Se gasta de forma uniforme: buena señal.",
  INNER: "Más gastada por el lado interior: suele indicar que conviene revisar la alineación.",
  OUTER: "Más gastada por el lado exterior: suele indicar que conviene revisar la alineación.",
  CENTER: "Más gastada en el centro: suele indicar presión demasiado alta.",
  SHOULDERS: "Más gastada en los dos lados: suele indicar presión baja.",
  UNKNOWN: "Con una sola medida no podemos ver cómo se gasta.",
};

export const WHEEL_NAME: Record<WheelPos, string> = {
  FL: "Delantera izquierda",
  FR: "Delantera derecha",
  RL: "Trasera izquierda",
  RR: "Trasera derecha",
};

export const PRIORITY: Record<Priority, string> = {
  URGENT: "Urgente",
  ACTION: "Recomendado",
  ADVICE: "Consejo",
  INFO: "Para su información",
};

export function sourceLabel(src: ValueSource, confidence: number | null): string {
  switch (src) {
    case "GAUGE":
      return "Medido con profundímetro";
    case "MANUAL":
      return "Medido por el técnico";
    case "CORRECTED":
      return "Medido con la app y revisado por el técnico";
    case "AUTO": {
      const c = confidence == null ? "" : confidence >= 0.8 ? " · confianza alta" : confidence >= 0.5 ? " · confianza media" : " · confianza baja";
      return "Medido con la app (foto)" + c;
    }
    default:
      return "Sin medir";
  }
}

/** 2.7 -> "2,7 mm" */
export function mm(v: number | null | undefined): string {
  return v == null ? "—" : `${v.toFixed(1).replace(".", ",")} mm`;
}

/** Same thresholds as Go tread.Classify (brief traffic light). */
export function classify(v: number | null): TreadStatus {
  if (v == null || Number.isNaN(v)) return "UNKNOWN";
  if (v < 1.6) return "ILLEGAL";
  if (v < 3.0) return "CHANGE";
  if (v <= 4.0) return "PLAN";
  return "OK";
}
