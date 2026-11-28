// window.LG from public/liquid-glass/liquid-glass.js (glassyWeb, plain script).
export {};

declare global {
  interface LGToastOptions {
    type?: "info" | "success" | "warning" | "danger";
    title?: string;
    action?: string;
    onAction?: () => void;
    timeout?: number;
  }
  interface Window {
    LG?: {
      init(scope?: Element | Document): void;
      lens(el: Element): void;
      toast(message: string, opts?: LGToastOptions): () => void;
      setTheme(t: "light" | "dark" | "toggle"): void;
      supportsLens?: boolean;
    };
  }
}
