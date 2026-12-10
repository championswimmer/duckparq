package query

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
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

	api := NewAPI(engine, true)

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

func TestAPIFederatedDuckDBColdAndHotEndToEnd(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
	coldRoot := t.TempDir()
	prefix := "telemetry"

	engine, err := storage.NewDuckDBEngineWithOptions(":memory:", storage.DuckDBOptions{
		HotRetention: time.Hour,
		ColdRoot:     filepath.Join(coldRoot, prefix),
		NowFunc:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	// Local directory ObjectStore writing Parquet files where DuckDB's ColdRoot reads them.
	store := &localDirStore{root: coldRoot}
	flusher := storage.NewParquetFlusherWithRetention(engine, store, prefix, time.Hour)

	oldTS := now.Add(-2 * time.Hour)    // 12:30Z -> pruned from DuckDB after upload
	recentTS := now.Add(-15 * time.Minute) // 14:15Z -> archived & kept hot in DuckDB

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-cold", SpanID: "sp-cold", ServiceName: "cold-svc", Name: "old-op", StartTime: oldTS, EndTime: oldTS.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-hot", SpanID: "sp-hot", ServiceName: "hot-svc", Name: "new-op", StartTime: recentTS, EndTime: recentTS.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "cpu", ServiceName: "cold-svc", Type: "gauge", Timestamp: oldTS, Value: 10},
			{Name: "cpu", ServiceName: "hot-svc", Type: "gauge", Timestamp: recentTS, Value: 20},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: oldTS, ServiceName: "cold-svc", Severity: "ERROR", Body: "cold err", TraceID: "tr-cold"},
			{Timestamp: recentTS, ServiceName: "hot-svc", Severity: "INFO", Body: "hot ok", TraceID: "tr-hot"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}

	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("FlushOnce: %v", err)
	}

	api := NewAPI(engine, true)

	// 1. Default /api/v1/traces (hot-only) still returns recent (<1h) hot row without cold-only pruned row.
	hotRec := doQuery(t, api.HandleTraces, "/api/v1/traces")
	if hotRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/traces status = %d: %s", hotRec.Code, hotRec.Body.String())
	}
	var hotOut struct {
		Spans []ingest.Span `json:"spans"`
		Count int           `json:"count"`
	}
	mustUnmarshal(t, hotRec.Body.Bytes(), &hotOut)
	if hotOut.Count != 1 || hotOut.Spans[0].SpanID != "sp-hot" {
		t.Fatalf("expected only hot span without start/end, got %+v", hotOut)
	}

	// 2. Time-range query spanning cold + hot returns BOTH without duplicating recentTS!
	fedURL := "/api/v1/traces?start=" + oldTS.Add(-10*time.Minute).Format(time.RFC3339) + "&end=" + now.Format(time.RFC3339)
	fedRec := doQuery(t, api.HandleTraces, fedURL)
	if fedRec.Code != http.StatusOK {
		t.Fatalf("GET federated traces status = %d: %s", fedRec.Code, fedRec.Body.String())
	}
	var fedOut struct {
		Spans []ingest.Span `json:"spans"`
		Count int           `json:"count"`
	}
	mustUnmarshal(t, fedRec.Body.Bytes(), &fedOut)
	if fedOut.Count != 2 || fedOut.Spans[0].SpanID != "sp-hot" || fedOut.Spans[1].SpanID != "sp-cold" {
		t.Fatalf("expected [sp-hot, sp-cold], got %+v", fedOut)
	}

	// 3. /api/v1/services discovers both cold-svc and hot-svc.
	svcRec := doQuery(t, api.HandleServices, "/api/v1/services")
	if svcRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/services status = %d: %s", svcRec.Code, svcRec.Body.String())
	}
	var svcOut struct {
		Services []string `json:"services"`
	}
	mustUnmarshal(t, svcRec.Body.Bytes(), &svcOut)
	if len(svcOut.Services) != 2 || svcOut.Services[0] != "cold-svc" || svcOut.Services[1] != "hot-svc" {
		t.Fatalf("expected [cold-svc, hot-svc], got %+v", svcOut)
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

type localDirStore struct {
	root string
}

func (s *localDirStore) PutObject(_ context.Context, key string, body io.Reader, _ int64) error {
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

func (s *localDirStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(s.root, filepath.FromSlash(key)))
}

func (s *localDirStore) ListObjects(_ context.Context, _ string) ([]storage.ObjectInfo, error) {
	return nil, nil
}

func (s *localDirStore) DeleteObject(_ context.Context, _ string) error {
	return nil
}
