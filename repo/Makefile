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

.PHONY: help dev build grade l2-synth l2-bench test worker db db-down web web-dev api fmt vet clean l3-assets l3-calib l3-sim demo-seed sample-reportes l5-eval l5-yolo-data l5-yolo-train-parts l5-yolo-train-damage demo-backup

help: ## list targets
	@grep -E '^[a-z0-9-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-22s %s\n", $$1, $$2}'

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
	go build -o bin/rodi-l3-calib ./cmd/rodi-l3-calib
	go build -o bin/rodi-l5 ./cmd/rodi-l5
	go build -o bin/rodi-l2bench ./cmd/rodi-l2bench

grade: ## correction script: make grade LEVEL=l3 IN=path OUT=out/l3 [REF_DATE=YYYY-MM-DD]
	go run ./cmd/rodi-grade $(LEVEL) --in $(IN) --out $(OUT) --ref-date $(REF_DATE) --worker $(RODI_WORKER_URL)

l3-assets: ## L3 printable card + stick -> assets/l3/*.svg|pdf (print at 100 %)
	cd worker && uv run python ../tools/l3/make_assets.py --out ../assets/l3

l3-calib: ## L3 bench calibration + bake-off decision: make l3-calib DATA=calib-data  (worker must be running)
	go run ./cmd/rodi-l3-calib --data $(or $(DATA),calib-data) --worker $(RODI_WORKER_URL) --out calib/l3.json

l3-sim: ## L3 synthetic ray-traced evaluation of card/stick (~45 min on 2 CPUs) -> out/l3sim
	cd worker && uv run --extra sim python ../tools/l3/sim/eval.py --exp all --out ../out/l3sim

l2-synth: ## SYNTHETIC L2 set (66 tyres: close-ups, whole wheels, embossed): make l2-synth L2_SYNTH=/tmp/l2-synth
	cd worker && uv run python tools/synth_l2.py --out $(or $(L2_SYNTH),/tmp/l2-synth)

l2-bench: ## L2 accuracy/confident-wrong/s per image + ablations: make l2-bench IN=photos (labels.csv, worker running)
	go run ./cmd/rodi-l2bench run --in $(IN) --out out/l2bench --ref-date $(REF_DATE) --worker $(RODI_WORKER_URL)

grade-l5-samples: ## run L5 on RODI's 5 sample videos (not in the repo)
	go run ./cmd/rodi-grade l5 --in $(INPUT) --out out/l5

