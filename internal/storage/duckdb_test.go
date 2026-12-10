package storage

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/config"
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

func TestDuckDBEngineFullFidelityAndParquetRoundTrip(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	tmpDir := t.TempDir()

	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	eventTS := start.Add(5 * time.Millisecond)
	end := start.Add(25 * time.Millisecond)
	obsTS := start.Add(30 * time.Millisecond)
	sum := 120.0
	minV := 5.0
	maxV := 60.0

	err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{{
			TraceID:       "t-fid",
			SpanID:        "s-fid",
			TraceState:    "rojo=1",
			ServiceName:   "checkout",
			Name:          "POST /pay",
			Kind:          "SERVER",
			StartTime:     start,
			EndTime:       end,
			DurationMs:    25,
			StatusCode:    "ERROR",
			StatusMessage: "gateway timeout",
			ScopeName:     "otelhttp",
			ScopeVersion:  "0.50.0",
			Attributes:    map[string]string{"http.status_code": "504"},
			Events: []ingest.SpanEvent{{
				Timestamp:  eventTS,
				Name:       "exception",
				Attributes: map[string]string{"exception.type": "TimeoutError", "exception.message": "timed out"},
			}},
			Links: []ingest.SpanLink{{
				TraceID:    "t-linked",
				SpanID:     "s-linked",
				TraceState: "congo=2",
				Attributes: map[string]string{"reason": "retry"},
			}},
		}},
		Metrics: []ingest.MetricPoint{
			{
				Name:                   "http.duration",
				ServiceName:            "checkout",
				Type:                   "histogram",
				Timestamp:              end,
				StartTime:              &start,
				Value:                  30,
				Unit:                   "ms",
				AggregationTemporality: "DELTA",
				ScopeName:              "http-meter",
				ScopeVersion:           "1.0.0",
				Histogram: &ingest.HistogramData{
					Count:          4,
					Sum:            &sum,
					Min:            &minV,
					Max:            &maxV,
					ExplicitBounds: []float64{10, 50},
					BucketCounts:   []uint64{1, 2, 1},
				},
			},
			{
				Name:                   "http.requests",
				ServiceName:            "checkout",
				Type:                   "sum",
				Timestamp:              end,
				StartTime:              &start,
				Value:                  42,
				Unit:                   "1",
				AggregationTemporality: "CUMULATIVE",
				IsMonotonic:            true,
				ScopeName:              "http-meter",
				ScopeVersion:           "1.0.0",
			},
		},
		Logs: []ingest.LogRecord{{
			Timestamp:         start,
			ObservedTimestamp: &obsTS,
			ServiceName:       "checkout",
			Severity:          "ERROR",
			SeverityNumber:    17,
			Body:              "payment failed",
			TraceID:           "t-fid",
			SpanID:            "s-fid",
			EventName:         "payment.error",
			ScopeName:         "zap-otel",
			ScopeVersion:      "0.4.0",
			Attributes:        map[string]string{"attempt": "2"},
		}},
	})
	if err != nil {
		t.Fatalf("FlushBatch(): %v", err)
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 1 {
		t.Fatalf("QuerySpans = (%+v, %v)", spans, err)
	}
	sp := spans[0]
	if sp.TraceState != "rojo=1" || sp.StatusMessage != "gateway timeout" || sp.ScopeName != "otelhttp" || sp.ScopeVersion != "0.50.0" {
		t.Fatalf("span fidelity mismatch: %+v", sp)
	}
	if len(sp.Events) != 1 || sp.Events[0].Name != "exception" || !sp.Events[0].Timestamp.Equal(eventTS) || sp.Events[0].Attributes["exception.type"] != "TimeoutError" {
		t.Fatalf("span events mismatch: %+v", sp.Events)
	}
	if len(sp.Links) != 1 || sp.Links[0].TraceID != "t-linked" || sp.Links[0].SpanID != "s-linked" || sp.Links[0].TraceState != "congo=2" {
		t.Fatalf("span links mismatch: %+v", sp.Links)
	}

	metrics, err := engine.QueryMetrics(ctx, QueryParams{})
	if err != nil || len(metrics) != 2 {
		t.Fatalf("QueryMetrics = (%+v, %v)", metrics, err)
	}
	var gotHist, gotSum *ingest.MetricPoint
	for i := range metrics {
		switch metrics[i].Type {
		case "histogram":
			gotHist = &metrics[i]
		case "sum":
			gotSum = &metrics[i]
		}
	}
	if gotHist == nil || gotHist.Histogram == nil || gotHist.StartTime == nil || !gotHist.StartTime.Equal(start) ||
		gotHist.AggregationTemporality != "DELTA" ||
		!reflect.DeepEqual(gotHist.Histogram.ExplicitBounds, []float64{10, 50}) ||
		!reflect.DeepEqual(gotHist.Histogram.BucketCounts, []uint64{1, 2, 1}) ||
		gotHist.Histogram.Count != 4 || *gotHist.Histogram.Sum != 120 || *gotHist.Histogram.Min != 5 || *gotHist.Histogram.Max != 60 {
		t.Fatalf("histogram fidelity mismatch: %+v", gotHist)
	}
	if gotSum == nil || !gotSum.IsMonotonic || gotSum.AggregationTemporality != "CUMULATIVE" || gotSum.StartTime == nil || !gotSum.StartTime.Equal(start) {
		t.Fatalf("sum fidelity mismatch: %+v", gotSum)
	}

	logs, err := engine.QueryLogs(ctx, QueryParams{})
	if err != nil || len(logs) != 1 {
		t.Fatalf("QueryLogs = (%+v, %v)", logs, err)
	}
	lg := logs[0]
	if lg.SeverityNumber != 17 || lg.EventName != "payment.error" || lg.ScopeName != "zap-otel" || lg.ScopeVersion != "0.4.0" ||
		lg.ObservedTimestamp == nil || !lg.ObservedTimestamp.Equal(obsTS) {
		t.Fatalf("log fidelity mismatch: %+v", lg)
	}

	// Verify Parquet export includes new columns
	reader := openRawDuckDB(t, ":memory:")
	tracesPQ := filepath.Join(tmpDir, "traces.parquet")
	if _, err := engine.ExportParquet(ctx, ingest.SignalTraces, tracesPQ); err != nil {
		t.Fatalf("ExportParquet(traces): %v", err)
	}
	var statusMsgPQ, eventsPQ, linksPQ string
	if err := reader.QueryRowContext(ctx, "SELECT status_message, events, links FROM read_parquet(?)", tracesPQ).Scan(&statusMsgPQ, &eventsPQ, &linksPQ); err != nil {
		t.Fatalf("read_parquet(traces): %v", err)
	}
	if statusMsgPQ != "gateway timeout" || !strings.Contains(eventsPQ, "TimeoutError") || !strings.Contains(linksPQ, "t-linked") {
		t.Fatalf("unexpected parquet trace columns: status=%q events=%q links=%q", statusMsgPQ, eventsPQ, linksPQ)
	}

	metricsPQ := filepath.Join(tmpDir, "metrics.parquet")
	if _, err := engine.ExportParquet(ctx, ingest.SignalMetrics, metricsPQ); err != nil {
		t.Fatalf("ExportParquet(metrics): %v", err)
	}
	var histPQ string
	if err := reader.QueryRowContext(ctx, "SELECT histogram FROM read_parquet(?) WHERE type = 'histogram'", metricsPQ).Scan(&histPQ); err != nil {
		t.Fatalf("read_parquet(metrics): %v", err)
	}
	if !strings.Contains(histPQ, `"explicit_bounds":[10,50]`) || !strings.Contains(histPQ, `"bucket_counts":[1,2,1]`) {
		t.Fatalf("unexpected parquet histogram column: %q", histPQ)
	}

	logsPQ := filepath.Join(tmpDir, "logs.parquet")
	if _, err := engine.ExportParquet(ctx, ingest.SignalLogs, logsPQ); err != nil {
		t.Fatalf("ExportParquet(logs): %v", err)
	}
	var sevNumPQ int32
	var eventNamePQ string
	if err := reader.QueryRowContext(ctx, "SELECT severity_number, event_name FROM read_parquet(?)", logsPQ).Scan(&sevNumPQ, &eventNamePQ); err != nil {
		t.Fatalf("read_parquet(logs): %v", err)
	}
	if sevNumPQ != 17 || eventNamePQ != "payment.error" {
		t.Fatalf("unexpected parquet log columns: sev=%d event=%q", sevNumPQ, eventNamePQ)
	}
}

