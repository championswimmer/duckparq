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
