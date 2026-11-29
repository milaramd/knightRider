import { useEffect } from "react";

/** Receptionist flow stages shown in the top bar (route `step` → stage). */
export const STAGES = ["Matrícula", "Ruedas", "Vuelta", "Revisión", "Entregar"] as const;
export const STAGE_OF: Record<number, number> = { 0: 0, 1: 1, 2: 1, 3: 1, 4: 2, 5: 3, 6: 4 };

/** Main page of each stage. Every stage keeps its progress (server + draft cache, see drafts.ts),
 *  so the top-bar arrows can jump back and forth freely. */
export function stagePath(stage: number, id: string): string {
  switch (stage) {
    case 0: return `/recepcion/nueva?i=${encodeURIComponent(id)}`;
    case 1: return `/i/${id}/ruedas`;
    case 2: return `/i/${id}/vuelta`;
    case 3: return `/i/${id}/revision`;
    default: return `/i/${id}/entregar`;
  }
}

/** Back/forward targets for a route step. Inside a wheel capture screen (steps 2–3)
 *  "back" returns to the wheel map, not to the plate. */
export function flowTargets(step: number, id: string | undefined): { prev: string | null; next: string | null } {
  if (!id) return { prev: null, next: null };
  const stage = STAGE_OF[step] ?? 0;
  const prev = step === 2 || step === 3 ? stagePath(1, id) : stage > 0 ? stagePath(stage - 1, id) : null;
  const next = stage < STAGES.length - 1 ? stagePath(stage + 1, id) : null;
  return { prev, next };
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
