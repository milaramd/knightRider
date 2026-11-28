# Rodi Vision — common tasks.  `make help`
SHELL := /bin/bash
INPUT ?= ../_input/videos-360
LEVEL ?= l1
IN    ?= testdata/l1/codes.txt
OUT   ?= out/$(LEVEL)
REF_DATE ?= $(shell date +%F)
export DATABASE_URL ?= postgres://rodi:rodi@127.0.0.1:5432/rodi?sslmode=disable
export RODI_WORKER_URL ?= http://127.0.0.1:8090
COMPOSE := docker compose -f deploy/docker-compose.yml

.PHONY: help dev build grade test worker db db-down web web-dev api fmt vet clean

help: ## list targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

db: ## start Postgres 17 (docker compose)
	$(COMPOSE) up -d --wait db

db-down: ## stop containers
	$(COMPOSE) down

api: ## run rodi-api (Go) on :8080
	go run ./cmd/rodi-api

web-dev: ## vite dev server on :5173 (proxies /api to :8080)
	cd web && npm run dev

dev: db ## Postgres + API + vite (Ctrl-C stops both)
	@trap 'kill 0' INT TERM EXIT; \
	go run ./cmd/rodi-api & \
	(cd web && npm run dev) & \
	wait

worker: ## inference worker on :8090 (add EXTRAS="--extra ocr --extra gpu")
	cd worker && uv sync $(EXTRAS) && uv run uvicorn rodi_worker.main:app --host 127.0.0.1 --port 8090

web: ## build the SPA into web/dist
	cd web && npm ci && npm run build

build: web ## build SPA + Go binaries into bin/
	mkdir -p bin
	go build -o bin/rodi-api ./cmd/rodi-api
	go build -o bin/rodi-grade ./cmd/rodi-grade

grade: ## correction script: make grade LEVEL=l3 IN=path OUT=out/l3 [REF_DATE=YYYY-MM-DD]
	go run ./cmd/rodi-grade $(LEVEL) --in $(IN) --out $(OUT) --ref-date $(REF_DATE) --worker $(RODI_WORKER_URL)

grade-l5-samples: ## run L5 on RODI's 5 sample videos (not in the repo)
	go run ./cmd/rodi-grade l5 --in $(INPUT) --out out/l5

test: ## Go tests + vet + TS typecheck (+ worker tests if venv exists)
	go vet ./...
	go test ./...
	cd web && npx tsc --noEmit
	@if [ -d worker/.venv ]; then cd worker && uv run pytest -q; fi

fmt: ## gofmt
	gofmt -w .

clean:
	rm -rf bin out web/dist
