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
	"sync"
	"syscall"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/server"
	"github.com/championswimmer/duckparq/internal/storage"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /api/v1/health endpoint and exit")
	flag.Parse()

	cfg := config.LoadFromEnv()
	if *healthcheck {
		if err := runHealthcheck(cfg.HTTPAddr); err != nil {
			log.Printf("healthcheck failed: %v", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	engine, err := storage.NewDuckDBEngineWithOptions(cfg.DuckDBPath, storage.DuckDBOptions{
		S3:           cfg.S3,
		HotRetention: cfg.HotRetention,
	})
	if err != nil {
		log.Fatalf("error initializing duckdb engine (%s): %v", cfg.DuckDBPath, err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			log.Printf("error closing storage engine: %v", err)
		}
	}()

	var (
		s3Enabled        bool
		parquetFlusher   *storage.ParquetFlusher
		parquetCompactor *storage.ParquetCompactor
	)
	if err := storage.ValidateS3Config(cfg.S3); err != nil {
		log.Printf("s3 archival disabled (%v); keeping telemetry in local DuckDB only", err)
	} else {
		store, err := storage.NewS3ObjectStore(cfg.S3)
		if err != nil {
			log.Fatalf("error initializing s3 object store: %v", err)
		}
		s3Enabled = true
		parquetFlusher = storage.NewParquetFlusherWithRetention(engine, store, cfg.S3.Prefix, cfg.HotRetention)
		parquetFlusher.SetExportGrace(cfg.ParquetExportGrace)
		if cfg.ParquetCompactionEnabled {
			parquetCompactor = storage.NewParquetCompactor(store, cfg.S3.Prefix)
			parquetCompactor.SetExportGrace(cfg.ParquetExportGrace)
		}
		if httpfsErr := engine.HTTPFSError(); httpfsErr != nil {
			log.Printf("duckdb httpfs cold query disabled (%v); serving hot DuckDB queries only", httpfsErr)
		}
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	var bgWG sync.WaitGroup

	buffer := ingest.NewBufferWithMaxRecords(cfg.FlushMaxBatch, cfg.BufferMaxRecords, cfg.FlushInterval, engine)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		if err := buffer.Start(bgCtx); err != nil {
			log.Printf("ingest buffer stopped with error: %v", err)
		}
	}()

	if parquetFlusher != nil {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			flushTicker := time.NewTicker(cfg.ParquetFlushInterval)
			defer flushTicker.Stop()

			var (
				compactOffset time.Duration
				compactTimer  *time.Timer
				compactCh     <-chan time.Time
			)
			if parquetCompactor != nil {
				compactOffset = storage.CompactionOffset(cfg.ParquetExportGrace, cfg.ParquetFlushInterval)
				compactTimer = time.NewTimer(time.Until(storage.NextDailyCompactionTime(time.Now(), compactOffset)))
				defer compactTimer.Stop()
				compactCh = compactTimer.C
			}

			for {
				select {
				case <-bgCtx.Done():
					return
				case now := <-flushTicker.C:
					if err := parquetFlusher.FlushOnce(bgCtx, now); err != nil && !errors.Is(err, context.Canceled) {
						log.Printf("parquet flush error: %v", err)
					}
				case now := <-compactCh:
					if err := parquetFlusher.FlushOnce(bgCtx, now); err != nil && !errors.Is(err, context.Canceled) {
						log.Printf("parquet flush error before compaction: %v", err)
					}
					if bgCtx.Err() == nil {
						if err := parquetCompactor.CompactCompletedDays(bgCtx, now); err != nil && !errors.Is(err, context.Canceled) {
							log.Printf("parquet compaction error: %v", err)
						}
					}
					compactTimer.Reset(time.Until(storage.NextDailyCompactionTime(time.Now(), compactOffset)))
				}
			}
		}()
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

	authService := auth.NewService(authStore, cfg.SessionTTL)
	authService.ConfigureIngestAuth(cfg.IngestAPIKeys, cfg.IngestAuthRequired)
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

	ingestAuthActive, err := authService.IsIngestAuthActive(ctx)
	if err != nil {
		log.Fatalf("error checking ingest auth state: %v", err)
	}
	if !ingestAuthActive {
		log.Println("WARNING: OTLP ingest endpoints (/v1/{traces,metrics,logs}) are unauthenticated (no ingest keys configured and DUCKPARQ_INGEST_AUTH_REQUIRED=false). Suitable only for local dev or private networking; set DUCKPARQ_INGEST_TOKEN / DUCKPARQ_INGEST_API_KEYS, create a key via /api/v1/auth/ingest-keys, or set DUCKPARQ_INGEST_AUTH_REQUIRED=true before exposing ingest publicly.")
	} else {
		log.Printf("OTLP ingest authentication enabled (env_keys=%d, required=%v)", authService.EnvIngestKeyCount(), authService.IngestAuthRequired())
	}

	otlpHandler := ingest.NewOTLPHandler(buffer)
	ddHandler := ingest.NewDatadogHandler(buffer)
	queryAPI := query.NewAPI(engine, s3Enabled)
	queryAPI.SetIngestStats(buffer)
	authHandler := auth.NewHandler(authService)
	handler := server.NewHandlerWithOptions(otlpHandler, queryAPI, authHandler, server.Options{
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
			"duckparq listening on %s (s3_configured=%v, cold_query_ready=%v, hot_retention=%s, export_grace=%s, compaction_enabled=%v)",
			cfg.HTTPAddr, s3Enabled, engine.ColdQueryReady(), cfg.HotRetention, cfg.ParquetExportGrace, cfg.ParquetCompactionEnabled,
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
