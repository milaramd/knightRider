import { describe, expect, it } from "vitest";
import type { UnfinishedInspection } from "./api/types";
import { patchDraft, removeDraft } from "./drafts";
import { resumePath } from "./screens/UnfinishedInspections";

const row = (id: string, extra: Partial<UnfinishedInspection> = {}): UnfinishedInspection => ({
  id, plate: "1234 ABC", status: "CAPTURING", created_by: null, started_at: "", media_count: 0, has_walkaround: false, ...extra,
});

describe("resumePath", () => {
  it("a check-out resumes in its own flow, never at a check-in page", () => {
    expect(resumePath(row("co", { kind: "CHECKOUT" }))).toBe("/i/co/vuelta");
    expect(resumePath(row("co", { kind: "CHECKOUT", has_walkaround: true }))).toBe("/i/co/comparar");
    patchDraft("co", { path: "/i/co/entregar", step: 6 });
    expect(resumePath(row("co", { kind: "CHECKOUT" }))).toBe("/i/co/vuelta");
    patchDraft("co", { path: "/i/co/revision", step: 5 });
    expect(resumePath(row("co", { kind: "CHECKOUT", has_walkaround: true }))).toBe("/i/co/revision");
    removeDraft("co");
  });

  it("a check-in resumes as before", () => {
    expect(resumePath(row("ci"))).toBe("/i/ci/ruedas");
    expect(resumePath(row("ci", { has_walkaround: true }))).toBe("/i/ci/revision");
    patchDraft("ci", { path: "/i/ci/rueda/FL/banda", step: 3 });
    expect(resumePath(row("ci"))).toBe("/i/ci/rueda/FL/banda");
    removeDraft("ci");
  });
});
