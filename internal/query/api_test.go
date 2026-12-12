package query

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/diagnostics"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

func TestHandleServicesRecordsAllStages(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Spans: []ingest.Span{{
		TraceID: "trace", SpanID: "span", ServiceName: "orders",
		StartTime: now, EndTime: now.Add(time.Millisecond),
	}}}); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(engine, false, testRegistry(t))
	trace := diagnostics.NewTrace()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services?service=orders", nil)
	req = req.WithContext(diagnostics.WithTrace(req.Context(), trace))
	rec := httptest.NewRecorder()
	api.HandleServices(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	stages := trace.Snapshot().Stages
	for _, stage := range []string{
		diagnostics.StageQueryParams,
		diagnostics.StageRegistry,
		diagnostics.StageMerge,
		diagnostics.StageResponse,
	} {
		if stages[stage].Count != 1 {
			t.Fatalf("%s timing = %+v", stage, stages[stage])
		}
	}
}

func TestAPIStatsReportsPoolsAndStorageDiagnostics(t *testing.T) {
	metadata, err := auth.NewSQLiteStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metadata.Close() })
	registry, err := tags.NewRegistry(metadata.DB())
	if err != nil {
		t.Fatal(err)
	}
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:    filepath.Join(t.TempDir(), "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	api := NewAPI(engine, false, registry)
	api.SetPoolStats("metadata", metadata)
	api.SetPoolStats("duckdb", engine)
	api.SetStorageDiagnostics(engine)
	rec := doQuery(t, api.HandleStats, "/api/v1/stats")
	var out struct {
		Pools   map[string]diagnostics.PoolSnapshot `json:"pools"`
		Storage storage.EngineDiagnostics           `json:"storage"`
	}
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	for _, name := range []string{"metadata", "duckdb"} {
		pool, ok := out.Pools[name]
		if !ok || pool.Gauges.Open == 0 {
			t.Fatalf("%s pool = %+v", name, pool)
		}
	}
	if out.Storage.Pool.Gauges.Open == 0 {
		t.Fatalf("storage diagnostics = %+v", out.Storage)
	}

	health := doQuery(t, api.HandleHealth, "/api/v1/health")
	var healthBody map[string]any
	mustUnmarshal(t, health.Body.Bytes(), &healthBody)
	if _, exposed := healthBody["pools"]; exposed {
		t.Fatalf("unauthenticated health exposed pool diagnostics: %+v", healthBody)
	}
}

func TestStorageReadErrorDistinguishesTimeout(t *testing.T) {
	rec := httptest.NewRecorder()
	storageReadError(rec, context.DeadlineExceeded)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout status = %d, want %d", rec.Code, http.StatusGatewayTimeout)
	}

	rec = httptest.NewRecorder()
	storageReadError(rec, errors.New("internal failure"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}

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

func TestAPILogSearchContract(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	engine := storage.NewMemoryStubEngine()
	traceID := "0123456789abcdef0123456789abcdef"
	spanID := "0123456789abcdef"
	if err := engine.InsertLogs(t.Context(), []ingest.LogRecord{
		{Timestamp: now.Add(-time.Minute), ServiceName: "checkout", Severity: "ERROR", Body: "failed 100%", TraceID: traceID, SpanID: spanID, EventName: "exception", Attributes: map[string]string{"tenant": "acme"}},
		{Timestamp: now.Add(-time.Minute), ServiceName: "checkout", Severity: "ERROR", Body: "failed 100%", TraceID: traceID, SpanID: spanID, EventName: "exception", Attributes: map[string]string{"tenant": "acme"}},
	}); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	api.nowFunc = func() time.Time { return now }

	searchURL := "/api/v1/logs/search?q=100%25&service=checkout&severity=error&trace_id=" + traceID +
		"&span_id=" + spanID + "&event_name=exception&attribute_key=tenant&attribute_value=acme&limit=1"
	firstRec := doQuery(t, api.HandleLogSearch, searchURL)
	if firstRec.Code != http.StatusOK {
		t.Fatalf("first page status = %d: %s", firstRec.Code, firstRec.Body.String())
	}
	var first LogSearchResponse
	mustUnmarshal(t, firstRec.Body.Bytes(), &first)
	if first.Count != 1 || first.NextCursor == "" || !first.Start.Equal(now.Add(-24*time.Hour)) || !first.End.Equal(now) {
		t.Fatalf("unexpected first page: %+v", first)
	}

	secondRec := doQuery(t, api.HandleLogSearch, searchURL+"&cursor="+url.QueryEscape(first.NextCursor))
	if secondRec.Code != http.StatusOK {
		t.Fatalf("second page status = %d: %s", secondRec.Code, secondRec.Body.String())
	}
	var second LogSearchResponse
	mustUnmarshal(t, secondRec.Body.Bytes(), &second)
	if second.Count != 1 || second.NextCursor != "" || second.Logs[0].ID == first.Logs[0].ID {
		t.Fatalf("unexpected final page: %+v", second)
	}

	for _, invalid := range []string{
		"/api/v1/logs/search?limit=0",
		"/api/v1/logs/search?start=" + now.Add(-31*24*time.Hour).Format(time.RFC3339),
		"/api/v1/logs/search?trace_id=bad",
		"/api/v1/logs/search?span_id=bad",
		"/api/v1/logs/search?attribute_key=tenant",
		"/api/v1/logs/search?cursor=bad",
		"/api/v1/logs/search?cursor=" + url.QueryEscape(first.NextCursor) + "&service=other",
	} {
		rec := doQuery(t, api.HandleLogSearch, invalid)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, body = %s", invalid, rec.Code, rec.Body.String())
		}
	}

	legacy := doQuery(t, api.HandleLogs, "/api/v1/logs?severity=error&service=checkout")
	var raw struct {
		Logs  []ingest.LogRecord `json:"logs"`
		Count int                `json:"count"`
	}
	mustUnmarshal(t, legacy.Body.Bytes(), &raw)
	if legacy.Code != http.StatusOK || raw.Count != 2 || len(raw.Logs) != 2 {
		t.Fatalf("legacy response changed: %d %+v", legacy.Code, raw)
	}
}

