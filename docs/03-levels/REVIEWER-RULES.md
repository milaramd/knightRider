# Rules for level reviewers

You review the 3 options of one level and produce the best merged implementation (one option or a hybrid).

- Read: docs/00-context.md, docs/02-unified/ARCHITECTURE.md, docs/02-unified/LEVEL-BRIEFS.md (your level + reviewer merge criteria), docs/03-levels/AGENT-RULES.md, and the three option docs docs/03-levels/<L>/{A,B,C}.md. Inspect the code in work/<L>-{A,B,C}/ (diff each against /home/claude/rodi/repo with `diff -ru --exclude node_modules --exclude .venv`).
- Re-run each option's tests and grading yourself; do not trust the docs' numbers blindly. Where options can be compared on the same inputs, do it (same test files through each).
- DO NOT modify /home/claude/rodi/repo. Build your merged result in a fresh copy: /home/claude/rodi/work/<L>-REVIEW/ (copy repo with tar/cp excluding node_modules and .venv; symlink web/node_modules from repo if needed).
- Keep shared-file edits (grade.go, server.go, cmd/*/main.go, store.go, schemas, types.ts, client.ts, App.tsx, pyproject.toml, Makefile) minimal and clearly listed — a final integrator will merge all 5 levels into repo/ and must resolve conflicts between levels.
- Produce `cd work/<L>-REVIEW && diff -ruN --exclude node_modules --exclude .venv --exclude dist /home/claude/rodi/repo . > /home/claude/rodi/docs/03-levels/<L>/merged.patch` at the end.
- Green: go build/vet/test, plus tsc/vite build if web touched, plus worker pytest if worker touched.
- Write docs/03-levels/<L>/REVIEW.md: scoring table of the 3 options per merge criterion with MEASURED numbers you reproduced, the decision and why, what was taken from each option, list of files (owned vs shared), remaining work in hours, owner's to-do on the laptop/venue, open risks.
Final message: 10-line summary.