func TestDuckDBEngineLegacySchemaMigration(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "legacy.duckdb")

	// Create a pre-migration database using the original 12/8/8-column schema and seed rows.
	rawDB := openRawDuckDB(t, dbPath)
	const legacySchema = `
CREATE TABLE spans (
	ingest_seq BIGINT NOT NULL,
	trace_id VARCHAR NOT NULL,
	span_id VARCHAR NOT NULL,
	parent_span_id VARCHAR NOT NULL,
	service_name VARCHAR NOT NULL,
	name VARCHAR NOT NULL,
	kind VARCHAR NOT NULL,
	start_time TIMESTAMP NOT NULL,
	end_time TIMESTAMP NOT NULL,
	duration_ms DOUBLE NOT NULL,
	status_code VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL
);
CREATE TABLE metrics (
	ingest_seq BIGINT NOT NULL,
	name VARCHAR NOT NULL,
	service_name VARCHAR NOT NULL,
	type VARCHAR NOT NULL,
	timestamp TIMESTAMP NOT NULL,
	value DOUBLE NOT NULL,
	unit VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL
);
CREATE TABLE logs (
	ingest_seq BIGINT NOT NULL,
	timestamp TIMESTAMP NOT NULL,
	service_name VARCHAR NOT NULL,
	severity VARCHAR NOT NULL,
	body VARCHAR NOT NULL,
	trace_id VARCHAR NOT NULL,
	span_id VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL
);
INSERT INTO spans VALUES (1, 'old-t', 'old-s', '', 'legacy-svc', 'legacy-op', 'SERVER', TIMESTAMP '2026-12-01 00:00:00', TIMESTAMP '2026-12-01 00:00:01', 1000, 'OK', '{"k":"v"}');
INSERT INTO metrics VALUES (2, 'legacy.metric', 'legacy-svc', 'gauge', TIMESTAMP '2026-12-01 00:00:00', 7.5, '1', '{}');
INSERT INTO logs VALUES (3, TIMESTAMP '2026-12-01 00:00:00', 'legacy-svc', 'INFO', 'legacy log', 'old-t', 'old-s', '{}');`
	if _, err := rawDB.ExecContext(ctx, legacySchema); err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// Opening with NewDuckDBEngine must run idempotent ALTER TABLE migrations without losing old rows.
	engine := newTestDuckDB(t, dbPath)

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 1 || spans[0].TraceID != "old-t" || spans[0].Attributes["k"] != "v" {
		t.Fatalf("legacy span lost or corrupted after migration: (%+v, %v)", spans, err)
	}
	metrics, err := engine.QueryMetrics(ctx, QueryParams{})
	if err != nil || len(metrics) != 1 || metrics[0].Name != "legacy.metric" || metrics[0].Value != 7.5 {
		t.Fatalf("legacy metric lost or corrupted after migration: (%+v, %v)", metrics, err)
	}
	logs, err := engine.QueryLogs(ctx, QueryParams{})
	if err != nil || len(logs) != 1 || logs[0].Body != "legacy log" {
		t.Fatalf("legacy log lost or corrupted after migration: (%+v, %v)", logs, err)
	}

	// Appending new full-fidelity records into the migrated table must succeed.
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "new-t", SpanID: "new-s", ServiceName: "legacy-svc", Name: "new-op",
			StartTime: now, EndTime: now.Add(time.Millisecond), DurationMs: 1,
			StatusMessage: "migrated-ok",
			Events:        []ingest.SpanEvent{{Timestamp: now, Name: "ev"}},
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "new.hist", ServiceName: "legacy-svc", Type: "histogram", Timestamp: now, Value: 2,
			Histogram: &ingest.HistogramData{Count: 1, ExplicitBounds: []float64{5}, BucketCounts: []uint64{1, 0}},
		}},
		Logs: []ingest.LogRecord{{
			Timestamp: now, ServiceName: "legacy-svc", Severity: "WARN", SeverityNumber: 13, Body: "new log", EventName: "ev.warn",
		}},
	}); err != nil {
		t.Fatalf("FlushBatch after migration: %v", err)
	}

	spans, err = engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 2 || spans[0].StatusMessage != "migrated-ok" || len(spans[0].Events) != 1 {
		t.Fatalf("post-migration QuerySpans mismatch: (%+v, %v)", spans, err)
	}

	// Reopening a second time must remain idempotent.
	if err := engine.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	engine2 := newTestDuckDB(t, dbPath)
	spans2, err := engine2.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans2) != 2 {
		t.Fatalf("second reopen QuerySpans = (%+v, %v)", spans2, err)
	}
}

