package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

type fakeMemoryDiagnosticsEngine struct {
	diagnostics storage.DuckDBMemoryDiagnostics
	err         error
}

func (f fakeMemoryDiagnosticsEngine) MemoryDiagnostics(context.Context) (storage.DuckDBMemoryDiagnostics, error) {
	return f.diagnostics, f.err
}

type fakeMemoryStatsSource struct {
	stats ingest.Stats
}

func (f fakeMemoryStatsSource) Stats() ingest.Stats {
	return f.stats
}

func TestLogMemorySnapshot(t *testing.T) {
	var output bytes.Buffer
	engine := fakeMemoryDiagnosticsEngine{diagnostics: storage.DuckDBMemoryDiagnostics{
		MemoryLimit:                    "2GB",
		Threads:                        4,
		ExternalFileCacheEnabled:       true,
		MemoryUsageBytes:               768,
		TemporaryStorageBytes:          128,
		ExternalFileCacheLoadedEntries: 3,
		ExternalFileCacheLoadedBytes:   4096,
		TemporaryFiles:                 2,
		TemporaryFileBytes:             512,
		ByTag: []storage.DuckDBMemoryTag{
			{Tag: "BASE_TABLE", MemoryUsageBytes: 512, TemporaryStorageBytes: 128},
			{Tag: "HASH_JOIN", MemoryUsageBytes: 256},
		},
	}}
	stats := fakeMemoryStatsSource{stats: ingest.Stats{
		BufferedRecords: 12,
		DroppedRecords:  3,
		FlushErrors:     2,
	}}

	logMemorySnapshot(t.Context(), newMemoryLogger(&output), engine, stats, "compaction_after")

	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("decode memory snapshot: %v\n%s", err, output.String())
	}
	if event["event"] != "memory_snapshot" || event["reason"] != "compaction_after" {
		t.Fatalf("unexpected event identity: %+v", event)
	}
	for field, want := range map[string]float64{
		"buffered_records":                          12,
		"dropped_records":                           3,
		"flush_errors":                              2,
		"duckdb_memory_bytes":                       768,
		"duckdb_temporary_storage_bytes":            128,
		"duckdb_external_file_cache_loaded_entries": 3,
		"duckdb_external_file_cache_loaded_bytes":   4096,
		"duckdb_temp_files":                         2,
		"duckdb_temp_file_bytes":                    512,
		"duckdb_threads":                            4,
	} {
		if got := event[field]; got != want {
			t.Errorf("%s = %v, want %v", field, got, want)
		}
	}
	if event["duckdb_memory_limit"] != "2GB" || event["duckdb_external_file_cache_enabled"] != true {
		t.Fatalf("unexpected DuckDB settings: %+v", event)
	}
	for _, field := range []string{"go_heap_alloc_bytes", "go_heap_inuse_bytes", "go_heap_released_bytes", "go_stack_inuse_bytes", "go_sys_bytes", "go_num_gc", "go_goroutines"} {
		if _, ok := event[field].(float64); !ok {
			t.Errorf("%s is not numeric: %T", field, event[field])
		}
	}
	byTag, ok := event["duckdb_memory_by_tag"].([]any)
	if !ok || len(byTag) != 2 {
		t.Fatalf("unexpected by-tag payload: %#v", event["duckdb_memory_by_tag"])
	}
	firstTag, ok := byTag[0].(map[string]any)
	if !ok || firstTag["tag"] != "BASE_TABLE" || firstTag["memory_usage_bytes"] != float64(512) {
		t.Fatalf("unexpected first tag: %#v", byTag[0])
	}
}

func TestLogMemorySnapshotDiagnosticsError(t *testing.T) {
	var output bytes.Buffer
	engine := fakeMemoryDiagnosticsEngine{err: errors.New("metadata unavailable")}
	logMemorySnapshot(t.Context(), newMemoryLogger(&output), engine, fakeMemoryStatsSource{}, "periodic")

	var event map[string]any
	if err := json.Unmarshal(output.Bytes(), &event); err != nil {
		t.Fatalf("decode memory snapshot error: %v", err)
	}
	if event["level"] != "ERROR" || event["duckdb_error"] != "metadata unavailable" {
		t.Fatalf("unexpected diagnostic error event: %+v", event)
	}
	if _, exists := event["duckdb_memory_bytes"]; exists {
		t.Fatalf("failed diagnostics included memory total: %+v", event)
	}
}
