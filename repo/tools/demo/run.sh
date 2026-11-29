#!/usr/bin/env bash
# Records the demo backup video against a throwaway stack (see README "Vídeo de respaldo de la demo").
# Starts: a fresh SPA build, rodi-api on DEMO_PORT with a scratch database, data dirs under a temp dir.
# Uses (read-only, never started here): the inference worker and optionally the hack-26 backend.
# Stops the API and drops the scratch database on exit, whatever happens.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)

: "${DEMO_PORT:=8196}"
: "${DEMO_DB:=rodi_demo}"
: "${DEMO_PG_CONTAINER:=deploy-db-1}"
: "${DEMO_PG:=postgres://rodi:rodi@127.0.0.1:5432}"
: "${DEMO_OUT:=$repo/data/demo}"
# RODI's sample walk-arounds live next to the main checkout (also from a git worktree).
main=$(cd "$(git -C "$repo" rev-parse --path-format=absolute --git-common-dir)/.." && pwd)
: "${DEMO_VIDEO:=$main/_input/videos-360/elisenda.mp4}"
# Python with Pillow + OpenCV for the synthetic stills (the worker venv has both).
if [ -z "${DEMO_PY:-}" ]; then [ -x "$repo/worker/.venv/bin/python" ] && DEMO_PY="$repo/worker/.venv/bin/python" || DEMO_PY=python3; fi
: "${DEMO_WORKER_URL:=http://127.0.0.1:8091}"     # inference worker (read-only use)
: "${DEMO_HACK26_URL:=http://127.0.0.1:8000}"     # hack-26 backend for damage boxes ("" = none)
: "${DEMO_PROPOSER:=yolo}"
export DEMO_OUT DEMO_VIDEO DEMO_URL="http://127.0.0.1:$DEMO_PORT"

case "$DEMO_OUT" in "$repo"/data/*|/tmp/*) ;; *) echo "DEMO_OUT must be under $repo/data/ (git-ignored) or /tmp" >&2; exit 2;; esac
[ -f "$DEMO_VIDEO" ] || { echo "DEMO_VIDEO not found: $DEMO_VIDEO" >&2; exit 2; }
curl -fsS -m 5 "$DEMO_WORKER_URL/health" >/dev/null || { echo "worker not answering at $DEMO_WORKER_URL" >&2; exit 2; }
if [ -n "$DEMO_HACK26_URL" ] && ! curl -sS -m 5 -o /dev/null "$DEMO_HACK26_URL/"; then
  echo "hack-26 backend not answering at $DEMO_HACK26_URL: damage boxes from our worker only" >&2
  DEMO_HACK26_URL=""
fi
if curl -fsS -m 2 "$DEMO_URL/api/v1/inspections" >/dev/null 2>&1; then echo "port $DEMO_PORT is busy" >&2; exit 2; fi

tmp=$(mktemp -d /tmp/rodi-demo.XXXXXX)
psql_() { docker exec "$DEMO_PG_CONTAINER" psql -U rodi -d rodi -v ON_ERROR_STOP=1 -qc "$1"; }
api_pid=""
cleanup() {
  [ -n "$api_pid" ] && kill "$api_pid" 2>/dev/null && wait "$api_pid" 2>/dev/null || true
  psql_ "drop database if exists $DEMO_DB with (force)" || true
  rm -rf "$tmp"
}
trap cleanup EXIT INT TERM

echo "== media (synthetic) -> $DEMO_OUT/media"
mkdir -p "$DEMO_OUT/media"
"$DEMO_PY" "$here/make_media.py" --out "$DEMO_OUT/media"
[ -f "$DEMO_OUT/media/sidewall/syn-0001-easy/size.jpg" ] ||
  "$DEMO_PY" "$repo/worker/tools/synth_sidewall.py" --out "$DEMO_OUT/media/sidewall" --n 3 --seed 11 --difficulties easy --quality 92

echo "== build SPA + API"
(cd "$repo/web" && npm ci --silent && npm run build --silent >/dev/null)
(cd "$repo" && go build -o "$tmp/rodi-api" ./cmd/rodi-api)
(cd "$here" && npm ci --silent && npx playwright install chromium >/dev/null)
chrome=$(cd "$here" && node -e 'console.log(require("playwright").chromium.executablePath())')

echo "== scratch DB $DEMO_DB + API on :$DEMO_PORT (logs: $DEMO_OUT/api.log)"
psql_ "drop database if exists $DEMO_DB with (force)"
psql_ "create database $DEMO_DB"
mkdir -p "$tmp/media" "$tmp/l5" "$tmp/calib"
RODI_ADDR="127.0.0.1:$DEMO_PORT" \
DATABASE_URL="$DEMO_PG/$DEMO_DB?sslmode=disable" \
RODI_DATA="$tmp/media" RODI_L5_OUT="$tmp/l5" RODI_CALIB_DIR="$tmp/calib" \
RODI_STATIC="$repo/web/dist" RODI_PUBLIC_URL="$DEMO_URL" RODI_CHROME="${RODI_CHROME:-$chrome}" \
RODI_WORKER_URL="$DEMO_WORKER_URL" RODI_L5_PROPOSER="$DEMO_PROPOSER" \
RODI_HACK26_URL="$DEMO_HACK26_URL" RODI_HACK26_CAPS=damage \
  "$tmp/rodi-api" >"$DEMO_OUT/api.log" 2>&1 &
api_pid=$!
for _ in $(seq 50); do curl -fsS -m 1 "$DEMO_URL/" >/dev/null 2>&1 && break; sleep 0.2; done

echo "== recording"
(cd "$here" && node record.mjs)
