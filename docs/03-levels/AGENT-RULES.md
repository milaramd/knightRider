# Rules for level scaffolding agents

Environment facts (this build box, NOT the owner's laptop):
- 2 CPUs, no GPU. Network: package registries (PyPI, npm, Go proxy) and GitHub only; other sites usually blocked. Assume no AI API keys.
- Go, Node 22, Python 3 + uv available. ffmpeg available.

Workspace:
- The canonical repo is /home/claude/rodi/repo — DO NOT MODIFY IT.
- Make your private copy:  rsync -a --exclude node_modules --exclude .venv /home/claude/rodi/repo/ /home/claude/rodi/work/<LEVEL>-<OPTION>/
  If you need web deps:  ln -s /home/claude/rodi/repo/web/node_modules /home/claude/rodi/work/<LEVEL>-<OPTION>/web/node_modules
  For the Python worker: create your own venv inside your copy with `uv sync` (uv's cache is shared, it is cheap).
- Only touch the paths your level owns (see LEVEL-BRIEFS "repo paths"). If you must change a shared file (schema, Makefile, routes, client.go, pyproject), keep the change minimal and list it explicitly in your doc under "Shared-file changes".

Deliverables:
1. Working code in your copy, `go build ./... && go vet ./... && go test ./...` green.
2. /home/claude/rodi/docs/03-levels/<LEVEL>/<OPTION>.md with: approach, capture protocol (receptionist steps), algorithm, files changed (list), how to run, MEASURED results on whatever data exists here (label estimates as estimates; say what could NOT be measured here and why — e.g. no real tyre photos with gauge readings, no GPU, no API key), failure modes, effort remaining in hours, and what the owner must do on the laptop to finish it.
3. Keep scope to a solid scaffold: real interfaces, real core logic where it is pure (parsing, geometry, rules), stubs with clear TODOs where a model/data is missing. No fake numbers.
Final message: 8-line summary incl. measured numbers and the list of files changed.