func TestBuildS3SecretSQLAndEndpointTLS(t *testing.T) {
	t.Run("https endpoint and vhost style", func(t *testing.T) {
		sqlStr, err := BuildS3SecretSQL(config.S3Config{
			Endpoint:        "https://t3.storageapi.dev/",
			Bucket:          "my-bucket",
			Region:          "auto",
			AccessKeyID:     "tid_'key",
			SecretAccessKey: "tsec_'val",
			ForcePathStyle:  false,
		})
		if err != nil {
			t.Fatalf("BuildS3SecretSQL: %v", err)
		}
		for _, want := range []string{
			"CREATE OR REPLACE SECRET duckparq_s3",
			"TYPE S3",
			"KEY_ID 'tid_''key'",
			"SECRET 'tsec_''val'",
			"REGION 'auto'",
			"ENDPOINT 't3.storageapi.dev'",
			"USE_SSL true",
			"URL_STYLE 'vhost'",
		} {
			if !strings.Contains(sqlStr, want) {
				t.Fatalf("expected %q in SQL:\n%s", want, sqlStr)
			}
		}
	})

	t.Run("http minio endpoint and path style", func(t *testing.T) {
		sqlStr, err := BuildS3SecretSQL(config.S3Config{
			Endpoint:        "http://minio:9000",
			Bucket:          "duckparq",
			AccessKeyID:     "minioadmin",
			SecretAccessKey: "minioadmin",
			ForcePathStyle:  true,
		})
		if err != nil {
			t.Fatalf("BuildS3SecretSQL: %v", err)
		}
		for _, want := range []string{
			"REGION 'auto'",
			"ENDPOINT 'minio:9000'",
			"USE_SSL false",
			"URL_STYLE 'path'",
		} {
			if !strings.Contains(sqlStr, want) {
				t.Fatalf("expected %q in SQL:\n%s", want, sqlStr)
			}
		}
	})

	t.Run("aws s3 without custom endpoint", func(t *testing.T) {
		sqlStr, err := BuildS3SecretSQL(config.S3Config{
			Bucket:          "aws-bucket",
			Region:          "us-east-1",
			AccessKeyID:     "akia",
			SecretAccessKey: "secret",
		})
		if err != nil {
			t.Fatalf("BuildS3SecretSQL: %v", err)
		}
		if strings.Contains(sqlStr, "ENDPOINT") {
			t.Fatalf("did not expect ENDPOINT for default AWS S3:\n%s", sqlStr)
		}
		if !strings.Contains(sqlStr, "REGION 'us-east-1'") || !strings.Contains(sqlStr, "URL_STYLE 'vhost'") {
			t.Fatalf("unexpected AWS secret SQL:\n%s", sqlStr)
		}
	})
}

