/**
 * Server waits: time the receptionist spends only waiting for the server (walk-around
 * analysis, sidewall read, report generation) is shown in the flow timer but does not count
 * toward the < 3 min target. A screen marks its waiting state with useServerWait(id, active).
 *
 * Overlapping waits of one inspection count once (the clock runs while at least one is
 * open). Finished waits are kept in the draft (waitedMs), so a reload keeps them.
 */
import { useEffect } from "react";
import { getDraft, patchDraft } from "./drafts";

const open = new Map<string, { n: number; since: number }>();

/** Opens a wait for inspection id; the returned function closes it (idempotent). */
export function beginWait(id: string, now: () => number = Date.now): () => void {
  const o = open.get(id);
  if (o) o.n++;
  else open.set(id, { n: 1, since: now() });
  let done = false;
  return () => {
    if (done) return;
    done = true;
    const cur = open.get(id);
    if (!cur) return;
    if (--cur.n > 0) return;
    open.delete(id);
    const add = Math.max(0, now() - cur.since);
    patchDraft(id, { waitedMs: (getDraft(id)?.waitedMs ?? 0) + add });
  };
}

/** Ms waited for the server so far, the open wait included. */
export function waitedMs(id: string, now = Date.now()): number {
  const o = open.get(id);
  return (getDraft(id)?.waitedMs ?? 0) + (o ? Math.max(0, now - o.since) : 0);
}

/** True while a wait is open for inspection id. */
export const isWaiting = (id: string) => open.has(id);

/** Marks the screen as waiting for the server while active is true. */
export function useServerWait(id: string | undefined, active: boolean) {
  useEffect(() => {
    if (!id || !active) return;
    return beginWait(id);
  }, [id, active]);
}
