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
	"syscall"
	"time"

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

	engine := storage.NewMemoryStubEngine()
	defer func() {
		if err := engine.Close(); err != nil {
			log.Printf("error closing storage engine: %v", err)
		}
	}()

	s3Enabled := storage.ValidateS3Config(cfg.S3) == nil
	store := storage.NewStubObjectStore()
	parquetFlusher := storage.NewParquetFlusher(engine, store, cfg.S3.Prefix)

	buffer := ingest.NewBuffer(cfg.FlushMaxBatch, cfg.FlushInterval, engine)
	go func() {
		if err := buffer.Start(ctx); err != nil {
			log.Printf("ingest buffer stopped with error: %v", err)
		}
	}()

	go func() {
		ticker := time.NewTicker(cfg.ParquetFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if err := parquetFlusher.FlushOnce(ctx, now); err != nil {
					log.Printf("parquet flush error: %v", err)
				}
			}
		}
	}()

	otlpHandler := ingest.NewOTLPHandler(buffer)
	queryAPI := query.NewAPI(engine, s3Enabled)
	handler := server.NewHandler(otlpHandler, queryAPI, cfg.StaticDir)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("duckparq listening on %s (s3_configured=%v)", cfg.HTTPAddr, s3Enabled)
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
	if err := buffer.Flush(shutdownCtx); err != nil {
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
