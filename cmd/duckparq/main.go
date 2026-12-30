package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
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

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /api/v1/health endpoint and exit")
	installExtensions := flag.Bool("install-extensions", false, "install and verify DuckDB extensions (httpfs, ducklake) and exit")
	demoFlag := flag.Bool("demo", false, "run server in self-contained local-disk demo mode with hourly reseed")
	seedDemoFlag := flag.Bool("seed-demo", false, "wipe and seed local SQLite and DuckLake demo data, then exit")
	demoHours := flag.Int("demo-hours", int(demo.DefaultWindow/time.Hour), "hours of simulated telemetry to seed in demo mode (1..168)")
	demoReseedInterval := flag.Duration("demo-reseed-interval", demo.DefaultReseedInterval, "reseed cadence in demo mode")
	flag.Parse()

	cfg := config.LoadFromEnv()
	if *installExtensions {
		if err := storage.InstallDuckDBExtensions(context.Background(), cfg.DuckDBExtensionDir); err != nil {
			log.Fatalf("install duckdb extensions failed: %v", err)
		}
		return
	}
	if *healthcheck {
		if err := runHealthcheck(cfg.HTTPAddr); err != nil {
			log.Printf("healthcheck failed: %v", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *seedDemoFlag || *demoFlag || cfg.DemoMode {
		hours := *demoHours
		if hours < 1 || hours > 168 {
			log.Fatalf("invalid -demo-hours=%d (must be between 1 and 168)", hours)
		}
		window := time.Duration(hours) * time.Hour
		if *seedDemoFlag {
			if err := runSeedDemo(ctx, cfg, window); err != nil {
				log.Fatalf("seed demo failed: %v", err)
			}
			return
		}
		if err := runDemoServer(ctx, cfg, window, *demoReseedInterval); err != nil {
			log.Fatalf("demo server failed: %v", err)
		}
		return
	}

	authStore, err := auth.NewSQLiteStore(cfg.AuthDBPath)
	if err != nil {
		log.Fatalf("error initializing auth store (%s): %v", cfg.AuthDBPath, err)
	}
	defer func() {
		if err := authStore.Close(); err != nil {
			log.Printf("error closing auth store: %v", err)
		}
	}()
	settingsStore, err := settings.NewStore(ctx, authStore.DB())
	if err != nil {
		log.Fatalf("error initializing settings: %v", err)
	}
	runtime := settingsStore.Get()

	var (
		s3Enabled   bool
		backupStore storage.ObjectStore
	)
	if err := storage.ValidateS3Config(cfg.S3); err != nil {
		log.Printf("s3 storage disabled (%v); storing DuckLake Parquet files locally in %q", err, cfg.DuckLakeDataPath)
	} else {
		store, err := storage.NewS3ObjectStore(cfg.S3)
		if err != nil {
			log.Fatalf("error initializing s3 object store: %v", err)
		}
		s3Enabled = true
		backupStore = store
	}

	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath:           cfg.DuckLakeCatalogPath,
		DataPath:              cfg.DuckLakeDataPath,
		S3:                    cfg.S3,
		ExtensionDir:          cfg.DuckDBExtensionDir,
		Retention:             runtime.Retention,
		CatalogBackupStore:    backupStore,
		MaxConcurrentReads:    cfg.DuckDBReadConcurrency,
		CompactionMinFiles:    runtime.CompactionMinFiles,
		CompactionMaxFileSize: runtime.CompactionMaxFileSize,
		CompactionMaxFiles:    runtime.CompactionMaxFiles,
		DuckDBMemoryLimit:     runtime.DuckDBMemoryLimit,
		DuckDBThreads:         runtime.DuckDBThreads,
		DuckDBMaxTempSize:     runtime.DuckDBMaxTempSize,
	})
	if err != nil {
		log.Fatalf("error initializing ducklake engine (%s): %v", cfg.DuckLakeCatalogPath, err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			log.Printf("error closing storage engine: %v", err)
		}
	}()

	bgCtx, bgCancel := context.WithCancel(context.Background())
	var bgWG sync.WaitGroup

	buffer := ingest.NewBufferWithMaxRecords(runtime.FlushMaxBatch, runtime.BufferMaxRecords, runtime.FlushInterval, engine)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		if err := buffer.Start(bgCtx); err != nil {
			log.Printf("ingest buffer stopped with error: %v", err)
		}
	}()

	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		maintTimer := time.NewTimer(time.Until(storage.NextDailyMaintenanceTime(time.Now(), storage.DefaultMaintenanceOffset)))
		defer maintTimer.Stop()

		for {
			select {
			case <-bgCtx.Done():
				return
			case now := <-maintTimer.C:
				report, err := engine.RunMaintenance(bgCtx, now)
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						log.Printf("ducklake maintenance error: %v (merged=%d, stages=%+v)", err, report.FilesMerged, report.Stages)
					}
				} else {
					log.Printf(
						"ducklake maintenance completed (deleted_spans=%d, deleted_metrics=%d, deleted_logs=%d, rewritten=%d, merged=%d, expired_snapshots=%d, cleaned_files=%d, catalog_backed_up=%v, stages=%+v)",
						report.SpansDeleted, report.MetricsDeleted, report.LogsDeleted,
						report.FilesRewritten, report.FilesMerged, report.SnapshotsExpired,
						report.FilesCleaned, report.CatalogBackedUp, report.Stages,
					)
				}
				maintTimer.Reset(time.Until(storage.NextDailyMaintenanceTime(time.Now(), storage.DefaultMaintenanceOffset)))
			}
		}
	}()

	compactionInterval := newDurationVar(runtime.CompactionInterval)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		runCompactionLoop(bgCtx, engine, compactionInterval)
	}()

	authService := auth.NewService(authStore, runtime.SessionTTL)

	// Apply admin changes from the Settings page without a restart.
	settingsStore.Subscribe(func(next settings.Settings) {
		buffer.SetFlushInterval(next.FlushInterval)
		buffer.SetLimits(next.FlushMaxBatch, next.BufferMaxRecords)
		engine.SetRetention(next.Retention)
		engine.SetCompactionLimits(next.CompactionMinFiles, next.CompactionMaxFileSize, next.CompactionMaxFiles)
		resourceCtx, cancel := context.WithTimeout(context.Background(), storage.QueryTimeout)
		if err := engine.SetDuckDBResourceLimits(resourceCtx, next.DuckDBMemoryLimit, next.DuckDBThreads, next.DuckDBMaxTempSize); err != nil {
			cancel()
			log.Printf("failed to apply DuckDB resource settings; current limits were restored: %v", err)
		} else {
			cancel()
		}
		compactionInterval.Set(next.CompactionInterval)
		authService.SetSessionTTL(next.SessionTTL)
		log.Printf("runtime settings updated: %v", next.Map())
	})
	// API keys are managed only in the auth DB (UI, REST API). The old env-based key
	// variables are no longer read; warn loudly so an upgrade does not fail silently.
	for _, name := range []string{"DUCKPARQ_INGEST_TOKEN", "DUCKPARQ_INGEST_API_KEYS", "DUCKPARQ_AGENT_TOKEN", "DUCKPARQ_AGENT_API_KEYS"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			log.Printf("WARNING: %s is set but environment API keys are no longer supported and it is ignored; create a named key in the web UI (Connect page) or via POST /api/v1/auth/ingest-keys and remove this variable", name)
		}
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DUCKPARQ_INGEST_AUTH_REQUIRED"))) {
	case "false", "0", "no", "off":
		log.Println("WARNING: DUCKPARQ_INGEST_AUTH_REQUIRED=false is no longer supported and is ignored; ingest authentication is always enforced")
	}
	bootstrapped, err := authService.BootstrapFromEnv(ctx, cfg.AdminPassword)
	if err != nil {
		log.Fatalf("error bootstrapping admin auth: %v", err)
	}
	if bootstrapped {
		log.Println("WARNING: DUCKPARQ_ADMIN_PASSWORD is set in plaintext in the environment. This is less secure than Trust-on-First-Use; consider unsetting DUCKPARQ_ADMIN_PASSWORD now that the salted hash is stored in the auth DB.")
	} else {
		initialized, err := authService.IsInitialized(ctx)
		if err != nil {
			log.Fatalf("error checking auth initialization state: %v", err)
		}
		if !initialized {
			log.Println("admin onboarding is pending: open the duckparq web UI to set the admin password")
		}
	}

	dbKeys, err := authService.ListIngestKeys(ctx)
	if err != nil {
		log.Fatalf("error listing ingest keys: %v", err)
	}
	activeDBKeys := 0
	for _, k := range dbKeys {
		if k.RevokedAt == nil {
			activeDBKeys++
		}
	}
	if activeDBKeys == 0 {
		log.Println("WARNING: no active ingest API keys; all ingest requests (OTLP and Datadog) will be rejected with 401 until a key is created in the web UI (Connect page) or via POST /api/v1/auth/ingest-keys.")
	} else {
		log.Printf("ingest authentication enforced (active_keys=%d)", activeDBKeys)
	}

	dbAgentKeys, err := authService.ListAgentKeys(ctx)
	if err != nil {
		log.Fatalf("error listing agent keys: %v", err)
	}
	activeAgentKeys := 0
	for _, k := range dbAgentKeys {
		if k.RevokedAt == nil {
			activeAgentKeys++
		}
	}
	log.Printf("agent (read-only) API keys: active_keys=%d", activeAgentKeys)

	otlpHandler := ingest.NewOTLPHandler(buffer)
	ddHandler := ingest.NewDatadogHandler(buffer)
	registry, err := tags.NewRegistry(authStore.DB())
	if err != nil {
		log.Fatalf("error initializing service tags: %v", err)
	}
	dashboardStore, err := dashboards.NewStore(authStore.DB(), registry)
	if err != nil {
		log.Fatalf("error initializing dashboards: %v", err)
	}
	queryAPI := query.NewAPI(engine, s3Enabled, registry)
	queryAPI.SetIngestStats(buffer)
	queryAPI.SetPoolStats("metadata", authStore)
	queryAPI.SetPoolStats("duckdb", engine)
	queryAPI.SetStorageDiagnostics(engine)
	authHandler := auth.NewHandler(authService)
	handler := server.NewHandlerWithOptions(otlpHandler, queryAPI, authHandler, server.Options{
		Dashboards:         dashboardStore,
		Settings:           settingsStore,
		StaticDir:          cfg.StaticDir,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
		Datadog:            ddHandler,
	})

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf(
			"duckparq listening on %s (s3_configured=%v, s3_ready=%v, retention=%s, flush_interval=%s)",
			cfg.HTTPAddr, s3Enabled, engine.S3Ready(), engine.Retention(), buffer.FlushInterval(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down duckparq...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}
	bgCancel()
	bgWG.Wait()
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	if err := buffer.Flush(flushCtx); err != nil {
		log.Printf("final buffer flush error: %v", err)
	}
}

