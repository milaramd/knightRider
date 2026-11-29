// rodi-api: single Go process = REST API + SSE + SPA + blob store + in-process
// job runners. Python inference is a separate stateless HTTP worker.
// Run one instance per database: at start it requeues every job left
// 'running' (it assumes no other process is running them).
//
// Env:
//
//	RODI_ADDR         listen address            (default 127.0.0.1:8080; Tailscale/Caddy terminate TLS)
//	DATABASE_URL      postgres DSN              (default postgres://rodi:rodi@127.0.0.1:5432/rodi?sslmode=disable)
//	RODI_DATA         media root                (default ./data/media)
//	RODI_STATIC       built SPA                 (default ./web/dist)
//	RODI_WORKER_URL   inference worker          (default http://127.0.0.1:8090)
//	RODI_NO_DB=1      run without Postgres (health, SPA, L1 decode only)
//	RODI_GOTENBERG_URL  Gotenberg for report PDFs (fallback: local Chrome/Chromium, RODI_CHROME)
//	RODI_PUBLIC_URL     base URL of the customer link in the QR (e.g. https://x.trycloudflare.com)
//	RODI_DEMO_DIR       serve rodi.report-input.v1 files as /r/demo-<name> (e.g. testdata/l4/inputs; testdata/l4/history shows the wear history)
//	RODI_CALIB_DIR      calibration bench captures (default ./data/calib; /calibracion, /api/v1/calib/*)
//	RODI_LLM_URL        optional OpenAI-compatible endpoint for the guarded rephrase (RODI_LLM_MODEL, RODI_LLM_KEY)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/marcel/rodi-vision/internal/api"
	"github.com/marcel/rodi-vision/internal/calib"
	"github.com/marcel/rodi-vision/internal/events"
	"github.com/marcel/rodi-vision/internal/infer"
	"github.com/marcel/rodi-vision/internal/intake"
	"github.com/marcel/rodi-vision/internal/jobs"
	"github.com/marcel/rodi-vision/internal/media"
	"github.com/marcel/rodi-vision/internal/report"
	"github.com/marcel/rodi-vision/internal/report/explain"
	"github.com/marcel/rodi-vision/internal/store"
	"github.com/marcel/rodi-vision/internal/tread"
	"github.com/marcel/rodi-vision/internal/tyrecode"
)

var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	blobs, err := media.NewFSStore(env("RODI_DATA", "./data/media"))
	if err != nil {
		log.Error("media store", "err", err)
		os.Exit(1)
	}
	srv := &api.Server{
		Blobs:   blobs,
		Broker:  events.NewBroker(),
		Decoder: tyrecode.NewDecoder(),
		// L4: PDF via Gotenberg when RODI_GOTENBERG_URL is set (e.g. http://127.0.0.1:3000),
		// falling back to local headless Chrome/Chromium (RODI_CHROME).
		ReportEngine:   report.NewEngine(),
		ReportRenderer: report.NewRenderer(os.Getenv("RODI_GOTENBERG_URL")),
		ReportPDF:      report.PDFAvailable(os.Getenv("RODI_GOTENBERG_URL")),
		PublicBaseURL:  os.Getenv("RODI_PUBLIC_URL"),
		DemoDir:        os.Getenv("RODI_DEMO_DIR"),
		Rephraser:      explain.RephraserFromEnv(), // nil unless RODI_LLM_URL is set
		StaticDir:      env("RODI_STATIC", "./web/dist"),
		Log:            log,
		Version:        version,
		// Plate OCR on the new-inspection screen: same worker OCR as L2 (hack-26 routing included).
		PlateOCR: infer.New(env("RODI_WORKER_URL", "http://127.0.0.1:8090")),
	}

	// Bench calibration captures: plain files, no DB needed (works with RODI_NO_DB=1 too).
	if cs, err := calib.New(env("RODI_CALIB_DIR", "./data/calib")); err != nil {
		log.Warn("calibration store disabled", "err", err)
	} else {
		srv.Calib = cs
	}

	if os.Getenv("RODI_NO_DB") != "1" {
		pg, err := store.Open(ctx, env("DATABASE_URL", "postgres://rodi:rodi@127.0.0.1:5432/rodi?sslmode=disable"))
		if err != nil {
			log.Error("database (set RODI_NO_DB=1 to run without it)", "err", err)
			os.Exit(1)
		}
		defer pg.Pool.Close()
		if err := pg.Migrate(ctx); err != nil {
			log.Error("migrate", "err", err)
			os.Exit(1)
		}
		q := &jobs.PGQueue{Pool: pg.Pool}
		srv.Store, srv.Queue = pg, q

		// Job runners. Handlers are registered by the level packages as they land
		// (see LEVEL-BRIEFS.md). One runner for GPU-bound kinds => no parallel CUDA.
		// Light = L2/L3 photos, heavy = L5 walk-around video, so a video never delays the tyres.
		srv.Pipeline = newPipeline(log, srv.Decoder)
		light, heavy := srv.JobHandlers()
		// Single-instance assumption: this process is the only job runner, so a
		// job still 'running' at start was interrupted by a crash or restart.
		if n, err := q.RequeueRunning(ctx); err != nil {
			log.Error("requeue running jobs", "err", err)
		} else if n > 0 {
			log.Warn("requeued jobs interrupted by a restart", "n", n)
		}
		cpu := &jobs.Runner{Q: q, Name: "cpu-1", Log: log, Handlers: light, Timeout: 3 * time.Minute}
		gpu := &jobs.Runner{Q: q, Name: "gpu-1", Log: log, Handlers: heavy, Timeout: 10 * time.Minute}
		for _, r := range []*jobs.Runner{cpu, gpu} {
			if len(r.Handlers) > 0 {
				go func(r *jobs.Runner) { _ = r.Run(ctx) }(r)
			}
		}
	}

	hs := &http.Server{
		Addr:              env("RODI_ADDR", "127.0.0.1:8080"),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: SSE streams and large uploads are long-lived.
	}
	go func() {
		<-ctx.Done()
		sctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("rodi-api listening", "addr", hs.Addr, "static", srv.StaticDir, "db", srv.Store != nil)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
}

// newPipeline wires the same level code rodi-grade uses, against the worker at
// RODI_WORKER_URL (and hack-26 when RODI_HACK26_URL is set, see internal/infer).
func newPipeline(log *slog.Logger, dec tyrecode.Decoder) api.Pipeline {
	worker := env("RODI_WORKER_URL", "http://127.0.0.1:8090")
	calPath := env("RODI_L3_CALIB", tread.DefaultCalibPath)
	cal, err := tread.LoadCalibration(calPath)
	if err != nil {
		log.Warn("L3 calibration not loaded: values are uncalibrated", "path", calPath, "err", err)
	}
	return api.Pipeline{
		Sidewall: tyrecode.NewSidewallReader(worker, dec),
		Tread:    tread.NewMeasurer(worker, cal),
		Intake:   intake.NewAnalyzer(worker),
		L5Out:    env("RODI_L5_OUT", "out/l5"),
		UseCloud: os.Getenv("RODI_USE_CLOUD") == "1",
	}
}
