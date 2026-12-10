package server

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/vmihailenco/msgpack/v5"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

// e2eObjectStore records uploaded Parquet keys in memory and mirrors them to a
// local directory so DuckDB's ColdRoot federation reads the exact archived objects.
type e2eObjectStore struct {
	mu      sync.Mutex
	rootDir string
	objects map[string][]byte
}

func newE2EObjectStore(rootDir string) *e2eObjectStore {
	return &e2eObjectStore{
		rootDir: rootDir,
		objects: make(map[string][]byte),
	}
}

func (s *e2eObjectStore) PutObject(_ context.Context, key string, body io.Reader, size int64) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if size >= 0 && int64(len(data)) != size {
		return fmt.Errorf("size mismatch: got %d, want %d", len(data), size)
	}

	dst := filepath.Join(s.rootDir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return err
	}

	s.mu.Lock()
	s.objects[key] = data
	s.mu.Unlock()
	return nil
}

func (s *e2eObjectStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(s.rootDir, filepath.FromSlash(key)))
}

func (s *e2eObjectStore) ListObjects(_ context.Context, prefix string) ([]storage.ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]storage.ObjectInfo, 0, len(s.objects))
	for k, v := range s.objects {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, storage.ObjectInfo{Key: k, Size: int64(len(v))})
		}
	}
	slices.SortFunc(out, func(a, b storage.ObjectInfo) int {
		return strings.Compare(a.Key, b.Key)
	})
	return out, nil
}

