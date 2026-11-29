/** Last flow step (/i/:id/entregar): the inspection is finished, so "Nueva" starts the next one. */
const DELIVER_STEP = 6;

export interface Tab {
  to: string;
  icon: string;
  label: string;
  /** Highlight: the tab owns this page (prefix match, sub-pages included). */
  match: (pathname: string) => boolean;
  /** Swallow the tap (scroll to top instead of navigating): already at the tab's root, or,
   *  for "Nueva", inside an inspection still in progress (navigating would reset the flow). */
  stays: (pathname: string, step: number | undefined) => boolean;
}

export const TABS: Tab[] = [
  {
    to: "/", icon: "home", label: "Inicio",
    match: (p) => p === "/",
    stays: (p) => p === "/",
  },
  {
    // The whole inspection flow (/recepcion/nueva, /i/:id/…) belongs to "Nueva".
    to: "/recepcion/nueva", icon: "plus", label: "Nueva",
    match: (p) => p.startsWith("/recepcion") || p.startsWith("/i/"),
    // Steps 0-5 (plate to review). Not /i/:id/entregar (6) nor /i/:id/comparar (7): both end an inspection.
    stays: (p, step) => p === "/recepcion/nueva" || (step != null && step < DELIVER_STEP),
  },
  {
    to: "/l5", icon: "video", label: "Vueltas",
    match: (p) => p.startsWith("/l5"),
    // Only the list itself: from /l5/:element or /l5/comparar the tab goes back to the list.
    stays: (p) => p === "/l5",
  },
];
