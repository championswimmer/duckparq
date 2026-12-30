package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/demo"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/server"
	"github.com/championswimmer/duckparq/internal/settings"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

const demoGenerationBuildTimeout = 2 * time.Minute

type demoGeneration struct {
	dir       string
	handler   http.Handler
	authStore *auth.SQLiteStore
	engine    *storage.DuckLakeEngine
	buffer    *ingest.Buffer
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	inflight  sync.WaitGroup
}

func (g *demoGeneration) Close() error {
	if g == nil {
		return nil
	}
	g.inflight.Wait()
	if g.bgCancel != nil {
		g.bgCancel()
	}
	g.bgWG.Wait()

	var errs []error
	if g.engine != nil {
		if err := g.engine.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if g.authStore != nil {
		if err := g.authStore.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if g.dir != "" {
		if err := os.RemoveAll(g.dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type swappableDemoHandler struct {
	mu      sync.RWMutex
	current *demoGeneration
}

func newSwappableDemoHandler(initial *demoGeneration) *swappableDemoHandler {
	return &swappableDemoHandler{current: initial}
}

func (h *swappableDemoHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	gen := h.current
	if gen != nil {
		gen.inflight.Add(1)
	}
	h.mu.RUnlock()

	if gen == nil {
		http.Error(w, "demo generation unavailable", http.StatusServiceUnavailable)
		return
	}
	defer gen.inflight.Done()
	gen.handler.ServeHTTP(w, r)
}

func (h *swappableDemoHandler) Swap(next *demoGeneration) *demoGeneration {
	h.mu.Lock()
	prev := h.current
	h.current = next
	h.mu.Unlock()
	return prev
}

func (h *swappableDemoHandler) Current() *demoGeneration {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.current
}

func newDemoGeneration(
	ctx context.Context,
	cfg config.Config,
	genDir string,
	seedOpts demo.SeedOptions,
) (*demoGeneration, demo.SeedReport, error) {
	// Defense in depth: demo mode never reads or writes S3.
	cfg.S3 = config.S3Config{}

	if err := os.MkdirAll(genDir, 0o755); err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("create demo generation dir: %w", err)
	}

	cleanupDir := true
	defer func() {
		if cleanupDir {
			_ = os.RemoveAll(genDir)
		}
	}()

	authDBPath := filepath.Join(genDir, "duckparq_auth.db")
	catalogPath := filepath.Join(genDir, "catalog.ducklake")
	dataPath := filepath.Join(genDir, "ducklake_data")

	authStore, err := auth.NewSQLiteStore(authDBPath)
	if err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("open demo auth store: %w", err)
	}
	closeAuth := true
	defer func() {
		if closeAuth {
			_ = authStore.Close()
		}
	}()

	settingsStore, err := settings.NewStore(ctx, authStore.DB())
	if err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("initialize demo settings: %w", err)
	}
	runtimeSettings := settingsStore.Get()

	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath:           catalogPath,
		DataPath:              dataPath,
		ExtensionDir:          cfg.DuckDBExtensionDir,
		Retention:             runtimeSettings.Retention,
		MaxConcurrentReads:    cfg.DuckDBReadConcurrency,
		CompactionMinFiles:    runtimeSettings.CompactionMinFiles,
		CompactionMaxFileSize: runtimeSettings.CompactionMaxFileSize,
		CompactionMaxFiles:    runtimeSettings.CompactionMaxFiles,
		DuckDBMemoryLimit:     runtimeSettings.DuckDBMemoryLimit,
		DuckDBThreads:         runtimeSettings.DuckDBThreads,
		DuckDBMaxTempSize:     runtimeSettings.DuckDBMaxTempSize,
	})
	if err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("open demo ducklake engine: %w", err)
	}
	closeEngine := true
	defer func() {
		if closeEngine {
			_ = engine.Close()
		}
	}()

	authService := auth.NewService(authStore, runtimeSettings.SessionTTL)
	registry, err := tags.NewRegistry(authStore.DB())
	if err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("initialize demo tag registry: %w", err)
	}
	dashboardStore, err := dashboards.NewStore(authStore.DB(), registry)
	if err != nil {
		return nil, demo.SeedReport{}, fmt.Errorf("initialize demo dashboards: %w", err)
	}

	if strings.TrimSpace(seedOpts.AdminPassword) == "" {
		seedOpts.AdminPassword = cfg.AdminPassword
	}
	report, err := demo.Seed(ctx, demo.SeedTargets{
		Auth:       authService,
		Tags:       registry,
		Dashboards: dashboardStore,
		Engine:     engine,
	}, seedOpts)
	if err != nil {
		return nil, demo.SeedReport{}, err
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	buffer := ingest.NewBufferWithMaxRecords(
		runtimeSettings.FlushMaxBatch,
		runtimeSettings.BufferMaxRecords,
		runtimeSettings.FlushInterval,
		engine,
	)

	gen := &demoGeneration{
		dir:       genDir,
		authStore: authStore,
		engine:    engine,
		buffer:    buffer,
		bgCancel:  bgCancel,
	}

	gen.bgWG.Add(1)
	go func() {
		defer gen.bgWG.Done()
		if err := buffer.Start(bgCtx); err != nil {
			log.Printf("demo ingest buffer stopped with error: %v", err)
		}
	}()

	settingsStore.Subscribe(func(next settings.Settings) {
		buffer.SetFlushInterval(next.FlushInterval)
		buffer.SetLimits(next.FlushMaxBatch, next.BufferMaxRecords)
		engine.SetRetention(next.Retention)
		engine.SetCompactionLimits(next.CompactionMinFiles, next.CompactionMaxFileSize, next.CompactionMaxFiles)
		resourceCtx, cancel := context.WithTimeout(context.Background(), storage.QueryTimeout)
		if err := engine.SetDuckDBResourceLimits(resourceCtx, next.DuckDBMemoryLimit, next.DuckDBThreads, next.DuckDBMaxTempSize); err != nil {
			log.Printf("failed to apply demo DuckDB resource settings; current limits were restored: %v", err)
		}
		cancel()
		authService.SetSessionTTL(next.SessionTTL)
	})

	otlpHandler := ingest.NewOTLPHandler(buffer)
	ddHandler := ingest.NewDatadogHandler(buffer)
	queryAPI := query.NewAPI(engine, false, registry)
	queryAPI.SetIngestStats(buffer)
	queryAPI.SetPoolStats("metadata", authStore)
	queryAPI.SetPoolStats("duckdb", engine)
	queryAPI.SetStorageDiagnostics(engine)
	authHandler := auth.NewHandler(authService)

	gen.handler = server.NewHandlerWithOptions(otlpHandler, queryAPI, authHandler, server.Options{
		Dashboards:         dashboardStore,
		Settings:           settingsStore,
		StaticDir:          cfg.StaticDir,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
		Datadog:            ddHandler,
	})

	closeEngine = false
	closeAuth = false
	cleanupDir = false
	return gen, report, nil
}

