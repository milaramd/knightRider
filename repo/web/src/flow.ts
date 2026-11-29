import { useEffect, useState } from "react";
import { getDraft, patchDraft, subscribeDrafts } from "./drafts";

/** Which flow an inspection follows: a check-in (plate, wheels, walk-around, review, deliver) or a
 *  check-out (walk-around, optional review, comparison with its check-in). */
export type FlowKind = "CHECKIN" | "CHECKOUT";

/** Receptionist flow stages shown in the top bar (route `step` → stage). */
export const STAGES = ["Matrícula", "Ruedas", "Vuelta", "Revisión", "Entregar"] as const;
export const STAGE_OF: Record<number, number> = { 0: 0, 1: 1, 2: 1, 3: 1, 4: 2, 5: 3, 6: 4 };

/** Route step of /i/:id/comparar (the check-out's last stage, routes.tsx). */
export const COMPARE_STEP = 7;
/** Check-out stages: no tyres and no customer report, it ends at the comparison. */
export const CHECKOUT_STAGES = ["Vuelta", "Revisión", "Comparación"] as const;
const CHECKOUT_STAGE_OF: Record<number, number> = { 4: 0, 5: 1, [COMPARE_STEP]: 2 };

/** The kind to draw the flow with. Unknown (still loading, other device): a check-in, except on
 *  the comparison, which only exists for a check-out. */
export function flowKind(step: number, kind: FlowKind | null | undefined): FlowKind {
  return kind ?? (step === COMPARE_STEP ? "CHECKOUT" : "CHECKIN");
}

export function stagesFor(kind: FlowKind): readonly string[] {
  return kind === "CHECKOUT" ? CHECKOUT_STAGES : STAGES;
}

/** Stage index of a route step in this kind's flow; null when the page is not part of it
 *  (e.g. the wheel map or Deliver opened by URL for a check-out). */
export function stageOf(step: number, kind: FlowKind): number | null {
  return (kind === "CHECKOUT" ? CHECKOUT_STAGE_OF : STAGE_OF)[step] ?? null;
}

/** Main page of each stage. Every stage keeps its progress (server + draft cache, see drafts.ts),
 *  so the top-bar arrows can jump back and forth freely. */
export function stagePath(stage: number, id: string, kind: FlowKind = "CHECKIN"): string {
  if (kind === "CHECKOUT") {
    switch (stage) {
      case 0: return `/i/${id}/vuelta`;
      case 1: return `/i/${id}/revision`;
      default: return `/i/${id}/comparar`;
    }
  }
  switch (stage) {
    case 0: return `/recepcion/nueva?i=${encodeURIComponent(id)}`;
    case 1: return `/i/${id}/ruedas`;
    case 2: return `/i/${id}/vuelta`;
    case 3: return `/i/${id}/revision`;
    default: return `/i/${id}/entregar`;
  }
}

/** Back/forward targets for a route step. Inside a wheel capture screen (steps 2–3)
 *  "back" returns to the wheel map, not to the plate. A check-out moves only between its
 *  own stages: never to the plate, the wheels or Deliver. */
export function flowTargets(
  step: number,
  id: string | undefined,
  kind?: FlowKind | null,
): { prev: string | null; next: string | null } {
  if (!id) return { prev: null, next: null };
  const k = flowKind(step, kind);
  const stage = stageOf(step, k);
  if (k === "CHECKOUT") {
    // A check-in page opened for a check-out: the only way on is its walk-around.
    if (stage == null) return { prev: null, next: stagePath(0, id, k) };
    return {
      prev: stage > 0 ? stagePath(stage - 1, id, k) : null,
      next: stage < CHECKOUT_STAGES.length - 1 ? stagePath(stage + 1, id, k) : null,
    };
  }
  // The comparison opened for a check-in (it shows "not a check-out"): back to its review.
  if (stage == null) return { prev: stagePath(3, id), next: null };
  const prev = step === 2 || step === 3 ? stagePath(1, id) : stage > 0 ? stagePath(stage - 1, id) : null;
  const next = stage < STAGES.length - 1 ? stagePath(stage + 1, id) : null;
  return { prev, next };
}

/** Pages a check-out can resume at (anything else belongs to the check-in flow). */
export function isCheckoutPath(path: string, id: string): boolean {
  return [0, 1, 2].some((s) => path.split("?")[0] === stagePath(s, id, "CHECKOUT"));
}

/* Inspection kind, kept in the inspection's draft: set by whoever already has it (the check-out
 * start, the unfinished list, the screens' own getInspection), read by the top bar. */

/** Records the inspection's kind in its draft (no write when unchanged). */
export function rememberKind(id: string | undefined | null, kind: FlowKind | null | undefined) {
  if (!id || !kind || id.startsWith("_") || id.startsWith("demo-")) return;
  if (getDraft(id)?.kind !== kind) patchDraft(id, { kind });
}

/** The inspection's kind as recorded in its draft; null while unknown. */
export function useFlowKind(id: string | undefined): FlowKind | null {
  const [kind, setKind] = useState<FlowKind | null>(() => (id ? getDraft(id)?.kind ?? null : null));
  useEffect(() => {
    if (!id) return setKind(null);
    setKind(getDraft(id)?.kind ?? null);
    return subscribeDrafts((changed) => {
      if (changed === id) setKind(getDraft(id)?.kind ?? null);
    });
  }, [id]);
  return kind;
}

/* Leave guard: a screen doing something that would be lost on navigation
 * (e.g. a video being recorded) registers a message; the arrows ask first. */
let guard: string | null = null;

export function useLeaveGuard(message: string | null) {
  useEffect(() => {
    guard = message;
    return () => {
      if (guard === message) guard = null;
    };
  }, [message]);
}

export function confirmLeave(): boolean {
  return !guard || window.confirm(guard);
}

/* Next-step block: a screen with unfinished required input (e.g. a damage with
 * no photo or video) registers a message; the "next" arrow shows it instead of moving on. */
let nextBlock: string | null = null;

export function useNextBlock(message: string | null) {
  useEffect(() => {
    nextBlock = message;
    return () => {
      if (nextBlock === message) nextBlock = null;
    };
  }, [message]);
}

export function nextBlocked(): string | null {
  return nextBlock;
}
