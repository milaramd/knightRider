import { useEffect, useState } from "react";

export type ScrollHideState = { y: number; hidden: boolean };

/** Near the top of the page the bar always shows. */
const TOP_ZONE = 24;
/** Ignore scroll jitter smaller than this (px) so the bar doesn't flicker. */
const THRESHOLD = 8;

/**
 * Next state of a "hide on scroll down, show on scroll up" bar.
 * `y` is the new scroll offset, `max` the largest reachable offset (iOS rubber-band
 * overscroll past either end is clamped so the bounce back doesn't toggle the bar).
 * The anchor `y` only moves once the scroll passes the threshold, so slow scrolls
 * in small steps still add up.
 */
export function nextScrollHide(prev: ScrollHideState, y: number, max: number): ScrollHideState {
  const cy = Math.min(Math.max(y, 0), Math.max(max, 0));
  if (cy <= TOP_ZONE) return prev.hidden || prev.y !== cy ? { y: cy, hidden: false } : prev;
  const d = cy - prev.y;
  if (Math.abs(d) < THRESHOLD) return prev;
  return { y: cy, hidden: d > 0 };
}

/** True while the page is being scrolled down. A change of `resetKey` (the route) shows the
 *  bar again; the returned `show` reveals it on demand (e.g. keyboard focus). */
export function useHideOnScroll(resetKey: unknown): [boolean, () => void] {
  const [hidden, setHidden] = useState(false);
  useEffect(() => {
    let state: ScrollHideState = { y: window.scrollY, hidden: false };
    setHidden(false);
    let frame = 0;
    const onScroll = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        const max = document.documentElement.scrollHeight - window.innerHeight;
        const next = nextScrollHide(state, window.scrollY, max);
        if (next.hidden !== state.hidden) setHidden(next.hidden);
        state = next;
      });
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      window.removeEventListener("scroll", onScroll);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [resetKey]);
  return [hidden, () => setHidden(false)];
}
