/** Wheel tile label: the size + load/speed on the first line, the DOT (if any) on a second
 *  line, so a long code ("225/70 R17 91Y DOT 3423") is never cut at the DOT. */
export function splitTyreCode(normalized: string | null | undefined): { main: string; dot: string | null } {
  const s = (normalized ?? "").trim();
  const i = s.search(/\bDOT\b/i);
  if (i < 0) return { main: s, dot: null };
  const main = s.slice(0, i).trim();
  const dot = s.slice(i).trim();
  return main ? { main, dot } : { main: dot, dot: null };
}
