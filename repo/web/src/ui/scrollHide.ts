import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";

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

/** Mutable tracker around `nextScrollHide`. `show()` also resets the anchor, so after the bar is
 *  revealed on demand (keyboard focus) the next downward scroll hides it again. */
export function createScrollHide(y: number) {
  let state: ScrollHideState = { y, hidden: false };
  return {
    get hidden() { return state.hidden; },
    scroll(y: number, max: number): boolean {
      state = nextScrollHide(state, y, max);
      return state.hidden;
    },
    show(y: number) {
      state = { y, hidden: false };
    },
  };
}

/** True while the page is being scrolled down. A change of `resetKey` (the route) shows the
 *  bar again; the returned `show` reveals it on demand (e.g. keyboard focus). */
export function useHideOnScroll(resetKey: unknown): [boolean, () => void] {
  const [hidden, setHidden] = useState(false);
  const tracker = useRef<ReturnType<typeof createScrollHide> | null>(null);
  useEffect(() => {
    const t = createScrollHide(window.scrollY);
    tracker.current = t;
    setHidden(false);
    let frame = 0;
    const onScroll = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        const max = document.documentElement.scrollHeight - window.innerHeight;
        const was = t.hidden;
        if (t.scroll(window.scrollY, max) !== was) setHidden(t.hidden);
      });
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      window.removeEventListener("scroll", onScroll);
      if (frame) cancelAnimationFrame(frame);
      if (tracker.current === t) tracker.current = null;
    };
  }, [resetKey]);
  const show = useCallback(() => {
    tracker.current?.show(window.scrollY);
    setHidden(false);
  }, []);
  return [hidden, show];
}

/* Forced hide: a screen with a live camera preview registers here so the fixed tab bar can't
 * sit over its shutter (a mis-tap would leave the flow or cut a recording). Counted, so
 * overlapping registrations (e.g. during a route change) don't cancel each other. */
let forced = 0;
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

export function useHideTabBar(active: boolean) {
  useEffect(() => {
    if (!active) return;
    forced++;
    emit();
    return () => {
      forced--;
      emit();
    };
  }, [active]);
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => { listeners.delete(l); };
};

/** True while some screen asks for the tab bar to stay out of the way. */
export function useTabBarForcedHidden(): boolean {
  return useSyncExternalStore(subscribe, () => forced > 0, () => false);
}