// durationVar is a duration that can be changed at runtime; Changed fires
// (non-blocking, coalesced) after every Set that alters the value.
type durationVar struct {
	mu      sync.Mutex
	value   time.Duration
	changed chan struct{}
}

func newDurationVar(d time.Duration) *durationVar {
	return &durationVar{value: d, changed: make(chan struct{}, 1)}
}

func (v *durationVar) Get() time.Duration {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.value
}

func (v *durationVar) Set(d time.Duration) {
	v.mu.Lock()
	if v.value == d {
		v.mu.Unlock()
		return
	}
	v.value = d
	v.mu.Unlock()
	select {
	case v.changed <- struct{}{}:
	default:
	}
}

// runCompactionLoop runs DuckLake compaction on the interval's schedule. An
// interval of 0 disables compaction until the admin sets a positive value.
func runCompactionLoop(ctx context.Context, engine *storage.DuckLakeEngine, interval *durationVar) {
	retryWait := storage.DefaultCompactionRetryWait
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()

	schedule := func(wait time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if wait >= 0 {
			timer.Reset(wait)
		}
	}
	scheduleNext := func() {
		if every := interval.Get(); every > 0 {
			schedule(time.Until(storage.NextCompactionTime(time.Now(), every)))
		} else {
			schedule(-1)
		}
	}
	scheduleNext()

	for {
		select {
		case <-ctx.Done():
			return
		case <-interval.changed:
			retryWait = storage.DefaultCompactionRetryWait
			scheduleNext()
		case <-timer.C:
			compactionCtx, cancel := context.WithTimeout(ctx, storage.DefaultCompactionTimeout)
			report, err := engine.RunCompaction(compactionCtx)
			cancel()
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					log.Printf("ducklake compaction error (retry_in=%s): %v", retryWait, err)
				}
				schedule(retryWait)
				retryWait = min(retryWait*2, storage.MaxCompactionRetryWait)
				continue
			}

			retryWait = storage.DefaultCompactionRetryWait
			log.Printf(
				"ducklake compaction completed (tables=%d, considered=%d, merged=%d, created=%d, input_bytes=%d, output_bytes=%d, considered_bytes=%d, admission_wait=%s, elapsed=%s)",
				report.TablesCompacted, report.FilesConsidered, report.FilesMerged,
				report.FilesCreated, report.BytesMerged, report.BytesCreated,
				report.BytesConsidered, report.AdmissionWait, report.Elapsed,
			)
			scheduleNext()
		}
	}
}

func runHealthcheck(httpAddr string) error {
	host, port, err := net.SplitHostPort(httpAddr)
	if err != nil {
		return fmt.Errorf("invalid http addr %q: %w", httpAddr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}

	client := &http.Client{Timeout: 2 * time.Second}
	url := fmt.Sprintf("http://%s/api/v1/health", net.JoinHostPort(host, port))
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d from %s", resp.StatusCode, url)
	}
	return nil
}