func runSeedDemo(ctx context.Context, cfg config.Config, window time.Duration) error {
	// Never touch S3 when seeding local demo data.
	cfg.S3 = config.S3Config{}

	if err := demo.WipeLocalData(cfg.AuthDBPath, cfg.DuckLakeCatalogPath, cfg.DuckLakeDataPath); err != nil {
		return err
	}

	authStore, err := auth.NewSQLiteStore(cfg.AuthDBPath)
	if err != nil {
		return fmt.Errorf("open auth store (%s): %w", cfg.AuthDBPath, err)
	}
	defer func() {
		if err := authStore.Close(); err != nil {
			log.Printf("error closing auth store: %v", err)
		}
	}()

	settingsStore, err := settings.NewStore(ctx, authStore.DB())
	if err != nil {
		return fmt.Errorf("initialize settings: %w", err)
	}
	runtimeSettings := settingsStore.Get()

	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath:           cfg.DuckLakeCatalogPath,
		DataPath:              cfg.DuckLakeDataPath,
		ExtensionDir:          cfg.DuckDBExtensionDir,
		Retention:             runtimeSettings.Retention,
		MaxConcurrentReads:    cfg.DuckDBReadConcurrency,
		CompactionMinFiles:    runtimeSettings.CompactionMinFiles,
		CompactionMaxFileSize: runtimeSettings.CompactionMaxFileSize,
		CompactionMaxFiles:    runtimeSettings.CompactionMaxFiles,
		DuckDBMemoryLimit:     runtimeSettings.DuckDBMemoryLimit,
		DuckDBThreads:         runtimeSettings.DuckDBThreads,
		DuckDBMaxTempSize:     runtimeSettings.DuckDBMaxTempSize,
	})
	if err != nil {
		return fmt.Errorf("initialize ducklake engine (%s): %w", cfg.DuckLakeCatalogPath, err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			log.Printf("error closing storage engine: %v", err)
		}
	}()

	authService := auth.NewService(authStore, runtimeSettings.SessionTTL)
	registry, err := tags.NewRegistry(authStore.DB())
	if err != nil {
		return fmt.Errorf("initialize service tags: %w", err)
	}
	dashboardStore, err := dashboards.NewStore(authStore.DB(), registry)
	if err != nil {
		return fmt.Errorf("initialize dashboards: %w", err)
	}

	report, err := demo.Seed(ctx, demo.SeedTargets{
		Auth:       authService,
		Tags:       registry,
		Dashboards: dashboardStore,
		Engine:     engine,
	}, demo.SeedOptions{
		Window:        window,
		AdminPassword: cfg.AdminPassword,
	})
	if err != nil {
		return err
	}

	log.Printf(
		"demo seed complete (auth_db=%s, catalog=%s, data_path=%s, services=%d, dashboards=%d, widgets=%d, metrics=%d, spans=%d, logs=%d, elapsed=%s)",
		cfg.AuthDBPath, cfg.DuckLakeCatalogPath, cfg.DuckLakeDataPath,
		report.Services, report.Dashboards, report.Widgets,
		report.Metrics, report.Spans, report.Logs, report.Elapsed,
	)
	return nil
}

