package server

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"github.com/championswimmer/duckparq/internal/settings"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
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
	"github.com/championswimmer/duckparq/internal/auth/authtest"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

type e2eHarness struct {
	srv     *httptest.Server
	client  *http.Client
	engine  *storage.DuckLakeEngine
	dataDir string
	buffer  *ingest.Buffer
	authSvc *auth.Service
	now     time.Time
}

func newE2EHarness(t *testing.T, now time.Time, retention time.Duration, seedKeys []string, corsOrigins []string) *e2eHarness {
	t.Helper()

	tmpDir := t.TempDir()
	catalogPath := filepath.Join(tmpDir, "catalog.ducklake")
	dataDir := filepath.Join(tmpDir, "ducklake_data")

	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: catalogPath,
		DataPath:    dataDir,
		Retention:   retention,
		NowFunc:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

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
	for i, k := range seedKeys {
		authtest.SeedIngestKey(t, authStore, fmt.Sprintf("e2e-%d", i), k)
	}

	otlp := ingest.NewOTLPHandler(buf)
	dd := ingest.NewDatadogHandler(buf)
	registry := testRegistry(t, authStore)
	dashboardStore, err := dashboards.NewStore(authStore.DB(), registry)
	if err != nil {
		t.Fatal(err)
	}
	settingsStore, err := settings.NewStore(context.Background(), authStore.DB())
	if err != nil {
		t.Fatal(err)
	}
	api := query.NewAPI(engine, false, registry)
	api.SetIngestStats(buf)
	authHandler := auth.NewHandler(authSvc)

	handler := NewHandlerWithOptions(otlp, api, authHandler, Options{
		Dashboards:         dashboardStore,
		Settings:           settingsStore,
		CORSAllowedOrigins: corsOrigins,
		Datadog:            dd,
	})

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &e2eHarness{
		srv:     srv,
		client:  srv.Client(),
		engine:  engine,
		dataDir: dataDir,
		buffer:  buf,
		authSvc: authSvc,
		now:     now,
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
	tsCold := now.Add(-3 * time.Hour)   // 2026-12-10 09:00 UTC -> exported & pruned
	tsHot := now.Add(-10 * time.Minute) // 2026-12-10 11:50 UTC -> stays in hot DuckDB
	envKey := "dpq_seeded_parity_secret_01"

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

	// Use one recognizable two-service trace as the end-to-end fixture. Export
	// the child first so independently batched collector payloads reconstruct
	// the same parent relationship.
	e2eTraceID := "deadc0de000000000000000000000050"
	e2eRootSpanID := "1111222233334444"
	e2eChildSpanID := "5555666677778888"
	e2eStart := tsCold.Add(4 * time.Minute)
	e2eRootEnd := e2eStart.Add(250 * time.Millisecond)
	e2eChildStart := e2eStart.Add(50 * time.Millisecond)
	e2eChildEnd := e2eStart.Add(200 * time.Millisecond)
	sendE2ETraceSpan := func(payload string) {
		t.Helper()
		c, _, b := h.doReq(t, http.MethodPost, "/v1/traces", []byte(payload), map[string]string{
			"Content-Type":  "application/json",
			"Authorization": "Bearer " + envKey,
		})
		if c != http.StatusOK {
			t.Fatalf("POST trace explorer fixture = %d: %s", c, string(b))
		}
	}
	sendE2ETraceSpan(fmt.Sprintf(`{
		"resourceSpans":[{
			"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"e2e-trace-child"}}]},
			"scopeSpans":[{
				"scope":{"name":"trace-e2e-child","version":"1.0.0"},
				"spans":[{
					"traceId":%q,
					"spanId":%q,
					"parentSpanId":%q,
					"name":"payments.charge",
					"kind":3,
					"startTimeUnixNano":"%d",
					"endTimeUnixNano":"%d",
					"status":{"code":2,"message":"gateway rejected payment"},
					"events":[{
						"timeUnixNano":"%d",
						"name":"exception",
						"attributes":[
							{"key":"exception.type","value":{"stringValue":"GatewayRejected"}},
							{"key":"exception.message","value":{"stringValue":"gateway rejected payment"}}
						]
					}]
				}]
			}]
		}]
	}`, e2eTraceID, e2eChildSpanID, e2eRootSpanID, e2eChildStart.UnixNano(), e2eChildEnd.UnixNano(), e2eStart.Add(125*time.Millisecond).UnixNano()))
	sendE2ETraceSpan(fmt.Sprintf(`{
		"resourceSpans":[{
			"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"e2e-trace-root"}}]},
			"scopeSpans":[{
				"scope":{"name":"trace-e2e-root","version":"1.0.0"},
				"spans":[{
					"traceId":%q,
					"spanId":%q,
					"name":"POST /e2e/checkout",
					"kind":2,
					"startTimeUnixNano":"%d",
					"endTimeUnixNano":"%d",
					"status":{"code":1}
				}]
			}]
		}]
	}`, e2eTraceID, e2eRootSpanID, e2eStart.UnixNano(), e2eRootEnd.UnixNano()))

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

	// 8. Also ingest recent signals (within Retention=1h) alongside older ones to test time-window filtering and maintenance retention.
	hotTraceJSON := fmt.Sprintf(`{
		"resourceSpans": [{"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "hot-live-svc"}}]},
		"scopeSpans": [{"spans": [{"traceId": "MDAwMDAwMDAwMDAwMDAwMQ==", "spanId": "MDAwMDAwMDE=", "name": "hot-op", "startTimeUnixNano": "%d", "endTimeUnixNano": "%d"}]}]}]
	}`, tsHot.UnixNano(), tsHot.Add(time.Millisecond).UnixNano())
	if c, _, b = h.doReq(t, http.MethodPost, "/v1/traces", []byte(hotTraceJSON), map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + envKey}); c != http.StatusOK {
		t.Fatalf("POST hot /v1/traces = %d: %s", c, string(b))
	}

	// 9. Flush buffer -> DuckLake writes day-partitioned Parquet files -> verify full-fidelity read-back!
	if err := h.buffer.Flush(t.Context()); err != nil {
		t.Fatalf("buffer.Flush: %v", err)
	}

	var parquetFiles []string
	var seenSpansParquet, seenMetricsParquet, seenLogsParquet bool
	if err := filepath.WalkDir(h.dataDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".parquet") {
			return nil
		}
		rel, err := filepath.Rel(h.dataDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		parquetFiles = append(parquetFiles, relSlash)
		if strings.HasPrefix(relSlash, "main/spans/year=2026/month=12/day=10/") {
			seenSpansParquet = true
		}
		if strings.HasPrefix(relSlash, "main/metrics/year=2026/month=12/day=10/") {
			seenMetricsParquet = true
		}
		if strings.HasPrefix(relSlash, "main/logs/year=2026/month=12/day=10/") {
			seenLogsParquet = true
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkDir(%s): %v", h.dataDir, err)
	}
	if !seenSpansParquet || !seenMetricsParquet || !seenLogsParquet {
		t.Fatalf("missing expected day-partitioned DuckLake Parquet files: %v", parquetFiles)
	}

	// Recent window query (last 30m) must only return hot-live-svc.
	hotSvcCode, hotSvcBody := h.doJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/services?start=%s&end=%s", now.Add(-30*time.Minute).Format(time.RFC3339), now.Format(time.RFC3339)), nil, nil, adminCookies...)
	if hotSvcCode != http.StatusOK {
		t.Fatalf("GET hot services = %d", hotSvcCode)
	}
	if got := toStringSlice(hotSvcBody["services"]); !reflect.DeepEqual(got, []string{"hot-live-svc"}) {
		t.Fatalf("hot-window services = %v, want [hot-live-svc]", got)
	}

	// Full window query returns all services across all signals.
	allSvcCode, allSvcBody := h.doJSON(t, http.MethodGet, "/api/v1/services", nil, nil, adminCookies...)
	if allSvcCode != http.StatusOK {
		t.Fatalf("GET /api/v1/services = %d", allSvcCode)
	}
	wantAllSvcs := []string{"dd-json-auth", "dd-msgpack-checkout", "e2e-trace-child", "e2e-trace-root", "hot-live-svc", "otel-json-payments", "otel-pb-orders"}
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

	// Search by the child service must still return the complete trace summary.
	qCode, e2eSearch := h.doJSON(t, http.MethodGet, fmt.Sprintf(
		"/api/v1/traces/search?service=e2e-trace-child&start=%s&end=%s&limit=10",
		startParam, endParam,
	), nil, nil, adminCookies...)
	if qCode != http.StatusOK {
		t.Fatalf("GET trace explorer search = %d: %+v", qCode, e2eSearch)
	}
	e2eMatches := e2eSearch["traces"].([]any)
	if len(e2eMatches) != 1 {
		t.Fatalf("child-service trace search = %+v, want one result", e2eSearch)
	}
	e2eSummary := e2eMatches[0].(map[string]any)
	if e2eSummary["trace_id"] != e2eTraceID ||
		e2eSummary["root_span_id"] != e2eRootSpanID ||
		e2eSummary["root_service"] != "e2e-trace-root" ||
		e2eSummary["root_operation"] != "POST /e2e/checkout" ||
		e2eSummary["span_count"] != float64(2) ||
		e2eSummary["service_count"] != float64(2) ||
		e2eSummary["error_count"] != float64(1) ||
		e2eSummary["elapsed_ms"] != float64(250) {
		t.Fatalf("unexpected child-service summary: %+v", e2eSummary)
	}

	// Exact detail ignores the service candidate filter and returns both spans,
	// IDs, elapsed time, failed status, and the exception event.
	qCode, e2eDetail := h.doJSON(t, http.MethodGet, "/api/v1/traces/"+e2eTraceID, nil, nil, adminCookies...)
	if qCode != http.StatusOK || e2eDetail["trace_id"] != e2eTraceID ||
		e2eDetail["count"] != float64(2) || e2eDetail["truncated"] != false {
		t.Fatalf("GET exact trace detail = (%d, %+v)", qCode, e2eDetail)
	}
	detailSummary := e2eDetail["summary"].(map[string]any)
	if detailSummary["elapsed_ms"] != float64(250) ||
		detailSummary["span_count"] != float64(2) ||
		detailSummary["service_count"] != float64(2) ||
		detailSummary["error_count"] != float64(1) {
		t.Fatalf("unexpected exact detail summary: %+v", detailSummary)
	}
	spanByService := make(map[string]map[string]any)
	for _, raw := range e2eDetail["spans"].([]any) {
		span := raw.(map[string]any)
		spanByService[span["service_name"].(string)] = span
	}
	if len(spanByService) != 2 {
		t.Fatalf("exact detail services = %v, want root+child", spanByService)
	}
	rootSpan := spanByService["e2e-trace-root"]
	childSpan := spanByService["e2e-trace-child"]
	if rootSpan["span_id"] != e2eRootSpanID || childSpan["span_id"] != e2eChildSpanID ||
		childSpan["parent_span_id"] != e2eRootSpanID || childSpan["status_code"] != "ERROR" {
		t.Fatalf("unexpected exact trace IDs/parent/status: root=%+v child=%+v", rootSpan, childSpan)
	}
	events := childSpan["events"].([]any)
	if len(events) != 1 || events[0].(map[string]any)["name"] != "exception" {
		t.Fatalf("unexpected failed-child events: %+v", childSpan["events"])
	}
	eventAttrs := events[0].(map[string]any)["attributes"].(map[string]any)
	if eventAttrs["exception.type"] != "GatewayRejected" ||
		eventAttrs["exception.message"] != "gateway rejected payment" {
		t.Fatalf("unexpected exception attributes: %+v", eventAttrs)
	}

	// Keep the legacy raw-span endpoint covered for this same trace fixture.
	qCode, e2eRaw := h.doJSON(t, http.MethodGet,
		"/api/v1/traces?trace_id="+e2eTraceID+"&limit=10",
		nil, nil, adminCookies...)
	if qCode != http.StatusOK || e2eRaw["count"] != float64(2) {
		t.Fatalf("GET legacy raw trace = (%d, %+v)", qCode, e2eRaw)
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
	if healthCode != http.StatusOK || healthBody["s3Enabled"] != false {
		t.Fatalf("GET /api/v1/health = (%d, %+v)", healthCode, healthBody)
	}
	statsCode, statsBody := h.doJSON(t, http.MethodGet, "/api/v1/stats", nil, nil, adminCookies...)
	if statsCode != http.StatusOK {
		t.Fatalf("GET /api/v1/stats = %d", statsCode)
	}
	ingStats := statsBody["ingest"].(map[string]any)
	if ingStats["accepted_spans"] != float64(7) || ingStats["accepted_metrics"] != float64(8) || ingStats["accepted_logs"] != float64(5) {
		t.Fatalf("unexpected ingest stats = %+v, want spans=7 metrics=8 logs=5", ingStats)
	}

	// 10. Run DuckLake maintenance (Retention=1h) and verify expired rows are deleted while recent data survives.
	report, err := h.engine.RunMaintenance(t.Context(), now)
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if report.SpansDeleted != 6 || report.MetricsDeleted != 8 || report.LogsDeleted != 5 {
		t.Fatalf("unexpected RunMaintenance deletions: %+v", report)
	}

	postMaintSvcCode, postMaintSvcBody := h.doJSON(t, http.MethodGet, "/api/v1/services", nil, nil, adminCookies...)
	if postMaintSvcCode != http.StatusOK {
		t.Fatalf("GET /api/v1/services after maintenance = %d", postMaintSvcCode)
	}
	if got := toStringSlice(postMaintSvcBody["services"]); !reflect.DeepEqual(got, []string{"hot-live-svc"}) {
		t.Fatalf("post-maintenance services = %v, want [hot-live-svc]", got)
	}
	postMaintTracesCode, postMaintTraces := h.doJSON(t, http.MethodGet, "/api/v1/traces", nil, nil, adminCookies...)
	if postMaintTracesCode != http.StatusOK || postMaintTraces["count"] != float64(1) {
		t.Fatalf("post-maintenance traces = (%d, %+v), want count=1", postMaintTracesCode, postMaintTraces)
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
