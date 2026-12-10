package query

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

func TestAPIQueryFiltersAndTimestamps(t *testing.T) {
	ctx := t.Context()
	engine := storage.NewMemoryStubEngine()

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-old", SpanID: "sp-1", ServiceName: "orders", Name: "GET /a", StartTime: t1, EndTime: t1.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-mid", SpanID: "sp-2", ServiceName: "orders", Name: "GET /b", StartTime: t2, EndTime: t2.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-new", SpanID: "sp-3", ServiceName: "billing", Name: "POST /c", StartTime: t3, EndTime: t3.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "req.count", ServiceName: "orders", Type: "sum", Timestamp: t1, Value: 1},
			{Name: "req.latency", ServiceName: "orders", Type: "gauge", Timestamp: t2, Value: 42},
			{Name: "req.count", ServiceName: "billing", Type: "sum", Timestamp: t3, Value: 3},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: t1, ServiceName: "orders", Severity: "INFO", Body: "started", TraceID: "tr-old"},
			{Timestamp: t2, ServiceName: "orders", Severity: "ERROR", Body: "failed", TraceID: "tr-mid"},
			{Timestamp: t3, ServiceName: "billing", Severity: "WARN", Body: "retrying", TraceID: "tr-new"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	api := NewAPI(engine, true, testRegistry(t))

	t.Run("traces with RFC3339 start/end and trace_id", func(t *testing.T) {
		url := "/api/v1/traces?start=" + t2.Format(time.RFC3339) + "&end=" + t3.Format(time.RFC3339) + "&trace_id=tr-mid"
		rec := doQuery(t, api.HandleTraces, url)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Spans []ingest.Span `json:"spans"`
			Count int           `json:"count"`
		}
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if out.Count != 1 || out.Spans[0].SpanID != "sp-2" {
			t.Fatalf("unexpected traces output: %+v", out)
		}
	})

	t.Run("metrics with Unix seconds start/end and metric_name", func(t *testing.T) {
		url := "/api/v1/metrics?start=1796896800&end=1796904000&service=orders&metric_name=req.latency"
		rec := doQuery(t, api.HandleMetrics, url)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Metrics []ingest.MetricPoint `json:"metrics"`
			Count   int                  `json:"count"`
		}
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if out.Count != 1 || out.Metrics[0].Name != "req.latency" || out.Metrics[0].Value != 42 {
			t.Fatalf("unexpected metrics output: %+v", out)
		}
	})

	t.Run("logs with severity and trace_id", func(t *testing.T) {
		url := "/api/v1/logs?severity=error&service=orders"
		rec := doQuery(t, api.HandleLogs, url)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Logs  []ingest.LogRecord `json:"logs"`
			Count int                `json:"count"`
		}
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if out.Count != 1 || out.Logs[0].Body != "failed" {
			t.Fatalf("unexpected logs output: %+v", out)
		}
	})

	t.Run("services with start/end range", func(t *testing.T) {
		url := "/api/v1/services?start=" + t3.Format(time.RFC3339)
		rec := doQuery(t, api.HandleServices, url)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Services []string `json:"services"`
		}
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		if len(out.Services) != 1 || out.Services[0] != "billing" {
			t.Fatalf("unexpected services output: %+v", out)
		}
	})

	t.Run("validation errors return 400", func(t *testing.T) {
		badURLs := []string{
			"/api/v1/traces?start=not-a-time",
			"/api/v1/metrics?end=NaN",
			"/api/v1/logs?start=" + t3.Format(time.RFC3339) + "&end=" + t1.Format(time.RFC3339),
			"/api/v1/traces?limit=-1",
			"/api/v1/services?start=bad",
		}
		for _, u := range badURLs {
			var h http.HandlerFunc
			switch {
			case strings.HasPrefix(u, "/api/v1/metrics"):
				h = api.HandleMetrics
			case strings.HasPrefix(u, "/api/v1/logs"):
				h = api.HandleLogs
			case strings.HasPrefix(u, "/api/v1/services"):
				h = api.HandleServices
			default:
				h = api.HandleTraces
			}
			rec := doQuery(t, h, u)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("GET %s status = %d, want 400 (body=%s)", u, rec.Code, rec.Body.String())
			}
		}
	})
}

