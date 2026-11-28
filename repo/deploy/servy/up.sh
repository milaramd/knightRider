#!/usr/bin/env bash
# Build and (re)start Rodi Vision on servy with plain docker (no compose plugin there).
# Run from repo/:  deploy/servy/up.sh
# Optional secrets (ANTHROPIC_API_KEY, RODI_USE_CLOUD=1, ...) go in ~/rodiride/env.
set -euo pipefail
cd "$(dirname "$0")/../.."
NET=rodi
BIND=${BIND:-192.168.1.78}      # servy LAN IP: Traefik (k3s) proxies here, see ingress.yaml
PUBLIC_URL=${RODI_PUBLIC_URL:-https://rodiride.sofreg.it}
ENVFILE=${ENVFILE:-$HOME/rodiride/env}; touch "$ENVFILE"

docker build -f deploy/servy/Dockerfile.api    -t rodi-api:latest .
docker build -f deploy/servy/Dockerfile.worker -t rodi-worker:latest .

docker network inspect $NET >/dev/null 2>&1 || docker network create $NET
run() { local n=$1; shift; docker rm -f "$n" >/dev/null 2>&1 || true; docker run -d --name "$n" --network $NET --restart unless-stopped "$@"; }

run rodi-db -v rodi-pgdata:/var/lib/postgresql/data \
  -e POSTGRES_USER=rodi -e POSTGRES_PASSWORD=rodi -e POSTGRES_DB=rodi postgres:17
run rodi-gotenberg gotenberg/gotenberg:8
run rodi-worker --env-file "$ENVFILE" rodi-worker:latest
until docker exec rodi-db pg_isready -U rodi -d rodi >/dev/null 2>&1; do sleep 1; done
run rodi-api --env-file "$ENVFILE" -p "$BIND:18080:8080" -v rodi-media:/data \
  -e DATABASE_URL='postgres://rodi:rodi@rodi-db:5432/rodi?sslmode=disable' \
  -e RODI_WORKER_URL=http://rodi-worker:8090 \
  -e RODI_GOTENBERG_URL=http://rodi-gotenberg:3000 \
  -e RODI_PUBLIC_URL="$PUBLIC_URL" \
  rodi-api:latest
docker ps --filter name=rodi- --format '{{.Names}}\t{{.Status}}\t{{.Ports}}'
