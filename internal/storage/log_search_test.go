package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestLogSearchParityPaginationAndFilters(t *testing.T) {
	timestamp := time.Date(2026, 12, 11, 12, 0, 0, 123456000, time.UTC)
	records := []ingest.LogRecord{
		{Timestamp: timestamp, ServiceName: "checkout", Severity: "ERROR", Body: "charge failed 100%", TraceID: "a", SpanID: "b", EventName: "exception", Attributes: map[string]string{"http.route": "/checkout"}},
		{Timestamp: timestamp, ServiceName: "checkout", Severity: "ERROR", Body: "charge failed 100%", TraceID: "a", SpanID: "b", EventName: "exception", Attributes: map[string]string{"http.route": "/checkout"}},
		{Timestamp: timestamp, ServiceName: "worker", Severity: "WARN", Body: "retry later", TraceID: "c", Attributes: map[string]string{"queue": "payments"}},
		{Timestamp: timestamp.Add(-time.Second), ServiceName: "checkout", Severity: "INFO", Body: "normal", EventName: "request"},
	}

	factories := []struct {
		name string
		new  func(t *testing.T) Engine
	}{
		{"memory", func(*testing.T) Engine { return NewMemoryStubEngine() }},
		{"ducklake", func(t *testing.T) Engine {
			t.Helper()
			dir := t.TempDir()
			engine, err := NewDuckLakeEngine(DuckLakeOptions{
				CatalogPath: filepath.Join(dir, "catalog.ducklake"),
				DataPath:    filepath.Join(dir, "data"),
			})
			if err != nil {
				t.Fatal(err)
			}
			return engine
		}},
	}

	for _, factory := range factories {
		t.Run(factory.name, func(t *testing.T) {
			ctx := t.Context()
			engine := factory.new(t)
			t.Cleanup(func() { _ = engine.Close() })
			if err := engine.InsertLogs(ctx, records); err != nil {
				t.Fatal(err)
			}

			params := QueryParams{
				Service:        "checkout",
				Severity:       "error",
				BodySearch:     "%",
				TraceID:        "a",
				SpanID:         "b",
				EventName:      "exception",
				AttributeKey:   "http.route",
				AttributeValue: "/checkout",
				Start:          timestamp.Add(-time.Minute),
				End:            timestamp,
				Limit:          1,
			}
			first, err := engine.SearchLogs(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if len(first.Logs) != 1 || first.Logs[0].ID == "" || first.NextCursor == "" {
				t.Fatalf("unexpected first page: %+v", first)
			}

			if err := engine.InsertLogs(ctx, []ingest.LogRecord{records[0]}); err != nil {
				t.Fatal(err)
			}
			params.Cursor = first.NextCursor
			second, err := engine.SearchLogs(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if len(second.Logs) != 1 || second.NextCursor != "" || second.Logs[0].ID == first.Logs[0].ID {
				t.Fatalf("snapshot/tie pagination failed: %+v", second)
			}

			changed := params
			changed.BodySearch = "failed"
			_, err = engine.SearchLogs(ctx, changed)
			if !errors.Is(err, ErrInvalidLogCursor) {
				t.Fatalf("mismatched cursor error = %v", err)
			}

			plain := QueryParams{BodySearch: "100%", Limit: 10}
			all, err := engine.QueryLogs(ctx, plain)
			if err != nil {
				t.Fatal(err)
			}
			// The late duplicate is outside the snapshot above, but remains readable
			// through an unpaged raw query with literal '%' semantics.
			if len(all) != 3 {
				t.Fatalf("literal wildcard results = %d, want 3", len(all))
			}
		})
	}
}

func TestDuckLakeLogSearchSurvivesCatalogReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	options := DuckLakeOptions{
		CatalogPath: filepath.Join(dir, "catalog.ducklake"),
		DataPath:    filepath.Join(dir, "data"),
	}
	now := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC)
	first, err := NewDuckLakeEngine(options)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.InsertLogs(ctx, []ingest.LogRecord{{Timestamp: now, ServiceName: "api", Severity: "ERROR", Body: "boom"}}); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewDuckLakeEngine(options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	result, err := reopened.SearchLogs(ctx, QueryParams{
		Start: now.Add(-time.Hour),
		End:   now,
		Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Logs) != 1 || result.Logs[0].ID == "" || result.NextCursor != "" {
		t.Fatalf("reopened search = %+v", result)
	}
	if err := reopened.InsertLogs(ctx, []ingest.LogRecord{{Timestamp: now, ServiceName: "api", Severity: "ERROR", Body: "again"}}); err != nil {
		t.Fatal(err)
	}
	all, err := reopened.SearchLogs(ctx, QueryParams{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if err != nil || len(all.Logs) != 2 || all.Logs[0].Body != "again" {
		t.Fatalf("post-reopen sequence = (%+v, %v)", all, err)
	}
}