func TestBuildSignalQuerySQLAndHivePruning(t *testing.T) {
	start := time.Date(2026, 12, 9, 23, 15, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 1, 45, 0, 0, time.UTC)

	hotSQL, hotArgs, err := buildSignalQuerySQL(ingest.SignalTraces, QueryParams{
		Service: "orders",
		TraceID: "tr-1",
		Start:   start,
		End:     end,
		Limit:   50,
	}, "")
	if err != nil {
		t.Fatalf("buildSignalQuerySQL(hot): %v", err)
	}
	if strings.Contains(hotSQL, "read_parquet") {
		t.Fatalf("hot query should not invoke read_parquet:\n%s", hotSQL)
	}
	if !strings.Contains(hotSQL, "service_name = ?") || !strings.Contains(hotSQL, "trace_id = ?") || len(hotArgs) != 5 {
		t.Fatalf("unexpected hot SQL/args: sql=%s args=%v", hotSQL, hotArgs)
	}

	fedSQL, fedArgs, err := buildSignalQuerySQL(ingest.SignalTraces, QueryParams{
		Service: "orders",
		TraceID: "tr-1",
		Start:   start,
		End:     end,
		Limit:   50,
	}, "s3://bucket/telemetry/traces/dt=*/hr=*/*.parquet")
	if err != nil {
		t.Fatalf("buildSignalQuerySQL(federated): %v", err)
	}
	for _, want := range []string{
		"UNION BY NAME",
		"read_parquet('s3://bucket/telemetry/traces/dt=*/hr=*/*.parquet', hive_partitioning=true, union_by_name=true, hive_types={'dt': 'VARCHAR', 'hr': 'VARCHAR'})",
		"dt >= ?",
		"(dt > ? OR hr = ? OR hr >= ?)",
		"dt <= ?",
		"(dt < ? OR hr = ? OR hr <= ?)",
	} {
		if !strings.Contains(fedSQL, want) {
			t.Fatalf("expected %q in federated SQL:\n%s", want, fedSQL)
		}
	}
	// Verify Hive partition bounds are UTC 2026-12-09 hr 23 -> 2026-12-10 hr 01.
	foundStartDate, foundStartHr, foundEndDate, foundEndHr := false, false, false, false
	for _, a := range fedArgs {
		switch a {
		case "2026-12-09":
			foundStartDate = true
		case "23":
			foundStartHr = true
		case "2026-12-10":
			foundEndDate = true
		case "01":
			foundEndHr = true
		}
	}
	if !foundStartDate || !foundStartHr || !foundEndDate || !foundEndHr {
		t.Fatalf("missing expected hive partition args in %v", fedArgs)
	}
}

