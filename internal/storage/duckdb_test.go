package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func newTestDuckDB(t *testing.T, dbPath string) *DuckDBEngine {
	t.Helper()
	engine, err := NewDuckDBEngine(dbPath)
	if err != nil {
		t.Fatalf("NewDuckDBEngine(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Errorf("engine.Close(): %v", err)
		}
	})
	return engine
}

func openRawDuckDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	connector, err := duckdb.NewConnector(dsn, nil)
	if err != nil {
		t.Fatalf("duckdb.NewConnector(%q): %v", dsn, err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestDuckDBEngineInsertQueryAndServices(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")

	// Empty queries return non-nil empty slices.
	if svcs, err := engine.Services(ctx); err != nil || svcs == nil || len(svcs) != 0 {
		t.Fatalf("Services() = (%v, %v), want empty non-nil slice", svcs, err)
	}
	if spans, err := engine.QuerySpans(ctx, QueryParams{}); err != nil || spans == nil || len(spans) != 0 {
		t.Fatalf("QuerySpans() = (%v, %v), want empty non-nil slice", spans, err)
	}
	if metrics, err := engine.QueryMetrics(ctx, QueryParams{}); err != nil || metrics == nil || len(metrics) != 0 {
		t.Fatalf("QueryMetrics() = (%v, %v), want empty non-nil slice", metrics, err)
	}
	if logs, err := engine.QueryLogs(ctx, QueryParams{}); err != nil || logs == nil || len(logs) != 0 {
		t.Fatalf("QueryLogs() = (%v, %v), want empty non-nil slice", logs, err)
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	t1 := time.Date(2026, 12, 9, 10, 0, 0, 0, ist)
	t2 := t1.Add(10 * time.Second)
	t3 := t1.Add(20 * time.Second)

	err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{
				TraceID:      "t1",
				SpanID:       "s1",
				ServiceName:  "orders",
				Name:         "GET /orders",
				Kind:         "SERVER",
				StartTime:    t1,
				EndTime:      t1.Add(25 * time.Millisecond),
				DurationMs:   25,
				StatusCode:   "OK",
				Attributes:   map[string]string{"http.method": "GET"},
			},
			{
				TraceID:      "t2",
				SpanID:       "s2",
				ParentSpanID: "s1",
				ServiceName:  "payments",
				Name:         "POST /charge",
				Kind:         "CLIENT",
				StartTime:    t3,
				EndTime:      t3.Add(50 * time.Millisecond),
				DurationMs:   50,
				StatusCode:   "ERROR",
			},
			{
				TraceID:     "t3",
				SpanID:      "s3",
				ServiceName: "orders",
				Name:        "POST /orders",
				StartTime:   t2,
				EndTime:     t2.Add(10 * time.Millisecond),
				DurationMs:  10,
			},
		},
		Metrics: []ingest.MetricPoint{
			{
				Name:        "http.requests",
				ServiceName: "orders",
				Type:        "sum",
				Timestamp:   t1,
				Value:       1,
				Unit:        "1",
				Attributes:  map[string]string{"code": "200"},
			},
			{
				Name:        "cpu.usage",
				ServiceName: "auth",
				Type:        "gauge",
				Timestamp:   t2,
				Value:       0.42,
				Unit:        "1",
			},
		},
		Logs: []ingest.LogRecord{
			{
				Timestamp:   t1,
				ServiceName: "orders",
				Severity:    "INFO",
				Body:        "created",
				TraceID:     "t1",
				SpanID:      "s1",
				Attributes:  map[string]string{"env": "prod"},
			},
			{
				Timestamp:   t3,
				ServiceName: "",
				Severity:    "WARN",
				Body:        "anon",
			},
		},
	})
	if err != nil {
		t.Fatalf("FlushBatch(): %v", err)
	}

	svcs, err := engine.Services(ctx)
	if err != nil {
		t.Fatalf("Services(): %v", err)
	}
	wantSvcs := []string{"auth", "orders", "payments"}
	if !reflect.DeepEqual(svcs, wantSvcs) {
		t.Fatalf("Services() = %v, want %v", svcs, wantSvcs)
	}

	// Most-recent-first ordering + limit
	spans, err := engine.QuerySpans(ctx, QueryParams{Limit: 2})
	if err != nil {
		t.Fatalf("QuerySpans(): %v", err)
	}
	if len(spans) != 2 || spans[0].SpanID != "s2" || spans[1].SpanID != "s3" {
		t.Fatalf("QuerySpans(limit=2) order mismatch: %+v", spans)
	}
	if spans[0].StartTime.Location() != time.UTC || !spans[0].StartTime.Equal(t3) {
		t.Fatalf("expected UTC start time %v, got %v (%v)", t3.UTC(), spans[0].StartTime, spans[0].StartTime.Location())
	}

	// Service filter + attribute round-trip
	ordersSpans, err := engine.QuerySpans(ctx, QueryParams{Service: "orders"})
	if err != nil {
		t.Fatalf("QuerySpans(service=orders): %v", err)
	}
	if len(ordersSpans) != 2 || ordersSpans[0].SpanID != "s3" || ordersSpans[1].SpanID != "s1" {
		t.Fatalf("unexpected orders spans: %+v", ordersSpans)
	}
	if !reflect.DeepEqual(ordersSpans[1].Attributes, map[string]string{"http.method": "GET"}) {
		t.Fatalf("span attributes mismatch: %+v", ordersSpans[1].Attributes)
	}
	if ordersSpans[0].Attributes != nil {
		t.Fatalf("expected nil attributes for empty span attrs, got %+v", ordersSpans[0].Attributes)
	}

	metrics, err := engine.QueryMetrics(ctx, QueryParams{Service: "orders", Limit: 10})
	if err != nil {
		t.Fatalf("QueryMetrics(): %v", err)
	}
	if len(metrics) != 1 || metrics[0].Name != "http.requests" || metrics[0].Attributes["code"] != "200" {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}

	logs, err := engine.QueryLogs(ctx, QueryParams{Limit: 1})
	if err != nil {
		t.Fatalf("QueryLogs(): %v", err)
	}
	if len(logs) != 1 || logs[0].Body != "anon" {
		t.Fatalf("unexpected logs: %+v", logs)
	}
}

