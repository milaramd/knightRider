import type { ReactNode } from "react";

/** Placeholder until the level work package implements the screen. */
export function StubScreen({ title, level, children }: { title: string; level?: string; children?: ReactNode }) {
  return (
    <section className="stub">
      <h2>{title}</h2>
      {level && <p>Implementación: paquete {level} (docs/02-unified/LEVEL-BRIEFS.md)</p>}
      {children}
    </section>
  );
}