# L5. DB insert waits for store.AddDamage; until then the SPA reads out/l5
# through /api/v1/l5/* (open /l5). REPLAY=1 uses testdata/l5/cues (no worker).
# Damage proposals: RODI_L5_PROPOSER=vlm|yolo|vlm,yolo (see internal/intake/analyze.go);
# VLM needs RODI_USE_CLOUD=1 + ANTHROPIC_API_KEY (record with RODI_VLM_RECORD=DIR,
# replay with RODI_VLM_REPLAY=DIR).
demo-seed: ## L5: process the 5 sample videos into out/l5 (+ eval, GT-simulated review sheets)
	$(if $(REPLAY),RODI_REPLAY=1 RODI_REPLAY_DIR=testdata/l5/cues,) go run ./cmd/rodi-grade l5 --in $(INPUT) --out out/l5 --worker $(RODI_WORKER_URL)
	go run ./cmd/rodi-l5 eval --pred out/l5 --gt testdata/l5 > out/l5/_eval.json
	go run ./cmd/rodi-l5 simulate --pred out/l5 --gt testdata/l5 > out/l5/_simulate.json
	for f in out/l5/*.review-sim.json; do go run ./cmd/rodi-l5 sheet --finalize=false $$f > $${f%.review-sim.json}.sheet.html; done
	@echo "open out/l5/*.sheet.html, or run the API and browse /l5"

SAMPLE := testdata/reportes
sample-reportes: ## Reportes: regenerate the invented sample visits (intake + tyre report) in testdata/reportes
	python3 tools/sample_reportes.py --out $(SAMPLE)
	go run ./cmd/rodi-l5 finalize $$(ls $(SAMPLE)/*.json | grep -v '/_' | grep -v '\.report\.json')
	rm -rf $(SAMPLE)/.l4
	RODI_L4_RENDER=0 go run ./cmd/rodi-grade l4 --in $(SAMPLE)/inputs --out $(SAMPLE)/.l4 --ref-date 2026-11-29
	@# rodi-grade exits 0 when single elements fail: refuse to install anything then.
	python3 -c 'import json,sys; n=json.load(open(sys.argv[1]))["failed"]; sys.exit("rodi-grade l4: %d report(s) failed, see %s; nothing installed" % (n, sys.argv[2]) if n else 0)' $(SAMPLE)/.l4/_summary.json $(SAMPLE)/.l4
	set -e; for f in $(SAMPLE)/inputs/*.json; do b=$$(basename $$f .json); mv $(SAMPLE)/.l4/$$b.json $(SAMPLE)/$$b.report.json; done
	rm -rf $(SAMPLE)/.l4
	@echo "browse it: RODI_L5_OUT=$(SAMPLE) make api, then /l5"

l5-eval: ## L5: view/side accuracy vs hand labels + damage recall/precision vs GT
	go run ./cmd/rodi-l5 eval --pred out/l5 --gt testdata/l5

l5-yolo-data: ## L5 YOLO proposer: fetch + remap Carparts-seg into ~/data (CarDD needs the licence form, see docs/03-levels/L5/B.md)
	mkdir -p $(HOME)/data && cd $(HOME)/data && [ -f carparts-seg.zip ] || curl -LO https://github.com/ultralytics/assets/releases/download/v0.0.0/carparts-seg.zip
	cd $(HOME)/data && [ -d carparts-seg ] || (mkdir carparts-seg && cd carparts-seg && unzip -q ../carparts-seg.zip)
	cd worker && uv run --extra gpu python -m train.prepare_carparts --src $(HOME)/data/carparts-seg --dst $(HOME)/data/carparts-types

l5-yolo-train-parts: ## L5 YOLO proposer: YOLO11n-seg on Carparts-seg types (RTX 5070, ~30-45 min est.)
	cd worker && uv run --extra gpu python -m train.train parts --data $(HOME)/data/carparts-types/carparts-types.yaml

l5-yolo-train-damage: ## L5 YOLO proposer: YOLO11s-seg on CarDD (needs ~/data/cardd-yolo + licence, ~1-2 h est.)
	cd worker && uv run --extra gpu python -m train.train damage --data $(HOME)/data/cardd-yolo/cardd.yaml

# Demo backup video (README "Vídeo de respaldo de la demo"). Throwaway stack: fresh SPA build,
# rodi-api on DEMO_PORT (8196) with a scratch DB (DEMO_DB=rodi_demo in DEMO_PG_CONTAINER=deploy-db-1,
# dropped at the end), data under a temp dir. Reads (never starts) DEMO_WORKER_URL (default :8091)
# and DEMO_HACK26_URL (default :8000, damage boxes; "" = none). DEMO_VIDEO = walk-around
# (RODI data, by path only). Output under DEMO_OUT (data/demo, git-ignored). DEMO_PY = a Python with
# Pillow + OpenCV (e.g. worker/.venv/bin/python). DEMO_PACE / DEMO_FAST / DEMO_HEADED: see tools/demo/record.mjs.
demo-backup: ## record the demo backup video + screenshots into data/demo (see README)
	tools/demo/run.sh

test: ## Go tests + vet + TS typecheck (+ worker tests if venv exists)
	go vet ./...
	go test ./...
	cd web && npx tsc --noEmit
	@if [ -d worker/.venv ]; then cd worker && uv run pytest -q; fi

fmt: ## gofmt
	gofmt -w .

clean:
	rm -rf bin out web/dist