func TestDuckDBEnginePersistenceAcrossReopen(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "nested", "state", "duckparq.duckdb")

	engine1, err := NewDuckDBEngine(dbPath)
	if err != nil {
		t.Fatalf("NewDuckDBEngine(1): %v", err)
	}

	ts := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := engine1.InsertSpans(ctx, []ingest.Span{{
		TraceID: "t1", SpanID: "s1", ServiceName: "api", Name: "first",
		StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans(1): %v", err)
	}
	if err := engine1.InsertMetrics(ctx, []ingest.MetricPoint{{
		Name: "m1", ServiceName: "api", Type: "gauge", Timestamp: ts, Value: 12.5,
	}}); err != nil {
		t.Fatalf("InsertMetrics(1): %v", err)
	}
	if err := engine1.InsertLogs(ctx, []ingest.LogRecord{{
		Timestamp: ts, ServiceName: "api", Severity: "INFO", Body: "hello",
	}}); err != nil {
		t.Fatalf("InsertLogs(1): %v", err)
	}
	if err := engine1.Close(); err != nil {
		t.Fatalf("Close(1): %v", err)
	}
	// Idempotent close should not error.
	if err := engine1.Close(); err != nil {
		t.Fatalf("second Close(1): %v", err)
	}

	engine2 := newTestDuckDB(t, dbPath)
	// Insert a second span with the exact same timestamp to verify ingest_seq continuity across reopen.
	if err := engine2.InsertSpans(ctx, []ingest.Span{{
		TraceID: "t2", SpanID: "s2", ServiceName: "api", Name: "second",
		StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans(2): %v", err)
	}

	spans, err := engine2.QuerySpans(ctx, QueryParams{})
	if err != nil {
		t.Fatalf("QuerySpans after reopen: %v", err)
	}
	if len(spans) != 2 || spans[0].SpanID != "s2" || spans[1].SpanID != "s1" {
		t.Fatalf("unexpected persisted spans: %+v", spans)
	}

	metrics, err := engine2.QueryMetrics(ctx, QueryParams{})
	if err != nil || len(metrics) != 1 || metrics[0].Value != 12.5 {
		t.Fatalf("unexpected persisted metrics: (%+v, %v)", metrics, err)
	}

	logs, err := engine2.QueryLogs(ctx, QueryParams{})
	if err != nil || len(logs) != 1 || logs[0].Body != "hello" {
		t.Fatalf("unexpected persisted logs: (%+v, %v)", logs, err)
	}
}

func TestDuckDBEngineExportParquetZSTD(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	tmpDir := t.TempDir()

	// Empty signal should return 0 and not create a file.
	emptyOut := filepath.Join(tmpDir, "empty.parquet")
	n, err := engine.ExportParquet(ctx, ingest.SignalTraces, emptyOut)
	if err != nil || n != 0 {
		t.Fatalf("ExportParquet(empty) = (%d, %v), want (0, nil)", n, err)
	}
	if _, err := os.Stat(emptyOut); !os.IsNotExist(err) {
		t.Fatalf("expected %q not to exist for 0-row export, stat err=%v", emptyOut, err)
	}

	ts := time.Date(2026, 12, 9, 14, 30, 0, 0, time.UTC)
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "tr-1", SpanID: "sp-1", ServiceName: "checkout", Name: "POST /pay",
			StartTime: ts, EndTime: ts.Add(15 * time.Millisecond), DurationMs: 15, StatusCode: "OK",
			Attributes: map[string]string{"currency": "USD"},
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "latency", ServiceName: "checkout", Type: "gauge", Timestamp: ts, Value: 15.2, Unit: "ms",
		}},
		Logs: []ingest.LogRecord{{
			Timestamp: ts, ServiceName: "checkout", Severity: "INFO", Body: "paid",
		}},
	}); err != nil {
		t.Fatalf("FlushBatch(): %v", err)
	}

	reader := openRawDuckDB(t, ":memory:")
	for _, tc := range []struct {
		signal ingest.Signal
		file   string
	}{
		{ingest.SignalTraces, filepath.Join(tmpDir, "traces.parquet")},
		{ingest.SignalMetrics, filepath.Join(tmpDir, "metrics.parquet")},
		{ingest.SignalLogs, filepath.Join(tmpDir, "logs.parquet")},
	} {
		count, err := engine.ExportParquet(ctx, tc.signal, tc.file)
		if err != nil || count != 1 {
			t.Fatalf("ExportParquet(%s) = (%d, %v), want (1, nil)", tc.signal, count, err)
		}

		// Verify ZSTD compression via parquet_metadata.
		var compression string
		metaQuery := "SELECT compression FROM parquet_metadata(?) LIMIT 1"
		if err := reader.QueryRowContext(ctx, metaQuery, tc.file).Scan(&compression); err != nil {
			t.Fatalf("parquet_metadata(%s): %v", tc.signal, err)
		}
		if !strings.EqualFold(compression, "ZSTD") {
			t.Fatalf("parquet compression for %s = %q, want ZSTD", tc.signal, compression)
		}

		// Verify internal ingest_seq column is excluded and telemetry rows read back cleanly.
		var rowCount int64
		if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM read_parquet(?)", tc.file).Scan(&rowCount); err != nil {
			t.Fatalf("read_parquet(%s): %v", tc.signal, err)
		}
		if rowCount != 1 {
			t.Fatalf("read_parquet(%s) count = %d, want 1", tc.signal, rowCount)
		}

		rows, err := reader.QueryContext(ctx, "SELECT * FROM read_parquet(?)", tc.file)
		if err != nil {
			t.Fatalf("SELECT * FROM read_parquet(%s): %v", tc.signal, err)
		}
		cols, err := rows.Columns()
		_ = rows.Close()
		if err != nil {
			t.Fatalf("Columns(%s): %v", tc.signal, err)
		}
		for _, c := range cols {
			if c == "ingest_seq" {
				t.Fatalf("exported parquet for %s leaked internal ingest_seq column", tc.signal)
			}
		}
	}
}

