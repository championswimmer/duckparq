package storage

import (
	"context"
	"sync"

	"github.com/championswimmer/duckparq/internal/ingest"
)

// QueryParams filters telemetry queries from the REST API.
type QueryParams struct {
	Service string
	Limit   int
}

// Engine defines the embedded DuckDB storage interface for hot telemetry data.
type Engine interface {
	ingest.Flusher
	InsertSpans(ctx context.Context, spans []ingest.Span) error
	InsertMetrics(ctx context.Context, metrics []ingest.MetricPoint) error
	InsertLogs(ctx context.Context, logs []ingest.LogRecord) error
	Services(ctx context.Context) ([]string, error)
	QuerySpans(ctx context.Context, params QueryParams) ([]ingest.Span, error)
	QueryMetrics(ctx context.Context, params QueryParams) ([]ingest.MetricPoint, error)
	QueryLogs(ctx context.Context, params QueryParams) ([]ingest.LogRecord, error)
	ExportParquet(ctx context.Context, signal ingest.Signal, outPath string) (int64, error)
	Close() error
}

// MemoryStubEngine is a lightweight in-memory Engine implementation for the
// initial repository skeleton.
//
// TODO(phase-1): Replace with DuckDBEngine backed by github.com/duckdb/duckdb-go/v2.
type MemoryStubEngine struct {
	mu      sync.RWMutex
	spans   []ingest.Span
	metrics []ingest.MetricPoint
	logs    []ingest.LogRecord
}

// NewMemoryStubEngine creates a new in-memory stub Engine.
func NewMemoryStubEngine() *MemoryStubEngine {
	return &MemoryStubEngine{}
}

// FlushBatch satisfies ingest.Flusher by writing buffered signals into storage.
func (e *MemoryStubEngine) FlushBatch(ctx context.Context, batch ingest.Batch) error {
	if err := e.InsertSpans(ctx, batch.Spans); err != nil {
		return err
	}
	if err := e.InsertMetrics(ctx, batch.Metrics); err != nil {
		return err
	}
	return e.InsertLogs(ctx, batch.Logs)
}

func (e *MemoryStubEngine) InsertSpans(_ context.Context, spans []ingest.Span) error {
	if len(spans) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = append(e.spans, spans...)
	return nil
}

func (e *MemoryStubEngine) InsertMetrics(_ context.Context, metrics []ingest.MetricPoint) error {
	if len(metrics) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.metrics = append(e.metrics, metrics...)
	return nil
}

func (e *MemoryStubEngine) InsertLogs(_ context.Context, logs []ingest.LogRecord) error {
	if len(logs) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logs = append(e.logs, logs...)
	return nil
}

func (e *MemoryStubEngine) Services(_ context.Context) ([]string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	seen := make(map[string]struct{})
	for _, s := range e.spans {
		if s.ServiceName != "" {
			seen[s.ServiceName] = struct{}{}
		}
	}
	for _, m := range e.metrics {
		if m.ServiceName != "" {
			seen[m.ServiceName] = struct{}{}
		}
	}
	for _, l := range e.logs {
		if l.ServiceName != "" {
			seen[l.ServiceName] = struct{}{}
		}
	}

	out := make([]string, 0, len(seen))
	for svc := range seen {
		out = append(out, svc)
	}
	return out, nil
}

func (e *MemoryStubEngine) QuerySpans(_ context.Context, params QueryParams) ([]ingest.Span, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 100)
	out := make([]ingest.Span, 0, min(limit, len(e.spans)))
	for _, s := range e.spans {
		if params.Service != "" && s.ServiceName != params.Service {
			continue
		}
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *MemoryStubEngine) QueryMetrics(_ context.Context, params QueryParams) ([]ingest.MetricPoint, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 500)
	out := make([]ingest.MetricPoint, 0, min(limit, len(e.metrics)))
	for _, m := range e.metrics {
		if params.Service != "" && m.ServiceName != params.Service {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *MemoryStubEngine) QueryLogs(_ context.Context, params QueryParams) ([]ingest.LogRecord, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 200)
	out := make([]ingest.LogRecord, 0, min(limit, len(e.logs)))
	for _, l := range e.logs {
		if params.Service != "" && l.ServiceName != params.Service {
			continue
		}
		out = append(out, l)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *MemoryStubEngine) ExportParquet(_ context.Context, _ ingest.Signal, _ string) (int64, error) {
	// TODO(phase-2): Run DuckDB COPY (...) TO '<outPath>' (FORMAT PARQUET, COMPRESSION ZSTD).
	return 0, nil
}

func (e *MemoryStubEngine) Close() error {
	return nil
}

func normalizeLimit(limit, def int) int {
	if limit <= 0 {
		return def
	}
	return limit
}