func TestAPIDuckLakeEndToEnd(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
	tmpDir := t.TempDir()

	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(tmpDir, "catalog.ducklake"),
		DataPath:    filepath.Join(tmpDir, "ducklake_data"),
		Retention:   24 * time.Hour,
		NowFunc:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	expiredTS := now.Add(-48 * time.Hour)
	recentTS := now.Add(-15 * time.Minute)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-expired", SpanID: "sp-expired", ServiceName: "legacy-svc", Name: "old-op", StartTime: expiredTS, EndTime: expiredTS.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-live", SpanID: "sp-live", ServiceName: "live-svc", Name: "new-op", StartTime: recentTS, EndTime: recentTS.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "cpu", ServiceName: "legacy-svc", Type: "gauge", Timestamp: expiredTS, Value: 10},
			{Name: "cpu", ServiceName: "live-svc", Type: "gauge", Timestamp: recentTS, Value: 20},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: expiredTS, ServiceName: "legacy-svc", Severity: "ERROR", Body: "expired err", TraceID: "tr-expired"},
			{Timestamp: recentTS, ServiceName: "live-svc", Severity: "INFO", Body: "live ok", TraceID: "tr-live"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	api := NewAPI(engine, false, testRegistry(t))

	// 1. Unfiltered /api/v1/traces returns both spans newest-first.
	allRec := doQuery(t, api.HandleTraces, "/api/v1/traces")
	if allRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/traces status = %d: %s", allRec.Code, allRec.Body.String())
	}
	var allOut struct {
		Spans []ingest.Span `json:"spans"`
		Count int           `json:"count"`
	}
	mustUnmarshal(t, allRec.Body.Bytes(), &allOut)
	if allOut.Count != 2 || allOut.Spans[0].SpanID != "sp-live" || allOut.Spans[1].SpanID != "sp-expired" {
		t.Fatalf("expected [sp-live, sp-expired], got %+v", allOut)
	}

	// 2. Time-bounded /api/v1/services limits discovery to the requested range.
	svcRangeURL := "/api/v1/services?start=" + now.Add(-time.Hour).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339)
	svcRangeRec := doQuery(t, api.HandleServices, svcRangeURL)
	if svcRangeRec.Code != http.StatusOK {
		t.Fatalf("GET time-bounded /api/v1/services status = %d: %s", svcRangeRec.Code, svcRangeRec.Body.String())
	}
	var svcOut struct {
		Services []string `json:"services"`
	}
	mustUnmarshal(t, svcRangeRec.Body.Bytes(), &svcOut)
	if len(svcOut.Services) != 1 || svcOut.Services[0] != "live-svc" {
		t.Fatalf("expected [live-svc] for recent window, got %+v", svcOut)
	}

	// 3. /api/v1/metrics and /api/v1/logs query DuckLake accurately.
	mRec := doQuery(t, api.HandleMetrics, "/api/v1/metrics?service=live-svc&metric_name=cpu")
	if mRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/metrics status = %d: %s", mRec.Code, mRec.Body.String())
	}
	var mOut struct {
		Metrics []ingest.MetricPoint `json:"metrics"`
		Count   int                  `json:"count"`
	}
	mustUnmarshal(t, mRec.Body.Bytes(), &mOut)
	if mOut.Count != 1 || mOut.Metrics[0].Value != 20 {
		t.Fatalf("unexpected metrics output: %+v", mOut)
	}

	lRec := doQuery(t, api.HandleLogs, "/api/v1/logs?severity=INFO&service=live-svc")
	if lRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/logs status = %d: %s", lRec.Code, lRec.Body.String())
	}
	var lOut struct {
		Logs  []ingest.LogRecord `json:"logs"`
		Count int                `json:"count"`
	}
	mustUnmarshal(t, lRec.Body.Bytes(), &lOut)
	if lOut.Count != 1 || lOut.Logs[0].Body != "live ok" {
		t.Fatalf("unexpected logs output: %+v", lOut)
	}

	// 4. Retention maintenance removes expired records and preserves recent data.
	report, err := engine.RunMaintenance(ctx, now)
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if report.SpansDeleted != 1 || report.MetricsDeleted != 1 || report.LogsDeleted != 1 {
		t.Fatalf("unexpected maintenance deletion counts: %+v", report)
	}

	svcAllRec := doQuery(t, api.HandleServices, "/api/v1/services")
	if svcAllRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/services after maintenance status = %d: %s", svcAllRec.Code, svcAllRec.Body.String())
	}
	mustUnmarshal(t, svcAllRec.Body.Bytes(), &svcOut)
	if len(svcOut.Services) != 1 || svcOut.Services[0] != "live-svc" {
		t.Fatalf("expected only [live-svc] after retention maintenance, got %+v", svcOut)
	}
}

func doQuery(t *testing.T, handler http.HandlerFunc, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func mustUnmarshal(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", string(raw), err)
	}
}

func testRegistry(t *testing.T) *tags.Registry {
	t.Helper()
	store, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	reg, err := tags.NewRegistry(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}
