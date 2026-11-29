---
name: new-branch
description: Build a feature end to end on a new branch — implement, Fable agent reviews, Opus agent fixes, open a PR. Use for "/new-branch <what I want>".
argument-hint: <the feature, in plain words>
disable-model-invocation: true
---

# /new-branch

Feature request: **$ARGUMENTS**

Take this request from nothing to an open pull request, without stopping to check in. Ask only if the request is empty or so ambiguous that two readings would produce different products; otherwise pick the sensible reading and note the assumption in the PR.

## 1. Branch

Work in a fresh worktree so the user's checkout and other sessions stay untouched: call `EnterWorktree` with a short kebab-case name for the feature (2–4 words, e.g. `home-button-black`). It branches from `origin/main`. If the session is already inside `.claude/worktrees/`, stay there and use that branch.

## 2. Build

Read the code the feature touches before changing it, then implement the whole request.

- Small change (one area, a handful of files): do it yourself.
- Large change: split it into pieces that touch **disjoint files**, and launch one agent per piece in a single message so they run in parallel. Use as many as the work genuinely divides into. Each agent knows only its brief, so give it the goal, the files it owns, the interfaces it must match with the other pieces, and the project rules below that apply. Agree shared types or API shapes yourself before fanning out, and integrate the results yourself afterwards.

Project rules that most often matter (the full set is in `CLAUDE.md`):

- UI follows the Liquid Glass design language in `docs/02-unified/DESIGN-GLASS.md`: dark theme, 44px touch targets. Overrides go in `repo/web/src/theme/rodi-glass.css`; never edit `repo/web/public/liquid-glass/`.
- The receptionist must finish a vehicle in under 3 minutes with no training, so don't add steps or prompts to the capture flow without need.
- RODI data never enters git (`data/`, `_input/`, videos).
- A new external service or AI API must be listed in `repo/README.md`.

Add or update tests where the change has logic worth testing.

## 3. Verify

Run `make -C repo test` (Go vet and tests, web typecheck and tests, worker tests when its venv exists). For UI changes also run `npm run build` in `repo/web`. Fix what fails. If a failure already exists on `origin/main` and is unrelated, leave it and say so in the PR.

Commit the work with a short imperative subject.

## 4. Review

Launch one review agent with `model: "fable"` and a fresh context (not a fork), so its read isn't anchored on yours. Give it the worktree path, the original request quoted verbatim, and the command `git diff origin/main...HEAD`. Ask it to report, most severe first: bugs, parts of the request that are missing or misread, broken `CLAUDE.md` or `DESIGN-GLASS.md` rules, and regressions in neighbouring behaviour — each with file, line and a concrete failure scenario. Don't tell it what you think of the change.

The Fable agent only reviews; it changes nothing. Check each finding against the code and drop the ones that are wrong or out of scope, keeping a one-line reason for any a reader might wonder about.

Hand the real findings to one agent with `model: "opus"` to fix; don't fix them yourself. Give it the worktree path, the original request, and each finding with its file, line and failure scenario. Ask it to fix exactly those, rerun step 3, commit, and report what it changed and anything it could not fix. If there are no real findings, skip this agent.

## 5. Pull request

Push the branch and open the PR with `gh pr create --base main`. Never push to `main`, and never merge.

Keep both parts brief:

- **Title**: under 60 characters, imperative, says what changes for the user. `Make the home page button black`, not `Update Home.tsx styles`.
- **Description**: at most about eight lines.
  - `## What` — one to three bullets on the behaviour that changed.
  - `## Checks` — what was run and its result, plus anything not verified (for example "not tried on a phone").
  - `## Notes` — only if there is an assumption, a skipped review finding, or an open question the user must decide.

No file-by-file changelog and no account of how the work was done; the diff shows that.

## 6. Report

Finish with the PR link, one sentence on what was built, and anything the user still has to decide or test by hand.
