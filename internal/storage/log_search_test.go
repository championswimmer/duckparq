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
				Severities:     []string{"error"},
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

func TestNormalizeSeverities(t *testing.T) {
	got := NormalizeSeverities([]string{" error", "debug", "", "ERROR", "Custom", "info", "Debug"})
	want := []string{"DEBUG", "INFO", "ERROR", "CUSTOM"}
	if len(got) != len(want) {
		t.Fatalf("NormalizeSeverities = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("NormalizeSeverities = %v, want %v", got, want)
		}
	}
	if NormalizeSeverities(nil) != nil || NormalizeSeverities([]string{" ", ""}) != nil {
		t.Fatal("empty input should normalize to nil")
	}
	if hashLogSearch(QueryParams{Severities: []string{"error", "DEBUG"}}) != hashLogSearch(QueryParams{Severities: []string{"debug", "ERROR", "error"}}) {
		t.Fatal("reordered or duplicated severity sets must hash equally")
	}
	if hashLogSearch(QueryParams{Severities: []string{"ERROR"}}) == hashLogSearch(QueryParams{Severities: []string{"ERROR", "DEBUG"}}) {
		t.Fatal("changed severity sets must hash differently")
	}
}

func TestLogSearchMultipleSeveritiesParityAndPagination(t *testing.T) {
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	levels := []string{"TRACE", "DEBUG", "info", "WARN", "Error", "FATAL", ""}
	var records []ingest.LogRecord
	for i := 0; i < 28; i++ {
		service := "checkout"
		if i%4 == 3 {
			service = "worker"
		}
		records = append(records, ingest.LogRecord{
			Timestamp:   base.Add(-time.Duration(i) * time.Second),
			ServiceName: service,
			Severity:    levels[i%len(levels)],
			Body:        "entry",
		})
	}

	factories := map[string]func(t *testing.T) Engine{
		"memory": func(*testing.T) Engine { return NewMemoryStubEngine() },
		"ducklake": func(t *testing.T) Engine {
			dir := t.TempDir()
			engine, err := NewDuckLakeEngine(DuckLakeOptions{
				CatalogPath: filepath.Join(dir, "catalog.ducklake"),
				DataPath:    filepath.Join(dir, "data"),
			})
			if err != nil {
				t.Fatal(err)
			}
			return engine
		},
	}

	collect := func(t *testing.T, engine Engine, params QueryParams) []ingest.LogRecord {
		t.Helper()
		var out []ingest.LogRecord
		seen := map[string]bool{}
		for page := 0; page < 50; page++ {
			result, err := engine.SearchLogs(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			for _, log := range result.Logs {
				if seen[log.ID] {
					t.Fatalf("duplicate record %s across pages", log.ID)
				}
				seen[log.ID] = true
				out = append(out, log)
			}
			if result.NextCursor == "" {
				return out
			}
			params.Cursor = result.NextCursor
		}
		t.Fatal("pagination did not terminate")
		return nil
	}

	results := map[string][]string{}
	for name, factory := range factories {
		t.Run(name, func(t *testing.T) {
			engine := factory(t)
			t.Cleanup(func() { _ = engine.Close() })
			if err := engine.InsertLogs(t.Context(), records); err != nil {
				t.Fatal(err)
			}
			params := QueryParams{
				Service:    "checkout",
				Severities: []string{"error", "DEBUG", "Debug"},
				Start:      base.Add(-time.Hour),
				End:        base,
				Limit:      2,
			}
			logs := collect(t, engine, params)
			want := 0
			for _, record := range records {
				if record.ServiceName == "checkout" && (record.Severity == "DEBUG" || record.Severity == "Error") {
					want++
				}
			}
			if len(logs) != want || want == 0 {
				t.Fatalf("got %d logs, want %d", len(logs), want)
			}
			var ids []string
			for _, log := range logs {
				if log.ServiceName != "checkout" || (log.Severity != "DEBUG" && log.Severity != "Error") {
					t.Fatalf("unexpected record %+v", log)
				}
				ids = append(ids, log.Timestamp.Format(time.RFC3339Nano)+"|"+log.Severity)
			}
			results[name] = ids

			first, err := engine.SearchLogs(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			reordered := params
			reordered.Severities = []string{"ERROR", "debug"}
			reordered.Cursor = first.NextCursor
			if _, err := engine.SearchLogs(t.Context(), reordered); err != nil {
				t.Fatalf("reordered severities should keep the cursor valid: %v", err)
			}
			changed := reordered
			changed.Severities = []string{"ERROR"}
			if _, err := engine.SearchLogs(t.Context(), changed); !errors.Is(err, ErrInvalidLogCursor) {
				t.Fatalf("changed severities cursor error = %v", err)
			}

			all := collect(t, engine, QueryParams{Start: base.Add(-time.Hour), End: base, Limit: 5})
			if len(all) != len(records) {
				t.Fatalf("unrestricted search returned %d, want %d (including unspecified severity)", len(all), len(records))
			}
		})
	}
	if len(results["memory"]) != len(results["ducklake"]) {
		t.Fatalf("memory/ducklake parity: %v vs %v", results["memory"], results["ducklake"])
	}
	for i := range results["memory"] {
		if results["memory"][i] != results["ducklake"][i] {
			t.Fatalf("memory/ducklake parity: %v vs %v", results["memory"], results["ducklake"])
		}
	}
}
