/* React helpers over glassyWeb (public/liquid-glass). The library's own behaviours scan the
   DOM once; React owns the DOM here, so stateful controls are re-implemented as components
   with the library's classes and markup. Spec: docs/02-unified/DESIGN-GLASS.md */
import { useEffect, useLayoutEffect, useRef, type ReactNode, type RefObject } from "react";

/** Real refraction (Chromium) on a .glass--lens element. Use on 1–3 surfaces per view. */
export function useLens<T extends HTMLElement>(): RefObject<T | null> {
  const ref = useRef<T>(null);
  useEffect(() => {
    if (ref.current) window.LG?.lens(ref.current);
  }, []);
  return ref;
}

export function toast(message: string, opts?: LGToastOptions) {
  window.LG?.toast(message, opts);
}

/** .segmented with the sliding thumb, controlled by React. */
export function Segmented<V extends string>({
  options,
  value,
  onChange,
  size,
  accent,
  label,
}: {
  options: ReadonlyArray<{ value: V; label: ReactNode }>;
  value: V;
  onChange: (v: V) => void;
  size?: "sm";
  accent?: boolean;
  label?: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const thumb = useRef<HTMLSpanElement>(null);
  const first = useRef(true);
  const place = () => {
    const sel = box.current?.querySelector<HTMLButtonElement>('button[aria-selected="true"]');
    const t = thumb.current;
    if (!sel || !t) return;
    t.style.width = `${sel.offsetWidth}px`;
    t.style.transform = `translateX(${sel.offsetLeft}px)`;
  };
  useLayoutEffect(() => {
    const t = thumb.current;
    if (t && first.current) {
      t.style.transition = "none";
      place();
      requestAnimationFrame(() => requestAnimationFrame(() => (t.style.transition = "")));
      first.current = false;
    } else place();
  });
  useEffect(() => {
    if (!box.current || !("ResizeObserver" in window)) return;
    const ro = new ResizeObserver(place);
    ro.observe(box.current);
    return () => ro.disconnect();
  }, []);
  const cls = ["segmented", size === "sm" && "segmented--sm", accent && "segmented--accent"].filter(Boolean).join(" ");
  return (
    <div ref={box} className={cls} role="tablist" aria-label={label}>
      <span ref={thumb} className="thumb" aria-hidden="true" />
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="tab"
          aria-selected={o.value === value}
          onClick={() => onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** .stepper for 0.1 mm manual entry (big targets: the receptionist wears gloves). */
export function Stepper({
  value,
  onChange,
  step = 0.1,
  min = 0,
  max = 12,
  format = (v: number) => v.toFixed(1),
  label,
}: {
  value: number;
  onChange: (v: number) => void;
  step?: number;
  min?: number;
  max?: number;
  format?: (v: number) => string;
  label: string;
}) {
  const set = (v: number) => onChange(Math.min(max, Math.max(min, +v.toFixed(2))));
  return (
    <div className="stepper stepper--lg" role="group" aria-label={label}>
      <button type="button" aria-label={`${label}: menos`} onClick={() => set(value - step)}>−</button>
      <output aria-live="polite">{format(value)}</output>
      <button type="button" aria-label={`${label}: más`} onClick={() => set(value + step)}>+</button>
    </div>
  );
}

/** Minimal line icons (24px grid, currentColor). Keep the set small. */
const PATHS: Record<string, string> = {
  home: "M3 11l9-7 9 7v9a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z",
  plus: "M12 5v14M5 12h14",
  upload: "M12 16V4m0 0l-5 5m5-5l5 5M4 16v3a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-3",
  video: "M3 7a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM16 10l5-3v10l-5-3",
  camera: "M4 8a2 2 0 0 1 2-2h2l2-2h4l2 2h2a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2zM12 17a4 4 0 1 0 0-8 4 4 0 0 0 0 8z",
  check: "M5 12.5l4.5 4.5L19 7.5",
  chevron: "M9 6l6 6-6 6",
  back: "M15 6l-6 6 6 6",
  tyre: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8z",
  report: "M7 3h7l5 5v12a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM14 3v5h5M9 13h6M9 17h4",
  car: "M5 16l1.5-5A2 2 0 0 1 8.4 9.6h7.2a2 2 0 0 1 1.9 1.4L19 16M4 16h16v3H4zM7 19v1M17 19v1",
  info: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5M12 8h.01",
  warn: "M12 4l9 16H3zM12 10v4M12 17h.01",
  share: "M12 4v12M12 4l-4 4M12 4l4 4M5 14v5h14v-5",
  edit: "M4 20h4L19 9l-4-4L4 16zM14 6l4 4",
  stop: "M7 7h10v10H7z",
  flash: "M13 3L5 14h6l-1 7 8-11h-6z",
};
export function Icon({ name, size }: { name: keyof typeof PATHS | string; size?: number }) {
  return (
    <svg viewBox="0 0 24 24" width={size} height={size} fill="none" stroke="currentColor" strokeWidth="1.9"
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={PATHS[name] ?? ""} />
    </svg>
  );
}

/** Alert with icon + optional title (status never by colour alone). */
export function Alert({ type = "info", title, children }: { type?: "info" | "success" | "warning" | "danger"; title?: ReactNode; children?: ReactNode }) {
  const icon = type === "success" ? "check" : type === "info" ? "info" : "warn";
  return (
    <div className={`alert alert--${type}`} role={type === "danger" ? "alert" : "status"}>
      <Icon name={icon} />
      <div>
        {title && <strong>{title}</strong>}
        {children && <p>{children}</p>}
      </div>
    </div>
  );
}