func TestDuckDBEngineFederatedHotAndColdQueries(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 1, 30, 0, 0, time.UTC)
	coldRoot := t.TempDir()
	prefix := "telemetry"
	coldPrefixDir := filepath.Join(coldRoot, prefix)

	engine, err := NewDuckDBEngineWithOptions(":memory:", DuckDBOptions{
		HotRetention: 90 * time.Minute,
		ColdRoot:     coldPrefixDir,
		NowFunc:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	if !engine.ColdQueryReady() {
		t.Fatal("expected ColdQueryReady() true with ColdRoot set")
	}

	// 1. Queries spanning cold tier succeed cleanly when zero Parquet files exist yet.
	if spans, err := engine.QuerySpans(ctx, QueryParams{Start: now.Add(-4 * time.Hour)}); err != nil || len(spans) != 0 {
		t.Fatalf("cold query on empty store = (%+v, %v), want ([], nil)", spans, err)
	}
	if svcs, err := engine.Services(ctx); err != nil || len(svcs) != 0 {
		t.Fatalf("Services on empty cold store = (%+v, %v), want ([], nil)", svcs, err)
	}

	// Seed cold Parquet partitions across UTC midnight boundary (2026-12-09 22:15Z, 23:45Z)
	// plus an overlapping closed-hour hot-retention row (2026-12-10 00:10Z) and a legacy pre-#16 Parquet file.
	tsDay1H22 := time.Date(2026, 12, 9, 22, 15, 0, 0, time.UTC)
	tsDay1H23 := time.Date(2026, 12, 9, 23, 45, 0, 0, time.UTC)
	tsHotArchived := time.Date(2026, 12, 10, 0, 10, 0, 0, time.UTC)
	tsHotOnly := time.Date(2026, 12, 10, 1, 25, 0, 0, time.UTC)

	store := newFakeObjectStore()
	flusher := NewParquetFlusherWithRetention(engine, store, prefix, 90*time.Minute)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-23", SpanID: "sp-23", ServiceName: "cold-svc", Name: "midnight-before", StartTime: tsDay1H23, EndTime: tsDay1H23.Add(time.Millisecond), DurationMs: 1, StatusCode: "OK"},
			{TraceID: "tr-hot-arch", SpanID: "sp-hot-arch", ServiceName: "shared-svc", Name: "overlap", StartTime: tsHotArchived, EndTime: tsHotArchived.Add(time.Millisecond), DurationMs: 2, StatusCode: "OK", StatusMessage: "all good"},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "cpu.load", ServiceName: "cold-svc", Type: "gauge", Timestamp: tsDay1H23, Value: 0.75},
			{Name: "mem.used", ServiceName: "shared-svc", Type: "gauge", Timestamp: tsHotArchived, Value: 512},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tsDay1H23, ServiceName: "cold-svc", Severity: "ERROR", Body: "cold error", TraceID: "tr-23"},
			{Timestamp: tsHotArchived, ServiceName: "shared-svc", Severity: "WARN", Body: "hot archived warn", TraceID: "tr-hot-arch"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("FlushOnce: %v", err)
	}
	for k, data := range store.objects {
		dst := filepath.Join(coldRoot, filepath.FromSlash(k))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dst, err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", dst, err)
		}
	}

	// Add an unexported hot-only span for a hot-only service.
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-hot-only", SpanID: "sp-hot-only", ServiceName: "hot-svc", Name: "live", StartTime: tsHotOnly, EndTime: tsHotOnly.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "cpu.load", ServiceName: "hot-svc", Type: "gauge", Timestamp: tsHotOnly, Value: 0.25},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tsHotOnly, ServiceName: "hot-svc", Severity: "INFO", Body: "live log", TraceID: "tr-hot-only"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch(hot-only): %v", err)
	}

	// Write a legacy 12/8/8-column Parquet file (pre-#16 schema) into dt=2026-12-09/hr=22
	// to verify union_by_name=true reads old Parquet files alongside newer schema files.
	legacyDB := openRawDuckDB(t, ":memory:")
	legacyTracesPath := filepath.Join(coldPrefixDir, "traces", "dt=2026-12-09", "hr=22", "legacy.parquet")
	legacyMetricsPath := filepath.Join(coldPrefixDir, "metrics", "dt=2026-12-09", "hr=22", "legacy.parquet")
	legacyLogsPath := filepath.Join(coldPrefixDir, "logs", "dt=2026-12-09", "hr=22", "legacy.parquet")
	for _, p := range []string{legacyTracesPath, legacyMetricsPath, legacyLogsPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir legacy: %v", err)
		}
	}
	if _, err := legacyDB.ExecContext(ctx, `
COPY (SELECT 'tr-legacy' AS trace_id, 'sp-legacy' AS span_id, '' AS parent_span_id, 'legacy-svc' AS service_name, 'old-schema' AS name, 'SERVER' AS kind, TIMESTAMP '2026-12-09 22:15:00' AS start_time, TIMESTAMP '2026-12-09 22:15:01' AS end_time, 1000.0 AS duration_ms, 'OK' AS status_code, '{}' AS attributes) TO '`+legacyTracesPath+`' (FORMAT PARQUET, COMPRESSION ZSTD);
COPY (SELECT 'legacy.metric' AS name, 'legacy-svc' AS service_name, 'gauge' AS type, TIMESTAMP '2026-12-09 22:15:00' AS timestamp, 9.5 AS value, '1' AS unit, '{}' AS attributes) TO '`+legacyMetricsPath+`' (FORMAT PARQUET, COMPRESSION ZSTD);
COPY (SELECT TIMESTAMP '2026-12-09 22:15:00' AS timestamp, 'legacy-svc' AS service_name, 'INFO' AS severity, 'legacy cold log' AS body, 'tr-legacy' AS trace_id, 'sp-legacy' AS span_id, '{}' AS attributes) TO '`+legacyLogsPath+`' (FORMAT PARQUET, COMPRESSION ZSTD);
`); err != nil {
		t.Fatalf("write legacy parquet files: %v", err)
	}

	// 2. Hot-only fast path (start inside HotRetention=90m): must NOT return cold-only rows.
	hotOnlySpans, err := engine.QuerySpans(ctx, QueryParams{Start: now.Add(-85 * time.Minute), End: now})
	if err != nil {
		t.Fatalf("QuerySpans(hot window): %v", err)
	}
	if len(hotOnlySpans) != 2 || hotOnlySpans[0].SpanID != "sp-hot-only" || hotOnlySpans[1].SpanID != "sp-hot-arch" {
		t.Fatalf("unexpected hot-window spans: %+v", hotOnlySpans)
	}

	// 3. Federated query across [22:00Z .. 01:30Z]: returns all 4 spans WITHOUT duplicating sp-hot-arch!
	allSpans, err := engine.QuerySpans(ctx, QueryParams{Start: tsDay1H22.Add(-5 * time.Minute), End: now})
	if err != nil {
		t.Fatalf("QuerySpans(federated): %v", err)
	}
	if len(allSpans) != 4 {
		t.Fatalf("expected 4 deduplicated spans across hot+cold+legacy, got %d: %+v", len(allSpans), allSpans)
	}
	wantIDs := []string{"sp-hot-only", "sp-hot-arch", "sp-23", "sp-legacy"}
	for i, id := range wantIDs {
		if allSpans[i].SpanID != id {
			t.Fatalf("span[%d] = %q, want %q (all=%+v)", i, allSpans[i].SpanID, id, allSpans)
		}
	}

	// 4. Signal-specific filters across hot + cold.
	trFiltered, err := engine.QuerySpans(ctx, QueryParams{Start: tsDay1H22.Add(-time.Minute), TraceID: "tr-23"})
	if err != nil || len(trFiltered) != 1 || trFiltered[0].SpanID != "sp-23" {
		t.Fatalf("TraceID filter across cold = (%+v, %v)", trFiltered, err)
	}
	mFiltered, err := engine.QueryMetrics(ctx, QueryParams{Start: tsDay1H22.Add(-time.Minute), MetricName: "cpu.load"})
	if err != nil || len(mFiltered) != 2 {
		t.Fatalf("MetricName filter across hot+cold = (%+v, %v)", mFiltered, err)
	}
	lFiltered, err := engine.QueryLogs(ctx, QueryParams{Start: tsDay1H22.Add(-time.Minute), Severity: "error"})
	if err != nil || len(lFiltered) != 1 || lFiltered[0].Body != "cold error" {
		t.Fatalf("Severity filter across cold = (%+v, %v)", lFiltered, err)
	}

	// 5. Partition-pruned window [23:00Z .. 00:00Z] returns only hr=23 row.
	prunedSpans, err := engine.QuerySpans(ctx, QueryParams{
		Start: time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	})
	if err != nil || len(prunedSpans) != 1 || prunedSpans[0].SpanID != "sp-23" {
		t.Fatalf("partition-pruned query = (%+v, %v)", prunedSpans, err)
	}

	// 6. Services discovery across hot + cold vs hot-window-only.
	allServices, err := engine.Services(ctx)
	if err != nil {
		t.Fatalf("Services(): %v", err)
	}
	wantAllSvcs := []string{"cold-svc", "hot-svc", "legacy-svc", "shared-svc"}
	if !reflect.DeepEqual(allServices, wantAllSvcs) {
		t.Fatalf("Services() = %v, want %v", allServices, wantAllSvcs)
	}
	hotServices, err := engine.ServicesWithParams(ctx, QueryParams{Start: now.Add(-85 * time.Minute), End: now})
	if err != nil {
		t.Fatalf("ServicesWithParams(hot): %v", err)
	}
	wantHotSvcs := []string{"hot-svc", "shared-svc"}
	if !reflect.DeepEqual(hotServices, wantHotSvcs) {
		t.Fatalf("ServicesWithParams(hot) = %v, want %v", hotServices, wantHotSvcs)
	}
}

