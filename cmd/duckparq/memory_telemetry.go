package main

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

const memoryDiagnosticsTimeout = 3 * time.Second

type memoryDiagnosticsEngine interface {
	MemoryDiagnostics(context.Context) (storage.DuckDBMemoryDiagnostics, error)
}

type memoryStatsSource interface {
	Stats() ingest.Stats
}

func newMemoryLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil))
}

func logMemorySnapshot(ctx context.Context, logger *slog.Logger, engine memoryDiagnosticsEngine, statsSource memoryStatsSource, reason string) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	stats := statsSource.Stats()
	attrs := []any{
		slog.String("event", "memory_snapshot"),
		slog.String("reason", reason),
		slog.Uint64("go_heap_alloc_bytes", memory.HeapAlloc),
		slog.Uint64("go_heap_inuse_bytes", memory.HeapInuse),
		slog.Uint64("go_heap_released_bytes", memory.HeapReleased),
		slog.Uint64("go_stack_inuse_bytes", memory.StackInuse),
		slog.Uint64("go_sys_bytes", memory.Sys),
		slog.Uint64("go_num_gc", uint64(memory.NumGC)),
		slog.Int("go_goroutines", runtime.NumGoroutine()),
		slog.Int("buffered_records", stats.BufferedRecords),
		slog.Uint64("dropped_records", stats.DroppedRecords),
		slog.Uint64("flush_errors", stats.FlushErrors),
	}

	diagnosticsCtx, cancel := context.WithTimeout(ctx, memoryDiagnosticsTimeout)
	diagnostics, err := engine.MemoryDiagnostics(diagnosticsCtx)
	cancel()
	if err != nil {
		attrs = append(attrs, slog.String("duckdb_error", err.Error()))
		logger.Error("memory snapshot", attrs...)
		return
	}

	attrs = append(attrs,
		slog.Int64("duckdb_memory_bytes", diagnostics.MemoryUsageBytes),
		slog.Int64("duckdb_temporary_storage_bytes", diagnostics.TemporaryStorageBytes),
		slog.Int64("duckdb_external_file_cache_loaded_entries", diagnostics.ExternalFileCacheLoadedEntries),
		slog.Int64("duckdb_external_file_cache_loaded_bytes", diagnostics.ExternalFileCacheLoadedBytes),
		slog.Int64("duckdb_temp_files", diagnostics.TemporaryFiles),
		slog.Int64("duckdb_temp_file_bytes", diagnostics.TemporaryFileBytes),
		slog.Int("duckdb_threads", diagnostics.Threads),
		slog.String("duckdb_memory_limit", diagnostics.MemoryLimit),
		slog.Bool("duckdb_external_file_cache_enabled", diagnostics.ExternalFileCacheEnabled),
		slog.Any("duckdb_memory_by_tag", diagnostics.ByTag),
	)
	logger.Info("memory snapshot", attrs...)
}

func runMemoryTelemetryLoop(ctx context.Context, observe func(context.Context, string)) {
	observe(ctx, "startup")
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			observe(ctx, "periodic")
		}
	}
}
