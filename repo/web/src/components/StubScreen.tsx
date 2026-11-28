import type { ReactNode } from "react";

/** Placeholder until the level work package implements the screen. */
export function StubScreen({ title, level, children }: { title: string; level?: string; children?: ReactNode }) {
  return (
    <section className="glass card stub">
      <div className="page-head">
        {level && <span className="eyebrow">Paquete {level}</span>}
        <h2>{title}</h2>
      </div>
      {children}
    </section>
  );
}