func TestDuckDBEngineQueriesCompactedDayWithMidDayRange(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 3, 30, 0, 0, time.UTC)
	coldRoot := t.TempDir()
	prefix := "telemetry"
	coldPrefixDir := filepath.Join(coldRoot, prefix)

	engine, err := NewDuckDBEngineWithOptions(":memory:", DuckDBOptions{
		HotRetention: time.Hour,
		ColdRoot:     coldPrefixDir,
		NowFunc:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	store := newLocalTestStore(coldRoot)
	flusher := NewParquetFlusherWithRetention(engine, store, prefix, time.Hour)
	compactor := NewParquetCompactor(store, prefix)

	tsDay0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	tsDay1Early := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	tsDay1Mid := time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC)
	tsDay1Late := time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)
	tsDay2Cold := time.Date(2026, 12, 10, 1, 15, 0, 0, time.UTC)
	tsDay2Hot := time.Date(2026, 12, 10, 3, 15, 0, 0, time.UTC)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-d0", SpanID: "sp-d0", ServiceName: "svc-d0", Name: "d0", StartTime: tsDay0, EndTime: tsDay0.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-d1e", SpanID: "sp-d1e", ServiceName: "svc-d1-early", Name: "d1e", StartTime: tsDay1Early, EndTime: tsDay1Early.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-d1m", SpanID: "sp-d1m", ServiceName: "svc-d1-mid", Name: "d1m", StartTime: tsDay1Mid, EndTime: tsDay1Mid.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-d1l", SpanID: "sp-d1l", ServiceName: "svc-d1-late", Name: "d1l", StartTime: tsDay1Late, EndTime: tsDay1Late.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-d2c", SpanID: "sp-d2c", ServiceName: "svc-d2-cold", Name: "d2c", StartTime: tsDay2Cold, EndTime: tsDay2Cold.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-d2h", SpanID: "sp-d2h", ServiceName: "svc-d2-hot", Name: "d2h", StartTime: tsDay2Hot, EndTime: tsDay2Hot.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "m.d1m", ServiceName: "svc-d1-mid", Type: "gauge", Timestamp: tsDay1Mid, Value: 42},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tsDay1Mid, ServiceName: "svc-d1-mid", Severity: "INFO", Body: "mid-day log"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("FlushOnce: %v", err)
	}
	if err := compactor.CompactCompletedDays(ctx, now); err != nil {
		t.Fatalf("CompactCompletedDays: %v", err)
	}

	// Mid-day query on compacted day 2026-12-09 (10:00..15:00) must include hr=all/day.parquet
	// and return only sp-d1m (not sp-d0, sp-d1e, sp-d1l, sp-d2c, sp-d2h).
	qStart := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	qEnd := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	midSpans, err := engine.QuerySpans(ctx, QueryParams{Start: qStart, End: qEnd})
	if err != nil {
		t.Fatalf("QuerySpans(mid-day compacted): %v", err)
	}
	if len(midSpans) != 1 || midSpans[0].SpanID != "sp-d1m" {
		t.Fatalf("mid-day compacted spans = %+v, want only sp-d1m", midSpans)
	}

	midMetrics, err := engine.QueryMetrics(ctx, QueryParams{Start: qStart, End: qEnd})
	if err != nil || len(midMetrics) != 1 || midMetrics[0].Name != "m.d1m" {
		t.Fatalf("mid-day compacted metrics = (%+v, %v), want [m.d1m]", midMetrics, err)
	}
	midLogs, err := engine.QueryLogs(ctx, QueryParams{Start: qStart, End: qEnd})
	if err != nil || len(midLogs) != 1 || midLogs[0].Body != "mid-day log" {
		t.Fatalf("mid-day compacted logs = (%+v, %v), want [mid-day log]", midLogs, err)
	}

	midSvcs, err := engine.ServicesWithParams(ctx, QueryParams{Start: qStart, End: qEnd})
	if err != nil || !reflect.DeepEqual(midSvcs, []string{"svc-d1-mid"}) {
		t.Fatalf("mid-day compacted ServicesWithParams = (%v, %v), want [svc-d1-mid]", midSvcs, err)
	}

	// Full query across compacted days (hr=all) + uncompacted hourly day + hot DuckDB returns all 6 spans.
	allSpans, err := engine.QuerySpans(ctx, QueryParams{Start: tsDay0.Add(-time.Hour), End: now})
	if err != nil || len(allSpans) != 6 {
		t.Fatalf("full federated spans across compacted+hourly+hot = (%d, %v), want 6", len(allSpans), err)
	}
}

