/* React helpers over glassyWeb (public/liquid-glass). The library's own behaviours scan the
   DOM once; React owns the DOM here, so stateful controls are re-implemented as components
   with the library's classes and markup. Spec: docs/02-unified/DESIGN-GLASS.md */
import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";

/** Real refraction (Chromium) on a .glass--lens element. Use on 1–3 surfaces per view. */
export function useLens<T extends HTMLElement>(): RefObject<T | null> {
  const ref = useRef<T>(null);
  useEffect(() => {
    if (ref.current) window.LG?.lens(ref.current);
  }, []);
  return ref;
}

const openToasts = new Map<() => void, number>(); // close -> shown at (ms)

/** Transient message (library toast). It is dismissed when the screen changes (dismissToasts). */
export function toast(message: string, opts?: LGToastOptions) {
  const close = window.LG?.toast(message, opts);
  if (!close) return;
  openToasts.set(close, Date.now());
  setTimeout(() => openToasts.delete(close), (opts?.timeout ?? 3800) + 500);
}

/** Closes the toasts of the previous screen. One shown in the last `graceMs` stays: it was raised
 *  for the navigation itself (e.g. "saved" then go back). */
export function dismissToasts(graceMs = 0, now = Date.now()) {
  for (const [close, at] of openToasts) {
    if (now - at < graceMs) continue;
    openToasts.delete(close);
    close();
  }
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
  download: "M12 4v12m0 0l-5-5m5 5l5-5M4 16v3a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-3",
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
  close: "M6 6l12 12M18 6L6 18",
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

/** Glass dropdown that replaces a native <select>. The OS draws a native select's option
 *  popup, so it can't take the glass look. The trigger keeps the library's .select styling,
 *  and the list is a thick-glass popover (the library's menu look) portalled to <body>, because
 *  glass cards clip it and their backdrop-filter breaks position: fixed for descendants.
 *  It deliberately does NOT carry the `.menu` class: liquid-glass.js sets `hidden` on every
 *  open `.menu` on any document click/Escape, which would hide the list on the very click that
 *  opens it. Keyboard behaviour follows the ARIA select-only combobox pattern (with typeahead). */
export function GlassSelect<V extends string>({
  value,
  onChange,
  options,
  placeholder = "—",
  disabled,
  label,
  className,
}: {
  value: V;
  onChange: (v: V) => void;
  options: ReadonlyArray<{ value: V; label: ReactNode }>;
  placeholder?: ReactNode;
  disabled?: boolean;
  label?: string;
  className?: string;
}) {
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const [pos, setPos] = useState<{ left: number; top: number; width: number; maxHeight: number; up: boolean } | null>(null);
  const btn = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const typed = useRef({ text: "", at: 0 });
  const id = useId();
  const cur = options.findIndex((o) => o.value === value);

  const place = () => {
    const r = btn.current?.getBoundingClientRect();
    if (!r) return;
    const gap = 6, margin = 12;
    const vh = window.visualViewport?.height ?? window.innerHeight;
    const below = vh - r.bottom - margin;
    const above = r.top - margin;
    // flip up when the whole list (up to 320px) doesn't fit below and there's more room above,
    // e.g. inside DamageReview's bottom sheet
    const want = Math.min(320, options.length * 44 + 12);
    const up = below < want && above > below;
    const width = Math.min(Math.max(r.width, 220), window.innerWidth - 2 * margin);
    const left = Math.max(margin, Math.min(r.left, window.innerWidth - margin - width));
    // opening upwards anchors the bottom edge, so the list grows away from the trigger
    setPos({
      left, width, up,
      top: up ? window.innerHeight - r.top + gap : r.bottom + gap,
      maxHeight: Math.max(132, Math.min(320, (up ? above : below) - gap)),
    });
  };
  const show = () => {
    if (disabled || !options.length) return;
    place();
    setActive(cur); // nothing highlighted until a choice exists or the keyboard moves
    setOpen(true);
  };
  const close = (focus = true) => {
    setOpen(false);
    if (focus) btn.current?.focus();
  };
  const pick = (i: number) => {
    const o = options[i];
    if (o && o.value !== value) onChange(o.value);
    close();
  };

  useEffect(() => {
    if (open && disabled) setOpen(false);
  }, [open, disabled]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!btn.current?.contains(t) && !list.current?.contains(t)) close(false);
    };
    const onScroll = (e: Event) => {
      if (list.current?.contains(e.target as Node)) return; // scrolling the list itself
      close(false);
    };
    // phone URL bar / keyboard resizes the viewport: follow the trigger instead of closing
    const onResize = () => place();
    document.addEventListener("pointerdown", onDown);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", onResize);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onResize);
    };
  }, [open]);

  // keep the active option visible; scroll only the list (scrollIntoView could scroll the page,
  // which would close the list through the scroll listener above)
  useLayoutEffect(() => {
    const ul = list.current;
    const li = ul?.querySelector<HTMLElement>(`[data-i="${active}"]`);
    if (!ul || !li) return;
    if (li.offsetTop < ul.scrollTop) ul.scrollTop = li.offsetTop - 6;
    else if (li.offsetTop + li.offsetHeight > ul.scrollTop + ul.clientHeight)
      ul.scrollTop = li.offsetTop + li.offsetHeight - ul.clientHeight + 6;
  }, [open, active, pos]);

  /** Typeahead like a native select: jump to the next option starting with the typed text. */
  const typeahead = (ch: string) => {
    const now = performance.now();
    const t = typed.current;
    t.text = now - t.at > 700 ? ch : t.text + ch;
    t.at = now;
    const text = (o: { label: ReactNode; value: V }) =>
      (typeof o.label === "string" || typeof o.label === "number" ? String(o.label) : o.value).toLocaleLowerCase();
    const q = t.text.toLocaleLowerCase();
    const from = open ? active : cur;
    const n = options.length;
    // a repeated single letter cycles through the matches
    const start = from < 0 ? 0 : q.length === 1 ? from + 1 : from;
    for (let k = 0; k < n; k++) {
      const i = (start + k) % n;
      if (text(options[i]).startsWith(q)) return i;
    }
    return -1;
  };

  const onKey = (e: KeyboardEvent<HTMLButtonElement>) => {
    const n = options.length;
    if (e.key.length === 1 && e.key !== " " && !e.altKey && !e.ctrlKey && !e.metaKey) {
      const i = typeahead(e.key);
      if (i >= 0) {
        if (open) setActive(i);
        else if (options[i].value !== value) onChange(options[i].value);
      }
      return;
    }
    if (!open) {
      if (["ArrowDown", "ArrowUp", "Enter", " "].includes(e.key) || (e.altKey && e.key === "ArrowDown")) { e.preventDefault(); show(); }
      return;
    }
    switch (e.key) {
      case "ArrowDown": e.preventDefault(); setActive((i) => Math.min(n - 1, i + 1)); break;
      case "ArrowUp": e.preventDefault(); if (e.altKey) pick(active); else setActive((i) => Math.max(0, i - 1)); break;
      case "Home": e.preventDefault(); setActive(0); break;
      case "End": e.preventDefault(); setActive(n - 1); break;
      case "PageDown": e.preventDefault(); setActive((i) => Math.min(n - 1, i + 8)); break;
      case "PageUp": e.preventDefault(); setActive((i) => Math.max(0, i - 8)); break;
      case "Enter": case " ": e.preventDefault(); pick(active); break;
      case "Escape": e.preventDefault(); close(); break;
      case "Tab": pick(active); break; // APG: Tab commits the highlighted option and moves on
    }
  };

  return (
    <>
      <button
        ref={btn}
        type="button"
        className={["select", "glass-select", className].filter(Boolean).join(" ")}
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={id}
        aria-activedescendant={open && active >= 0 ? `${id}-${active}` : undefined}
        aria-label={label}
        disabled={disabled}
        onClick={() => (open ? close() : show())}
        onKeyDown={onKey}
      >
        <span className={cur < 0 ? "glass-select__value is-empty" : "glass-select__value"}>
          {cur < 0 ? placeholder : options[cur].label}
        </span>
        <span className="glass-select__chev" aria-hidden="true"><Icon name="chevron" size={14} /></span>
      </button>
      {open && pos &&
        createPortal(
          <ul
            ref={list}
            id={id}
            role="listbox"
            aria-label={label}
            tabIndex={-1}
            className={`glass glass--thick glass-select__menu${pos.up ? " is-up" : ""}`}
            style={{ position: "fixed", left: pos.left, width: pos.width, maxHeight: pos.maxHeight, ...(pos.up ? { bottom: pos.top } : { top: pos.top }) }}
          >
            {options.map((o, i) => (
              <li
                key={o.value}
                id={`${id}-${i}`}
                data-i={i}
                role="option"
                aria-selected={i === cur}
                className={i === active ? "is-active" : undefined}
                onPointerMove={(e) => e.pointerType === "mouse" && setActive(i)}
                onPointerDown={(e) => e.preventDefault() /* keep focus on the trigger */}
                onClick={() => pick(i)}
              >
                <span className="grow">{o.label}</span>
                {i === cur && <Icon name="check" size={16} />}
              </li>
            ))}
          </ul>,
          document.body,
        )}
    </>
  );
}