func (s *e2eObjectStore) DeleteObject(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.objects, key)
	s.mu.Unlock()
	if err := os.Remove(filepath.Join(s.rootDir, filepath.FromSlash(key))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

type e2eHarness struct {
	srv     *httptest.Server
	client  *http.Client
	engine  *storage.DuckDBEngine
	store   *e2eObjectStore
	flusher *storage.ParquetFlusher
	buffer  *ingest.Buffer
	authSvc *auth.Service
	now     time.Time
	prefix  string
}

func newE2EHarness(t *testing.T, now time.Time, hotRetention time.Duration, envKeys []string, corsOrigins []string) *e2eHarness {
	t.Helper()

	tmpDir := t.TempDir()
	coldRoot := filepath.Join(tmpDir, "s3")
	prefix := "telemetry"
	coldPrefixDir := filepath.Join(coldRoot, prefix)

	engine, err := storage.NewDuckDBEngineWithOptions(filepath.Join(tmpDir, "duckparq.duckdb"), storage.DuckDBOptions{
		HotRetention: hotRetention,
		ColdRoot:     coldPrefixDir,
		NowFunc:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckDBEngineWithOptions: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	if !engine.ColdQueryReady() {
		t.Fatal("expected ColdQueryReady() = true")
	}

	store := newE2EObjectStore(coldRoot)
	flusher := storage.NewParquetFlusherWithRetention(engine, store, prefix, hotRetention)
	buf := ingest.NewBufferWithMaxRecords(500, 10000, 25*time.Millisecond, engine)

	bgCtx, bgCancel := context.WithCancel(t.Context())
	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		_ = buf.Start(bgCtx)
	}()
	t.Cleanup(func() {
		bgCancel()
		bgWG.Wait()
	})

	authStore, err := auth.NewSQLiteStore(filepath.Join(tmpDir, "auth.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })

	authSvc := auth.NewService(authStore, time.Hour)
	authSvc.ConfigureIngestAuth(envKeys, true)

	otlp := ingest.NewOTLPHandler(buf)
	dd := ingest.NewDatadogHandler(buf)
	api := query.NewAPI(engine, true)
	api.SetIngestStats(buf)
	authHandler := auth.NewHandler(authSvc)

	handler := NewHandlerWithOptions(otlp, api, authHandler, Options{
		CORSAllowedOrigins: corsOrigins,
		Datadog:            dd,
	})

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &e2eHarness{
		srv:     srv,
		client:  srv.Client(),
		engine:  engine,
		store:   store,
		flusher: flusher,
		buffer:  buf,
		authSvc: authSvc,
		now:     now,
		prefix:  prefix,
	}
}

func (h *e2eHarness) doReq(t *testing.T, method, path string, body []byte, headers map[string]string, cookies ...*http.Cookie) (int, http.Header, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, h.srv.URL+path, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, path, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll %s %s: %v", method, path, err)
	}
	return resp.StatusCode, resp.Header, respBody
}

func (h *e2eHarness) doJSON(t *testing.T, method, path string, body []byte, headers map[string]string, cookies ...*http.Cookie) (int, map[string]any) {
	t.Helper()
	code, _, raw := h.doReq(t, method, path, body, headers, cookies...)
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal %s %s (%d): %v\nbody=%s", method, path, code, err, string(raw))
		}
	}
	return code, out
}

func TestE2ECollectionParityIngestAuthCORSAndParquetReadBack(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tsCold := now.Add(-3 * time.Hour)     // 2026-12-10 09:00 UTC -> exported & pruned
	tsHot := now.Add(-10 * time.Minute)   // 2026-12-10 11:50 UTC -> stays in hot DuckDB
	envKey := "dpq_env_parity_secret_01"

	h := newE2EHarness(t, now, time.Hour, []string{envKey}, []string{"https://browser-sdk.example.com"})

	// 1. Browser CORS preflight checks (allowed origin vs disallowed origin).
	preflightHeaders := map[string]string{
		"Origin":                         "https://browser-sdk.example.com",
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "Content-Type, Content-Encoding, Authorization, X-API-Key, DD-API-KEY, traceparent, tracestate, baggage",
	}
	code, hdr, _ := h.doReq(t, http.MethodOptions, "/v1/traces", nil, preflightHeaders)
	if code != http.StatusNoContent {
		t.Fatalf("CORS preflight status = %d, want 204", code)
	}
	if got := hdr.Get("Access-Control-Allow-Origin"); got != "https://browser-sdk.example.com" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want https://browser-sdk.example.com", got)
	}
	allowHeaders := hdr.Get("Access-Control-Allow-Headers")
	for _, want := range []string{"Content-Type", "Content-Encoding", "Authorization", "X-API-Key", "DD-API-KEY", "traceparent", "tracestate", "baggage"} {
		if !strings.Contains(allowHeaders, want) {
			t.Fatalf("Access-Control-Allow-Headers = %q, missing %q", allowHeaders, want)
		}
	}
	if hdr.Get("Access-Control-Max-Age") != "86400" {
		t.Fatalf("Access-Control-Max-Age = %q, want 86400", hdr.Get("Access-Control-Max-Age"))
	}

	badCode, badHdr, _ := h.doReq(t, http.MethodOptions, "/v1/traces", nil, map[string]string{
		"Origin":                        "https://untrusted.example.com",
		"Access-Control-Request-Method": "POST",
	})
	if badCode != http.StatusNoContent || badHdr.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed CORS preflight = (%d, %q), want (204, empty)", badCode, badHdr.Get("Access-Control-Allow-Origin"))
	}

	// 2. Admin TOFU setup + SQLite ingest key creation & revocation.
	setupReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.srv.URL+"/api/v1/auth/setup", strings.NewReader(`{"password":"e2e-admin-password-123"}`))
	if err != nil {
		t.Fatalf("NewRequest setup: %v", err)
	}
	setupResp, err := h.client.Do(setupReq)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/setup: %v", err)
	}
	_ = setupResp.Body.Close()
	if setupResp.StatusCode != http.StatusCreated {
		t.Fatalf("setup status = %d, want 201", setupResp.StatusCode)
	}
	adminCookies := setupResp.Cookies()
	if len(adminCookies) == 0 {
		t.Fatal("expected session cookie from setup")
	}

	createKey := func(name string) (id string, token string) {
		kCode, kBody := h.doJSON(t, http.MethodPost, "/api/v1/auth/ingest-keys", []byte(fmt.Sprintf(`{"name":%q}`, name)), map[string]string{
			"Content-Type": "application/json",
		}, adminCookies...)
		if kCode != http.StatusCreated {
			t.Fatalf("create ingest key %q = %d: %+v", name, kCode, kBody)
		}
		keyObj := kBody["key"].(map[string]any)
		return keyObj["id"].(string), kBody["token"].(string)
	}

	_, sqliteKey := createKey("e2e-active-key")
	revokedID, revokedKey := createKey("e2e-revoked-key")

	revCode, _, _ := h.doReq(t, http.MethodDelete, "/api/v1/auth/ingest-keys/"+revokedID, nil, nil, adminCookies...)
	if revCode != http.StatusOK {
		t.Fatalf("DELETE ingest key = %d, want 200", revCode)
	}

	// 3. Ingest auth parity: missing, invalid, and revoked keys all get 401 across OTLP & Datadog.
	unauthChecks := []struct {
		method  string
		path    string
		headers map[string]string
	}{
		{http.MethodPost, "/v1/traces", map[string]string{"Content-Type": "application/json"}},
		{http.MethodPost, "/v1/metrics", map[string]string{"Content-Type": "application/json", "Authorization": "Bearer wrong-token"}},
		{http.MethodPost, "/v1/logs", map[string]string{"Content-Type": "application/json", "X-API-Key": revokedKey}},
		{http.MethodGet, "/api/v1/validate", nil},
		{http.MethodGet, "/api/v1/validate", map[string]string{"DD-API-KEY": revokedKey}},
		{http.MethodGet, "/info", map[string]string{"DD-API-KEY": "invalid"}},
		{http.MethodPost, "/v0.4/traces", map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + revokedKey}},
		{http.MethodPost, "/api/v2/series", map[string]string{"Content-Type": "application/json", "DD-API-KEY": "invalid"}},
		{http.MethodPost, "/api/v1/series", map[string]string{"Content-Type": "application/json", "X-API-Key": revokedKey}},
		{http.MethodPost, "/api/v2/logs", map[string]string{"Content-Type": "application/json"}},
		{http.MethodPost, "/v1/input", map[string]string{"Content-Type": "application/json", "DD-API-KEY": revokedKey}},
		{http.MethodPost, "/v1/input/" + revokedKey, map[string]string{"Content-Type": "application/json"}},
	}
	for _, tc := range unauthChecks {
		status, _, body := h.doReq(t, tc.method, tc.path, []byte("{}"), tc.headers)
		if status != http.StatusUnauthorized {
			t.Fatalf("unauth/revoked %s %s = %d, want 401 (body=%s)", tc.method, tc.path, status, string(body))
		}
	}

	// Validate & /info succeed with both env key and SQLite key via DD-API-KEY, X-API-Key, and Bearer.
	for _, hdrs := range []map[string]string{
		{"DD-API-KEY": envKey},
		{"DD-API-KEY": sqliteKey},
		{"X-API-Key": sqliteKey},
		{"Authorization": "Bearer " + envKey},
	} {
		vCode, vBody := h.doJSON(t, http.MethodGet, "/api/v1/validate", nil, hdrs)
		if vCode != http.StatusOK || vBody["valid"] != true {
			t.Fatalf("GET /api/v1/validate (%v) = (%d, %+v)", hdrs, vCode, vBody)
		}
	}
	infoCode, infoBody := h.doJSON(t, http.MethodGet, "/info", nil, map[string]string{"DD-API-KEY": sqliteKey})
	if infoCode != http.StatusOK || infoBody["version"] != "duckparq" {
		t.Fatalf("GET /info = (%d, %+v)", infoCode, infoBody)
	}

	// 4. OTLP/HTTP traces (protobuf + gzip, JSON + zstd) with events & links.
	pbTraceID := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	pbSpanID := []byte{17, 18, 19, 20, 21, 22, 23, 24}
	linkedTraceID := []byte{170, 187, 204, 221, 238, 255, 0, 17, 34, 51, 68, 85, 102, 119, 136, 153}
	linkedSpanID := []byte{33, 34, 35, 36, 37, 38, 39, 40}

	tracePB, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: &resourcepb.Resource{
				Attributes: []*commonpb.KeyValue{
					kvStr("service.name", "otel-pb-orders"),
				},
			},
			ScopeSpans: []*tracepb.ScopeSpans{{
				Scope: &commonpb.InstrumentationScope{Name: "otel-go-tracer", Version: "1.30.0"},
				Spans: []*tracepb.Span{{
					TraceId:           pbTraceID,
					SpanId:            pbSpanID,
					TraceState:        "congo=t61rcWkgMzE",
					Name:              "POST /orders",
					Kind:              tracepb.Span_SPAN_KIND_SERVER,
					StartTimeUnixNano: uint64(tsCold.UnixNano()),
					EndTimeUnixNano:   uint64(tsCold.Add(45 * time.Millisecond).UnixNano()),
					Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "db deadlock"},
					Events: []*tracepb.Span_Event{{
						TimeUnixNano: uint64(tsCold.Add(20 * time.Millisecond).UnixNano()),
						Name:         "exception",
						Attributes: []*commonpb.KeyValue{
							kvStr("exception.type", "DeadlockError"),
							kvStr("exception.message", "tx aborted"),
						},
					}},
					Links: []*tracepb.Span_Link{{
						TraceId:    linkedTraceID,
						SpanId:     linkedSpanID,
						TraceState: "rojo=1",
						Attributes: []*commonpb.KeyValue{kvStr("link.reason", "retry")},
					}},
				}},
			}},
		}},
	})
	if err != nil {
		t.Fatalf("proto.Marshal trace: %v", err)
	}
	c, _, b := h.doReq(t, http.MethodPost, "/v1/traces", gzipBytes(t, tracePB), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "gzip",
		"Authorization":    "Bearer " + envKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/traces (pb+gzip) = %d: %s", c, string(b))
	}

	traceJSON := fmt.Sprintf(`{
		"resourceSpans": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "otel-json-payments"}}]},
			"scopeSpans": [{
				"scope": {"name": "otel-js-tracer", "version": "2.0.0"},
				"spans": [{
					"traceId": "AQEBAQEBAQEBAQEBAQEBAQ==",
					"spanId": "AgICAgICAgI=",
					"name": "authorize",
					"kind": 3,
					"startTimeUnixNano": "%d",
					"endTimeUnixNano": "%d",
					"status": {"code": 1},
					"events": [{"timeUnixNano": "%d", "name": "cache.miss"}],
					"links": [{"traceId": "qrvM3e7/ABEiM0RVZneImQ==", "spanId": "ISIjJCUmJyg="}]
				}]
			}]
		}]
	}`, tsCold.Add(time.Minute).UnixNano(), tsCold.Add(time.Minute+15*time.Millisecond).UnixNano(), tsCold.Add(time.Minute+5*time.Millisecond).UnixNano())
	c, _, b = h.doReq(t, http.MethodPost, "/v1/traces", zstdBytes(t, []byte(traceJSON)), map[string]string{
		"Content-Type":     "application/json",
		"Content-Encoding": "zstd",
		"X-API-Key":        sqliteKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/traces (json+zstd) = %d: %s", c, string(b))
	}

	// 5. OTLP/HTTP metrics: gauge, monotonic cumulative sum, histogram with buckets, and summary (protobuf + zlib deflate & JSON + plain).
	sumVal := 120.0
	minVal := 5.0
	maxVal := 60.0
	metricPB, err := proto.Marshal(&colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			Resource: &resourcepb.Resource{
				Attributes: []*commonpb.KeyValue{kvStr("service.name", "otel-pb-orders")},
			},
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Scope: &commonpb.InstrumentationScope{Name: "otel-go-meter", Version: "1.30.0"},
				Metrics: []*metricspb.Metric{
					{
						Name: "http.active_requests",
						Unit: "1",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: uint64(tsCold.UnixNano()),
								Value:        &metricspb.NumberDataPoint_AsInt{AsInt: 12},
							}},
						}},
					},
					{
						Name: "http.requests_total",
						Unit: "1",
						Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
							IsMonotonic:            true,
							DataPoints: []*metricspb.NumberDataPoint{{
								StartTimeUnixNano: uint64(tsCold.Add(-time.Minute).UnixNano()),
								TimeUnixNano:      uint64(tsCold.UnixNano()),
								Value:             &metricspb.NumberDataPoint_AsDouble{AsDouble: 420},
							}},
						}},
					},
					{
						Name: "http.duration_ms",
						Unit: "ms",
						Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
							DataPoints: []*metricspb.HistogramDataPoint{{
								StartTimeUnixNano: uint64(tsCold.Add(-time.Minute).UnixNano()),
								TimeUnixNano:      uint64(tsCold.UnixNano()),
								Count:             4,
								Sum:               &sumVal,
								Min:               &minVal,
								Max:               &maxVal,
								ExplicitBounds:    []float64{10, 25, 50},
								BucketCounts:      []uint64{1, 1, 1, 1},
							}},
						}},
					},
					{
						Name: "rpc.latency_summary",
						Unit: "ms",
						Data: &metricspb.Metric_Summary{Summary: &metricspb.Summary{
							DataPoints: []*metricspb.SummaryDataPoint{{
								StartTimeUnixNano: uint64(tsCold.Add(-time.Minute).UnixNano()),
								TimeUnixNano:      uint64(tsCold.UnixNano()),
								Count:             2,
								Sum:               50,
								QuantileValues: []*metricspb.SummaryDataPoint_ValueAtQuantile{
									{Quantile: 0.5, Value: 20},
									{Quantile: 0.99, Value: 45},
								},
							}},
						}},
					},
				},
			}},
		}},
	})
	if err != nil {
		t.Fatalf("proto.Marshal metric: %v", err)
	}
	c, _, b = h.doReq(t, http.MethodPost, "/v1/metrics", zlibDeflateBytes(t, metricPB), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "deflate",
		"Authorization":    "Bearer " + sqliteKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/metrics (pb+deflate) = %d: %s", c, string(b))
	}

	metricJSON := fmt.Sprintf(`{
		"resourceMetrics": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "otel-json-payments"}}]},
			"scopeMetrics": [{
				"metrics": [{
					"name": "queue.depth",
					"unit": "1",
					"gauge": {"dataPoints": [{"timeUnixNano": "%d", "asDouble": 7}]}
				}]
			}]
		}]
	}`, tsCold.Add(time.Minute).UnixNano())
	c, _, b = h.doReq(t, http.MethodPost, "/v1/metrics", []byte(metricJSON), map[string]string{
		"Content-Type": "application/json",
		"DD-API-KEY":   sqliteKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/metrics (json) = %d: %s", c, string(b))
	}

	// 6. OTLP/HTTP logs with severity_number, observed_timestamp, event_name, and trace correlation.
	logPB, err := proto.Marshal(&collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: &resourcepb.Resource{
				Attributes: []*commonpb.KeyValue{kvStr("service.name", "otel-pb-orders")},
			},
			ScopeLogs: []*logspb.ScopeLogs{{
				Scope: &commonpb.InstrumentationScope{Name: "otel-go-logger", Version: "0.7.0"},
				LogRecords: []*logspb.LogRecord{{
					TimeUnixNano:         uint64(tsCold.Add(10 * time.Millisecond).UnixNano()),
					ObservedTimeUnixNano: uint64(tsCold.Add(15 * time.Millisecond).UnixNano()),
					SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
					SeverityText:         "ERROR",
					EventName:            "order.failed",
					Body:                 &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "order failed due to deadlock"}},
					TraceId:              pbTraceID,
					SpanId:               pbSpanID,
				}},
			}},
		}},
	})
	if err != nil {
		t.Fatalf("proto.Marshal log: %v", err)
	}
	c, _, b = h.doReq(t, http.MethodPost, "/v1/logs", rawDeflateBytes(t, logPB), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "deflate",
		"Authorization":    "Bearer " + envKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/logs (pb+raw-deflate) = %d: %s", c, string(b))
	}

	logJSON := fmt.Sprintf(`{
		"resourceLogs": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "otel-json-payments"}}]},
			"scopeLogs": [{
				"logRecords": [{
					"timeUnixNano": "%d",
					"observedTimeUnixNano": "%d",
					"severityNumber": 13,
					"eventName": "payment.retry",
					"body": {"stringValue": "retrying gateway"}
				}]
			}]
		}]
	}`, tsCold.Add(time.Minute).UnixNano(), tsCold.Add(time.Minute+5*time.Millisecond).UnixNano())
	c, _, b = h.doReq(t, http.MethodPost, "/v1/logs", gzipBytes(t, []byte(logJSON)), map[string]string{
		"Content-Type":     "application/json",
		"Content-Encoding": "gzip",
		"X-API-Key":        sqliteKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v1/logs (json+gzip) = %d: %s", c, string(b))
	}

	// 7. Datadog native HTTP intake: MsgPack + JSON traces, v2/v1 series, v2 logs, /v1/input.
	ddTraceMsgPack, err := msgpack.Marshal([][]map[string]any{{
		{
			"trace_id":  uint64(123456),
			"span_id":   uint64(654321),
			"parent_id": uint64(0),
			"name":      "http.request",
			"resource":  "POST /checkout",
			"service":   "dd-msgpack-checkout",
			"type":      "web",
			"start":     tsCold.Add(2 * time.Minute).UnixNano(),
			"duration":  int64(35_000_000),
			"error":     1,
			"meta": map[string]string{
				"_dd.p.tid":        "65f0123456789abc",
				"http.status_code": "500",
			},
		},
	}})
	if err != nil {
		t.Fatalf("msgpack.Marshal: %v", err)
	}
	c, _, b = h.doReq(t, http.MethodPost, "/v0.4/traces", ddTraceMsgPack, map[string]string{
		"Content-Type": "application/msgpack",
		"DD-API-KEY":   sqliteKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v0.4/traces (msgpack) = %d: %s", c, string(b))
	}

	ddTraceJSON := fmt.Sprintf(`[[{"trace_id":777888,"span_id":999000,"name":"auth.verify","resource":"POST /login","service":"dd-json-auth","type":"web","start":%d,"duration":12000000,"error":0}]]`,
		tsCold.Add(3*time.Minute).UnixNano(),
	)
	c, _, b = h.doReq(t, http.MethodPost, "/v0.4/traces", []byte(ddTraceJSON), map[string]string{
		"Content-Type": "application/json",
		"DD-API-KEY":   envKey,
	})
	if c != http.StatusOK {
		t.Fatalf("POST /v0.4/traces (json) = %d: %s", c, string(b))
	}

	ddSeriesV2 := fmt.Sprintf(`{
		"series": [
			{"metric":"dd.v2.requests","type":1,"points":[{"timestamp":%d,"value":19}],"tags":["service:dd-msgpack-checkout","env:prod"]},
			{"metric":"dd.v2.latency","type":3,"points":[{"timestamp":%d,"value":42.5}],"tags":["service:dd-msgpack-checkout","env:prod"]}
		]
	}`, tsCold.Add(2*time.Minute).Unix(), tsCold.Add(2*time.Minute).Unix())
	c, _, b = h.doReq(t, http.MethodPost, "/api/v2/series", []byte(ddSeriesV2), map[string]string{
		"Content-Type": "application/json",
		"DD-API-KEY":   sqliteKey,
	})
	if c != http.StatusAccepted {
		t.Fatalf("POST /api/v2/series = %d: %s", c, string(b))
	}

	ddSeriesV1 := fmt.Sprintf(`{
		"series": [{
			"metric":"dd.v1.cpu",
			"type":"gauge",
			"host":"worker-1",
			"points":[[%d, 0.88]],
			"tags":["service:dd-json-auth"]
		}]
	}`, tsCold.Add(3*time.Minute).Unix())
	c, _, b = h.doReq(t, http.MethodPost, "/api/v1/series", []byte(ddSeriesV1), map[string]string{
		"Content-Type": "application/json",
		"DD-API-KEY":   envKey,
	})
	if c != http.StatusAccepted {
		t.Fatalf("POST /api/v1/series = %d: %s", c, string(b))
	}

	ddLogsV2 := fmt.Sprintf(`[{
		"timestamp":"%s",
		"message":"checkout failed",
		"service":"dd-msgpack-checkout",
		"status":"error",
		"ddsource":"go",
		"ddtags":"env:prod",
		"dd.trace_id":"65f0123456789abc000000000001e240",
		"dd.span_id":"654321"
	}]`, tsCold.Add(2*time.Minute).Format(time.RFC3339Nano))
	c, _, b = h.doReq(t, http.MethodPost, "/api/v2/logs", gzipBytes(t, []byte(ddLogsV2)), map[string]string{
		"Content-Type":     "application/json",
		"Content-Encoding": "gzip",
		"DD-API-KEY":       sqliteKey,
	})
	if c != http.StatusAccepted {
		t.Fatalf("POST /api/v2/logs = %d: %s", c, string(b))
	}

	ddInput1 := fmt.Sprintf(`{"timestamp":"%s","message":"login ok","service":"dd-json-auth","status":"info"}`, tsCold.Add(3*time.Minute).Format(time.RFC3339Nano))
	c, _, b = h.doReq(t, http.MethodPost, "/v1/input", []byte(ddInput1), map[string]string{
		"Content-Type": "application/json",
		"DD-API-KEY":   envKey,
	})
	if c != http.StatusAccepted {
		t.Fatalf("POST /v1/input = %d: %s", c, string(b))
	}

	ddInput2 := fmt.Sprintf(`{"timestamp":"%s","message":"session issued","service":"dd-json-auth","status":"info"}`, tsCold.Add(3*time.Minute+time.Second).Format(time.RFC3339Nano))
	c, _, b = h.doReq(t, http.MethodPost, "/v1/input/"+sqliteKey, []byte(ddInput2), map[string]string{
		"Content-Type": "application/json",
	})
	if c != http.StatusAccepted {
		t.Fatalf("POST /v1/input/{apiKey} = %d: %s", c, string(b))
	}

	// 8. Also ingest recent hot-window signals (within HotRetention=1h) to test hot vs cold split.
	hotTraceJSON := fmt.Sprintf(`{
		"resourceSpans": [{"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "hot-live-svc"}}]},
		"scopeSpans": [{"spans": [{"traceId": "MDAwMDAwMDAwMDAwMDAwMQ==", "spanId": "MDAwMDAwMDAwMQ==", "name": "hot-op", "startTimeUnixNano": "%d", "endTimeUnixNano": "%d"}]}]}]
	}`, tsHot.UnixNano(), tsHot.Add(time.Millisecond).UnixNano())
	if c, _, b = h.doReq(t, http.MethodPost, "/v1/traces", []byte(hotTraceJSON), map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + envKey}); c != http.StatusOK {
		t.Fatalf("POST hot /v1/traces = %d: %s", c, string(b))
	}

	// 9. Flush buffer -> export Hive-partitioned Parquet -> prune aged hot rows -> verify federated read-back!
	if err := h.buffer.Flush(t.Context()); err != nil {
		t.Fatalf("buffer.Flush: %v", err)
	}
	if err := h.flusher.FlushOnce(t.Context(), now); err != nil {
		t.Fatalf("flusher.FlushOnce: %v", err)
	}

	objs, err := h.store.ListObjects(t.Context(), h.prefix)
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	var seenTraceCold, seenMetricCold, seenLogCold bool
	for _, obj := range objs {
		if strings.HasPrefix(obj.Key, "telemetry/traces/dt=2026-12-10/hr=09/") && strings.HasSuffix(obj.Key, ".parquet") {
			seenTraceCold = true
		}
		if strings.HasPrefix(obj.Key, "telemetry/metrics/dt=2026-12-10/hr=09/") && strings.HasSuffix(obj.Key, ".parquet") {
			seenMetricCold = true
		}
		if strings.HasPrefix(obj.Key, "telemetry/logs/dt=2026-12-10/hr=09/") && strings.HasSuffix(obj.Key, ".parquet") {
			seenLogCold = true
		}
	}
	if !seenTraceCold || !seenMetricCold || !seenLogCold {
		t.Fatalf("missing expected Hive-partitioned cold Parquet objects: %+v", objs)
	}

	// Verify FlushOnce already pruned all aged exported rows from hot DuckDB.
	for _, sig := range []ingest.Signal{ingest.SignalTraces, ingest.SignalMetrics, ingest.SignalLogs} {
		prunedAgain, err := h.engine.PruneExportedBefore(t.Context(), sig, now.Add(-time.Hour))
		if err != nil {
			t.Fatalf("PruneExportedBefore(%s): %v", sig, err)
		}
		if prunedAgain != 0 {
			t.Fatalf("expected 0 unpruned cold %s rows remaining in hot DuckDB, got %d", sig, prunedAgain)
		}
	}

	// Hot window query (last 30m) must only return hot-live-svc, proving aged cold rows were pruned from hot DuckDB.
	hotSvcCode, hotSvcBody := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/services?start=%s&end=%s", now.Add(-30*time.Minute).Format(time.RFC3339), now.Format(time.RFC3339)), nil, nil, adminCookies...)
	if hotSvcCode != http.StatusOK {
		t.Fatalf("GET hot services = %d", hotSvcCode)
	}
	if got := toStringSlice(hotSvcBody["services"]); !reflect.DeepEqual(got, []string{"hot-live-svc"}) {
		t.Fatalf("hot-window services = %v, want [hot-live-svc]", got)
	}

	// Full window query spans cold Parquet + hot DuckDB.
	allSvcCode, allSvcBody := h.doJSON(t, http.MethodGet, "/api/v1/services", nil, nil, adminCookies...)
	if allSvcCode != http.StatusOK {
		t.Fatalf("GET /api/v1/services = %d", allSvcCode)
	}
	wantAllSvcs := []string{"dd-json-auth", "dd-msgpack-checkout", "hot-live-svc", "otel-json-payments", "otel-pb-orders"}
	if got := toStringSlice(allSvcBody["services"]); !reflect.DeepEqual(got, wantAllSvcs) {
		t.Fatalf("all services = %v, want %v", got, wantAllSvcs)
	}

	startParam := tsCold.Add(-5 * time.Minute).Format(time.RFC3339)
	endParam := now.Format(time.RFC3339)

	// Verify OTLP protobuf+gzip trace read-back from cold Parquet (events, links, trace_state, status_message, scope).
	qCode, pbTraces := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/traces?service=otel-pb-orders&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || pbTraces["count"] != float64(1) {
		t.Fatalf("GET otel-pb-orders traces = (%d, %+v)", qCode, pbTraces)
	}
	pbSpan := pbTraces["spans"].([]any)[0].(map[string]any)
	if pbSpan["trace_state"] != "congo=t61rcWkgMzE" || pbSpan["status_message"] != "db deadlock" || pbSpan["scope_name"] != "otel-go-tracer" {
		t.Fatalf("unexpected pbSpan metadata from Parquet: %+v", pbSpan)
	}
	if events := pbSpan["events"].([]any); len(events) != 1 || events[0].(map[string]any)["name"] != "exception" {
		t.Fatalf("unexpected pbSpan events from Parquet: %+v", pbSpan["events"])
	}
	if links := pbSpan["links"].([]any); len(links) != 1 || links[0].(map[string]any)["trace_state"] != "rojo=1" {
		t.Fatalf("unexpected pbSpan links from Parquet: %+v", pbSpan["links"])
	}

	// Verify OTLP JSON+zstd trace read-back from cold Parquet.
	qCode, jsonTraces := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/traces?service=otel-json-payments&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || jsonTraces["count"] != float64(1) {
		t.Fatalf("GET otel-json-payments traces = (%d, %+v)", qCode, jsonTraces)
	}

	// Verify Datadog MsgPack (128-bit trace_id + error) and JSON traces read back from cold Parquet.
	qCode, ddMsgTraces := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/traces?service=dd-msgpack-checkout&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddMsgTraces["count"] != float64(1) {
		t.Fatalf("GET dd-msgpack-checkout traces = (%d, %+v)", qCode, ddMsgTraces)
	}
	ddSpan := ddMsgTraces["spans"].([]any)[0].(map[string]any)
	if ddSpan["status_code"] != "ERROR" || !strings.HasPrefix(ddSpan["trace_id"].(string), "65f0123456789abc") {
		t.Fatalf("unexpected dd MsgPack span from Parquet: %+v", ddSpan)
	}

	qCode, ddJSONTraces := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/traces?service=dd-json-auth&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddJSONTraces["count"] != float64(1) {
		t.Fatalf("GET dd-json-auth traces = (%d, %+v)", qCode, ddJSONTraces)
	}

	// Verify OTLP metrics (gauge, monotonic sum, histogram buckets, summary) from cold Parquet.
	qCode, pbMetrics := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/metrics?service=otel-pb-orders&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || pbMetrics["count"] != float64(4) {
		t.Fatalf("GET otel-pb-orders metrics = (%d, %+v)", qCode, pbMetrics)
	}
	byName := make(map[string]map[string]any)
	for _, item := range pbMetrics["metrics"].([]any) {
		m := item.(map[string]any)
		byName[m["name"].(string)] = m
	}
	if byName["http.active_requests"]["type"] != "gauge" || byName["http.active_requests"]["value"] != float64(12) {
		t.Fatalf("unexpected gauge metric from Parquet: %+v", byName["http.active_requests"])
	}
	if byName["http.requests_total"]["type"] != "sum" || byName["http.requests_total"]["is_monotonic"] != true || byName["http.requests_total"]["aggregation_temporality"] != "CUMULATIVE" {
		t.Fatalf("unexpected sum metric from Parquet: %+v", byName["http.requests_total"])
	}
	histMap := byName["http.duration_ms"]["histogram"].(map[string]any)
	if histMap["count"] != float64(4) || histMap["sum"] != float64(120) || len(histMap["explicit_bounds"].([]any)) != 3 || len(histMap["bucket_counts"].([]any)) != 4 {
		t.Fatalf("unexpected histogram metric from Parquet: %+v", histMap)
	}
	sumAttrs := byName["rpc.latency_summary"]["attributes"].(map[string]any)
	if byName["rpc.latency_summary"]["type"] != "summary" || sumAttrs["summary.quantile.0.99"] != "45" {
		t.Fatalf("unexpected summary metric from Parquet: %+v", byName["rpc.latency_summary"])
	}

	// Verify Datadog v2/v1 metrics from cold Parquet.
	qCode, ddV2Metrics := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/metrics?service=dd-msgpack-checkout&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddV2Metrics["count"] != float64(2) {
		t.Fatalf("GET dd-msgpack-checkout metrics = (%d, %+v)", qCode, ddV2Metrics)
	}
	qCode, ddV1Metrics := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/metrics?service=dd-json-auth&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddV1Metrics["count"] != float64(1) {
		t.Fatalf("GET dd-json-auth metrics = (%d, %+v)", qCode, ddV1Metrics)
	}

	// Verify OTLP logs (severity_number + trace correlation) and Datadog logs (/api/v2/logs + /v1/input) from cold Parquet.
	qCode, pbLogs := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/logs?service=otel-pb-orders&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || pbLogs["count"] != float64(1) {
		t.Fatalf("GET otel-pb-orders logs = (%d, %+v)", qCode, pbLogs)
	}
	pbLog := pbLogs["logs"].([]any)[0].(map[string]any)
	if pbLog["severity_number"] != float64(17) || pbLog["event_name"] != "order.failed" || pbLog["trace_id"] != pbSpan["trace_id"] || pbLog["span_id"] != pbSpan["span_id"] || pbLog["observed_timestamp"] == nil {
		t.Fatalf("unexpected pbLog from Parquet: %+v", pbLog)
	}

	qCode, ddLogs := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/logs?service=dd-msgpack-checkout&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddLogs["count"] != float64(1) {
		t.Fatalf("GET dd-msgpack-checkout logs = (%d, %+v)", qCode, ddLogs)
	}
	ddLog := ddLogs["logs"].([]any)[0].(map[string]any)
	if ddLog["trace_id"] != ddSpan["trace_id"] || ddLog["span_id"] != ddSpan["span_id"] {
		t.Fatalf("expected correlated dd trace_id/span_id, span=(%v/%v) log=(%v/%v)", ddSpan["trace_id"], ddSpan["span_id"], ddLog["trace_id"], ddLog["span_id"])
	}

	qCode, ddInputLogs := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/logs?service=dd-json-auth&start=%s&end=%s", startParam, endParam), nil, nil, adminCookies...)
	if qCode != http.StatusOK || ddInputLogs["count"] != float64(2) {
		t.Fatalf("GET dd-json-auth logs = (%d, %+v)", qCode, ddInputLogs)
	}

	// Verify /api/v1/health & /api/v1/stats reflect s3Enabled and live ingest counts.
	healthCode, healthBody := h.doJSON(t, http.MethodGet, "/api/v1/health", nil, nil)
	if healthCode != http.StatusOK || healthBody["s3Enabled"] != true {
		t.Fatalf("GET /api/v1/health = (%d, %+v)", healthCode, healthBody)
	}
	statsCode, statsBody := h.doJSON(t, http.MethodGet, "/api/v1/stats", nil, nil, adminCookies...)
	if statsCode != http.StatusOK {
		t.Fatalf("GET /api/v1/stats = %d", statsCode)
	}
	ingStats := statsBody["ingest"].(map[string]any)
	if ingStats["accepted_spans"] != float64(5) || ingStats["accepted_metrics"] != float64(8) || ingStats["accepted_logs"] != float64(5) {
		t.Fatalf("unexpected ingest stats = %+v, want spans=5 metrics=8 logs=5", ingStats)
	}
}

func kvStr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}},
	}
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func zlibDeflateBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

func rawDeflateBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate.NewWriter: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return buf.Bytes()
}

func zstdBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	defer func() { _ = enc.Close() }()
	return enc.EncodeAll(data, nil)
}

func toStringSlice(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(string))
	}
	return out
}