func TestDuckDBEngineConcurrency(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			ts := time.Date(2026, 12, 9, 15, 0, worker, 0, time.UTC)
			for i := range 5 {
				err := engine.FlushBatch(ctx, ingest.Batch{
					Spans: []ingest.Span{{
						TraceID:     "tr",
						SpanID:      "sp",
						ServiceName: "svc",
						Name:        "op",
						StartTime:   ts.Add(time.Duration(i) * time.Millisecond),
						EndTime:     ts.Add(time.Duration(i+1) * time.Millisecond),
						DurationMs:  1,
					}},
				})
				if err != nil {
					t.Errorf("concurrent FlushBatch: %v", err)
					return
				}
				if _, err := engine.QuerySpans(ctx, QueryParams{Limit: 5}); err != nil {
					t.Errorf("concurrent QuerySpans: %v", err)
					return
				}
				if _, err := engine.Services(ctx); err != nil {
					t.Errorf("concurrent Services: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	spans, err := engine.QuerySpans(ctx, QueryParams{Limit: 100})
	if err != nil {
		t.Fatalf("final QuerySpans: %v", err)
	}
	if len(spans) != 20 {
		t.Fatalf("got %d spans, want 20", len(spans))
	}
}

func TestDuckDBEngineErrorsAndAtomicRollback(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")

	if _, err := engine.ExportParquet(ctx, ingest.Signal("unknown"), filepath.Join(t.TempDir(), "x.parquet")); err == nil {
		t.Fatal("expected error for unsupported signal")
	}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	err := engine.FlushBatch(cancelledCtx, ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "tr", SpanID: "sp", ServiceName: "svc", Name: "op",
			StartTime: time.Now().UTC(), EndTime: time.Now().UTC(), DurationMs: 1,
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "m", ServiceName: "svc", Type: "gauge", Timestamp: time.Now().UTC(), Value: 1,
		}},
	})
	if err == nil {
		t.Fatal("expected FlushBatch to fail with cancelled context")
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 0 {
		t.Fatalf("expected 0 spans after failed/rolled-back FlushBatch, got (%+v, %v)", spans, err)
	}

	if err := engine.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	if err := engine.InsertSpans(ctx, []ingest.Span{{TraceID: "t", SpanID: "s"}}); !errors.Is(err, errEngineClosed) {
		t.Fatalf("InsertSpans after Close() = %v, want errEngineClosed", err)
	}
	if _, err := engine.QuerySpans(ctx, QueryParams{}); !errors.Is(err, errEngineClosed) {
		t.Fatalf("QuerySpans after Close() = %v, want errEngineClosed", err)
	}
}