type localTestStore struct {
	root string
}

func newLocalTestStore(root string) *localTestStore {
	return &localTestStore{root: root}
}

func (s *localTestStore) PutObject(_ context.Context, key string, body io.Reader, _ int64) error {
	dst := filepath.Join(s.root, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

func (s *localTestStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(s.root, filepath.FromSlash(key)))
}

func (s *localTestStore) ListObjects(_ context.Context, prefix string) ([]ObjectInfo, error) {
	var out []ObjectInfo
	err := filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if prefix != "" && !strings.HasPrefix(key, prefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, ObjectInfo{Key: key, Size: info.Size()})
		return nil
	})
	return out, err
}

func (s *localTestStore) DeleteObject(_ context.Context, key string) error {
	err := os.Remove(filepath.Join(s.root, filepath.FromSlash(key)))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func TestDuckDBEngineServicesWhenOnlyOneColdSignalHasFiles(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	coldRoot := t.TempDir()

	engine, err := NewDuckDBEngineWithOptions(":memory:", DuckDBOptions{
		HotRetention: time.Hour,
		ColdRoot:     coldRoot,
		NowFunc:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	// Only traces has a cold Parquet file; metrics and logs have zero cold files.
	traceDir := filepath.Join(coldRoot, "traces", "dt=2026-12-09", "hr=05")
	if err := os.MkdirAll(traceDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw := openRawDuckDB(t, ":memory:")
	pqPath := filepath.Join(traceDir, "only-trace.parquet")
	if _, err := raw.ExecContext(ctx, `COPY (SELECT 't1' AS trace_id, 's1' AS span_id, '' AS parent_span_id, 'traces-only-cold' AS service_name, 'op' AS name, 'SERVER' AS kind, TIMESTAMP '2026-12-09 05:00:00' AS start_time, TIMESTAMP '2026-12-09 05:00:01' AS end_time, 1000.0 AS duration_ms, 'OK' AS status_code, '{}' AS attributes) TO '`+pqPath+`' (FORMAT PARQUET)`); err != nil {
		t.Fatalf("write cold trace parquet: %v", err)
	}

	svcs, err := engine.Services(ctx)
	if err != nil {
		t.Fatalf("Services(): %v", err)
	}
	if !reflect.DeepEqual(svcs, []string{"traces-only-cold"}) {
		t.Fatalf("Services() = %v, want [traces-only-cold]", svcs)
	}
}

func TestDuckDBEngineS3OfflineGracefulFallback(t *testing.T) {
	ctx := t.Context()
	engine, err := NewDuckDBEngineWithOptions(":memory:", DuckDBOptions{
		HotRetention: time.Hour,
		S3: config.S3Config{
			Endpoint:        "http://127.0.0.1:9000",
			Bucket:          "test-bucket",
			Region:          "auto",
			AccessKeyID:     "key",
			SecretAccessKey: "secret",
			Prefix:          "telemetry",
			ForcePathStyle:  true,
		},
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions must not fail offline: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	now := time.Now().UTC()
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "tr-local", SpanID: "sp-local", ServiceName: "local-svc", Name: "op",
		StartTime: now, EndTime: now.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans: %v", err)
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{Start: now.Add(-time.Minute)})
	if err != nil || len(spans) != 1 || spans[0].SpanID != "sp-local" {
		t.Fatalf("hot query failed under S3 config: (%+v, %v)", spans, err)
	}
}
