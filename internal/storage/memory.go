package storage

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

// MemoryStubEngine is a lightweight in-memory Engine implementation kept for
// fast unit tests that do not require embedded DuckDB persistence.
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

func (e *MemoryStubEngine) Services(ctx context.Context) ([]string, error) {
	return e.ServicesWithParams(ctx, QueryParams{})
}

func (e *MemoryStubEngine) ServicesWithParams(ctx context.Context, params QueryParams) ([]string, error) {
	return serviceNames(e.ServiceLastSeen(ctx, params))
}

func (e *MemoryStubEngine) ServiceLastSeen(_ context.Context, params QueryParams) (map[string]time.Time, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	seen := map[string]time.Time{}
	record := func(service string, ts time.Time) {
		if service == "" || !params.MatchesService(service) || !withinTimeRange(ts, params.Start, params.End) {
			return
		}
		if prev, ok := seen[service]; !ok || ts.After(prev) {
			seen[service] = ts.UTC()
		}
	}
	for _, s := range e.spans {
		record(s.ServiceName, s.StartTime)
	}
	for _, m := range e.metrics {
		record(m.ServiceName, m.Timestamp)
	}
	for _, l := range e.logs {
		record(l.ServiceName, l.Timestamp)
	}
	return seen, nil
}

func (e *MemoryStubEngine) QuerySpans(_ context.Context, params QueryParams) ([]ingest.Span, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 100)
	out := make([]ingest.Span, 0, min(limit, len(e.spans)))
	for _, s := range e.spans {
		if !params.MatchesService(s.ServiceName) {
			continue
		}
		if params.TraceID != "" && s.TraceID != params.TraceID {
			continue
		}
		if !withinTimeRange(s.StartTime, params.Start, params.End) {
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
		if !params.MatchesService(m.ServiceName) {
			continue
		}
		if params.MetricName != "" && m.Name != params.MetricName {
			continue
		}
		if !withinTimeRange(m.Timestamp, params.Start, params.End) {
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
		if !params.MatchesService(l.ServiceName) {
			continue
		}
		if params.Severity != "" && !strings.EqualFold(l.Severity, params.Severity) {
			continue
		}
		if params.TraceID != "" && l.TraceID != params.TraceID {
			continue
		}
		if !withinTimeRange(l.Timestamp, params.Start, params.End) {
			continue
		}
		out = append(out, l)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func withinTimeRange(ts, start, end time.Time) bool {
	utc := ts.UTC()
	if !start.IsZero() && utc.Before(start.UTC()) {
		return false
	}
	if !end.IsZero() && utc.After(end.UTC()) {
		return false
	}
	return true
}

func (e *MemoryStubEngine) Close() error {
	return nil
}