func TestAPILogSearchMultipleSeverities(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	engine := storage.NewMemoryStubEngine()
	var records []ingest.LogRecord
	for i, severity := range []string{"TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL", ""} {
		for _, service := range []string{"checkout", "worker"} {
			records = append(records, ingest.LogRecord{
				Timestamp: now.Add(-time.Duration(i+1) * time.Minute), ServiceName: service, Severity: severity, Body: "entry",
			})
		}
	}
	if err := engine.InsertLogs(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	api.nowFunc = func() time.Time { return now }

	search := func(query string) LogSearchResponse {
		t.Helper()
		rec := doQuery(t, api.HandleLogSearch, "/api/v1/logs/search?limit=100"+query)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", query, rec.Code, rec.Body.String())
		}
		var out LogSearchResponse
		mustUnmarshal(t, rec.Body.Bytes(), &out)
		return out
	}
	severities := func(out LogSearchResponse) map[string]int {
		counts := map[string]int{}
		for _, log := range out.Logs {
			counts[log.Severity]++
		}
		return counts
	}

	mixed := search("&service=checkout&severity=debug&severity=%20ERROR%20&severity=Debug")
	if got := severities(mixed); mixed.Count != 2 || got["DEBUG"] != 1 || got["ERROR"] != 1 {
		t.Fatalf("DEBUG+ERROR for checkout = %+v", mixed.Logs)
	}
	for _, log := range mixed.Logs {
		if log.ServiceName != "checkout" {
			t.Fatalf("service filter not intersected: %+v", log)
		}
	}

	defaults := search("&severity=INFO&severity=WARN&severity=ERROR&severity=FATAL")
	if got := severities(defaults); defaults.Count != 8 || got["TRACE"] != 0 || got["DEBUG"] != 0 || got[""] != 0 {
		t.Fatalf("INFO and above = %+v", got)
	}

	single := search("&severity=warn")
	if got := severities(single); single.Count != 2 || got["WARN"] != 2 {
		t.Fatalf("single severity = %+v", got)
	}

	for _, unrestricted := range []string{"", "&severity=", "&severity=%20"} {
		if out := search(unrestricted); out.Count != len(records) {
			t.Fatalf("%q count = %d, want %d", unrestricted, out.Count, len(records))
		}
	}

	page := doQuery(t, api.HandleLogSearch, "/api/v1/logs/search?limit=1&severity=ERROR&severity=DEBUG")
	var first LogSearchResponse
	mustUnmarshal(t, page.Body.Bytes(), &first)
	reordered := doQuery(t, api.HandleLogSearch, "/api/v1/logs/search?limit=1&severity=debug&severity=error&cursor="+url.QueryEscape(first.NextCursor))
	if reordered.Code != http.StatusOK {
		t.Fatalf("reordered severities cursor status = %d: %s", reordered.Code, reordered.Body.String())
	}
	changed := doQuery(t, api.HandleLogSearch, "/api/v1/logs/search?limit=1&severity=ERROR&cursor="+url.QueryEscape(first.NextCursor))
	if changed.Code != http.StatusBadRequest {
		t.Fatalf("changed severities cursor status = %d", changed.Code)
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