func runDemoServer(ctx context.Context, cfg config.Config, window, reseedInterval time.Duration) error {
	// Never touch S3 in demo mode regardless of stray environment variables.
	cfg.S3 = config.S3Config{}
	if reseedInterval <= 0 {
		reseedInterval = demo.DefaultReseedInterval
	}

	baseDir := filepath.Dir(cfg.DuckLakeCatalogPath)
	if cfg.DuckLakeCatalogPath == "" || cfg.DuckLakeCatalogPath == ":memory:" || strings.HasPrefix(cfg.DuckLakeCatalogPath, ":memory:?") {
		tmpDir, err := os.MkdirTemp("", "duckparq-demo-base-*")
		if err != nil {
			return fmt.Errorf("create temp demo base dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		baseDir = tmpDir
	}

	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return fmt.Errorf("create demo base dir %s: %w", baseDir, err)
	}
	cleanupStaleDemoGenerations(baseDir)

	var genSeq atomic.Uint64
	nextGenDir := func() string {
		id := genSeq.Add(1)
		return filepath.Join(baseDir, fmt.Sprintf("demo-gen-%d-%d", time.Now().UTC().UnixNano(), id))
	}

	initCtx, initCancel := context.WithTimeout(ctx, demoGenerationBuildTimeout)
	initialGen, report, err := newDemoGeneration(initCtx, cfg, nextGenDir(), demo.SeedOptions{
		Window:        window,
		AdminPassword: cfg.AdminPassword,
	})
	initCancel()
	if err != nil {
		return fmt.Errorf("seed initial demo generation: %w", err)
	}
	log.Printf(
		"demo mode initial seed ready (dir=%s, services=%d, dashboards=%d, widgets=%d, metrics=%d, spans=%d, logs=%d, elapsed=%s)",
		initialGen.dir, report.Services, report.Dashboards, report.Widgets,
		report.Metrics, report.Spans, report.Logs, report.Elapsed,
	)

	swapHandler := newSwappableDemoHandler(initialGen)
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           swapHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	reseedCtx, reseedCancel := context.WithCancel(context.Background())
	var reseedWG sync.WaitGroup
	reseedWG.Add(1)
	go func() {
		defer reseedWG.Done()
		nextAt := demo.NextReseedTime(time.Now(), reseedInterval)
		log.Printf("demo reseed cron scheduled (interval=%s, next_run=%s)", reseedInterval, nextAt.Format(time.RFC3339))
		timer := time.NewTimer(time.Until(nextAt))
		defer timer.Stop()

		for {
			select {
			case <-reseedCtx.Done():
				return
			case <-timer.C:
				buildCtx, buildCancel := context.WithTimeout(reseedCtx, demoGenerationBuildTimeout)
				nextGen, nextReport, err := newDemoGeneration(buildCtx, cfg, nextGenDir(), demo.SeedOptions{
					Window:        window,
					AdminPassword: cfg.AdminPassword,
				})
				buildCancel()
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						log.Printf("demo reseed failed (keeping active generation): %v", err)
					}
				} else {
					prev := swapHandler.Swap(nextGen)
					if err := prev.Close(); err != nil {
						log.Printf("demo previous generation cleanup error: %v", err)
					}
					log.Printf(
						"demo reseed completed (dir=%s, services=%d, dashboards=%d, widgets=%d, metrics=%d, spans=%d, logs=%d, elapsed=%s)",
						nextGen.dir, nextReport.Services, nextReport.Dashboards, nextReport.Widgets,
						nextReport.Metrics, nextReport.Spans, nextReport.Logs, nextReport.Elapsed,
					)
				}
				nextAt = demo.NextReseedTime(time.Now(), reseedInterval)
				timer.Reset(time.Until(nextAt))
			}
		}
	}()

	srvErrCh := make(chan error, 1)
	go func() {
		log.Printf(
			"duckparq demo listening on %s (s3_configured=false, local_disk_only=true, reseed_interval=%s)",
			cfg.HTTPAddr, reseedInterval,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErrCh <- err
		}
		close(srvErrCh)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Println("shutting down duckparq demo...")
	case err := <-srvErrCh:
		if err != nil {
			serveErr = fmt.Errorf("demo http server error: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("demo http shutdown error: %v", err)
	}
	cancel()

	reseedCancel()
	reseedWG.Wait()

	if active := swapHandler.Current(); active != nil {
		if err := active.Close(); err != nil {
			log.Printf("error closing active demo generation: %v", err)
		}
	}
	return serveErr
}

func cleanupStaleDemoGenerations(baseDir string) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("warning: unable to inspect %s for stale demo dirs: %v", baseDir, err)
		}
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "demo-gen-") {
			stalePath := filepath.Join(baseDir, entry.Name())
			if err := os.RemoveAll(stalePath); err != nil {
				log.Printf("warning: failed removing stale demo generation %s: %v", stalePath, err)
			}
		}
	}
}
