package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

func newTestServerDeps(t *testing.T) (http.Handler, *ingest.Buffer, *auth.Service) {
	t.Helper()
	engine := storage.NewMemoryStubEngine()
	buf := ingest.NewBuffer(100, time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	api := query.NewAPI(engine, false)

	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })

	authSvc := auth.NewService(authStore, time.Hour)
	authHandler := auth.NewHandler(authSvc)
	return NewHandler(otlp, api, authHandler, ""), buf, authSvc
}

func newTestServer(t *testing.T) (http.Handler, *auth.Service) {
	t.Helper()
	h, _, authSvc := newTestServerDeps(t)
	return h, authSvc
}

func TestServerPublicAndTOFUFlow(t *testing.T) {
	h, _ := newTestServer(t)

	// Public healthcheck & OTLP ingest work before setup
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health status = %d, want 200", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("invalid health json: %v", err)
	}
	if health["status"] != "ok" {
		t.Fatalf("unexpected health status: %+v", health)
	}

	for _, path := range []string{"/v1/traces", "/v1/metrics", "/v1/logs"} {
		ingReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		ingReq.Header.Set("Content-Type", "application/json")
		ingRec := httptest.NewRecorder()
		h.ServeHTTP(ingRec, ingReq)
		if ingRec.Code != http.StatusOK {
			t.Fatalf("POST %s status = %d, want 200", path, ingRec.Code)
		}
	}

	protectedPaths := []string{"/api/v1/services", "/api/v1/traces", "/api/v1/metrics", "/api/v1/logs"}
	for _, path := range protectedPaths {
		pReq := httptest.NewRequest(http.MethodGet, path, nil)
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s before setup = %d, want 401", path, pRec.Code)
		}
	}

	// Auth status before setup
	stReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	stRec := httptest.NewRecorder()
	h.ServeHTTP(stRec, stReq)
	var stBody map[string]any
	_ = json.Unmarshal(stRec.Body.Bytes(), &stBody)
	if stBody["initialized"] != false || stBody["authenticated"] != false {
		t.Fatalf("unexpected initial auth status: %+v", stBody)
	}

	// Setup initial admin
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"tofu-admin-password"}`))
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/setup = %d, want 201", setupRec.Code)
	}
	cookies := setupRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie from setup")
	}
	cookie := cookies[0]

	// Protected APIs work with session cookie
	for _, path := range protectedPaths {
		pReq := httptest.NewRequest(http.MethodGet, path, nil)
		pReq.AddCookie(cookie)
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusOK {
			t.Fatalf("GET %s with cookie = %d, want 200", path, pRec.Code)
		}
	}

	// Second setup rejected
	setup2Req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"other-password-1"}`))
	setup2Rec := httptest.NewRecorder()
	h.ServeHTTP(setup2Rec, setup2Req)
	if setup2Rec.Code != http.StatusConflict {
		t.Fatalf("second setup status = %d, want 409", setup2Rec.Code)
	}

	// Logout revokes session
	outReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	outReq.AddCookie(cookie)
	outRec := httptest.NewRecorder()
	h.ServeHTTP(outRec, outReq)
	if outRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/logout = %d, want 200", outRec.Code)
	}

	pReqAfterLogout := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	pReqAfterLogout.AddCookie(cookie)
	pRecAfterLogout := httptest.NewRecorder()
	h.ServeHTTP(pRecAfterLogout, pReqAfterLogout)
	if pRecAfterLogout.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/services after logout = %d, want 401", pRecAfterLogout.Code)
	}

	// Login with wrong password fails, right password succeeds
	badLoginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong-password"}`))
	badLoginRec := httptest.NewRecorder()
	h.ServeHTTP(badLoginRec, badLoginReq)
	if badLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong login status = %d, want 401", badLoginRec.Code)
	}

	goodLoginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"tofu-admin-password"}`))
	goodLoginRec := httptest.NewRecorder()
	h.ServeHTTP(goodLoginRec, goodLoginReq)
	if goodLoginRec.Code != http.StatusOK {
		t.Fatalf("valid login status = %d, want 200", goodLoginRec.Code)
	}
	loginCookie := goodLoginRec.Result().Cookies()[0]

	pReqAfterLogin := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	pReqAfterLogin.AddCookie(loginCookie)
	pRecAfterLogin := httptest.NewRecorder()
	h.ServeHTTP(pRecAfterLogin, pReqAfterLogin)
	if pRecAfterLogin.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/services after login = %d, want 200", pRecAfterLogin.Code)
	}
}

func TestServerEnvBootstrapFlow(t *testing.T) {
	h, authSvc := newTestServer(t)
	bootstrapped, err := authSvc.BootstrapFromEnv(t.Context(), "env-secret-pw")
	if err != nil || !bootstrapped {
		t.Fatalf("BootstrapFromEnv = (%v, %v), want (true, nil)", bootstrapped, err)
	}

	// Status shows initialized=true, authenticated=false
	stReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	stRec := httptest.NewRecorder()
	h.ServeHTTP(stRec, stReq)
	var stBody map[string]any
	_ = json.Unmarshal(stRec.Body.Bytes(), &stBody)
	if stBody["initialized"] != true || stBody["authenticated"] != false {
		t.Fatalf("unexpected status after env bootstrap: %+v", stBody)
	}

	// Setup rejected with 409
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"override-attempt"}`))
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusConflict {
		t.Fatalf("setup after env bootstrap = %d, want 409", setupRec.Code)
	}

	// Health & OTLP remain public
	hReq := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d, want 200", hRec.Code)
	}

	ingReq := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader("{}"))
	ingReq.Header.Set("Content-Type", "application/json")
	ingRec := httptest.NewRecorder()
	h.ServeHTTP(ingRec, ingReq)
	if ingRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/traces = %d, want 200", ingRec.Code)
	}

	// Login succeeds and sets envPasswordActive=true
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"env-secret-pw"}`))
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200", loginRec.Code)
	}
	var loginBody map[string]any
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginBody)
	if loginBody["envPasswordActive"] != true {
		t.Fatalf("expected envPasswordActive=true, got %+v", loginBody)
	}
	cookie := loginRec.Result().Cookies()[0]

	svcReq := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	svcReq.AddCookie(cookie)
	svcRec := httptest.NewRecorder()
	h.ServeHTTP(svcRec, svcReq)
	if svcRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/services = %d, want 200", svcRec.Code)
	}
}

func TestServerOTLPEndToEndIngestAndQuery(t *testing.T) {
	h, buf, _ := newTestServerDeps(t)

	// 1. Ingest traces as protobuf + gzip
	tracePB, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{
						{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "orders-api"}}},
					},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								TraceId:           []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
								SpanId:            []byte{1, 2, 3, 4, 5, 6, 7, 8},
								Name:              "POST /orders",
								Kind:              tracepb.Span_SPAN_KIND_SERVER,
								StartTimeUnixNano: 1700000000_000_000_000,
								EndTimeUnixNano:   1700000000_050_000_000,
								Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("proto.Marshal trace: %v", err)
	}
	var traceGz bytes.Buffer
	gz := gzip.NewWriter(&traceGz)
	_, _ = gz.Write(tracePB)
	_ = gz.Close()

	traceReq := httptest.NewRequest(http.MethodPost, "/v1/traces", &traceGz)
	traceReq.Header.Set("Content-Type", "application/x-protobuf")
	traceReq.Header.Set("Content-Encoding", "gzip")
	traceRec := httptest.NewRecorder()
	h.ServeHTTP(traceRec, traceReq)
	if traceRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/traces = %d, want 200", traceRec.Code)
	}

	// 2. Ingest metrics as JSON
	metricJSON := `{
		"resourceMetrics": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "orders-api"}}]},
			"scopeMetrics": [{
				"metrics": [{
					"name": "orders.created",
					"unit": "1",
					"sum": {"dataPoints": [{"timeUnixNano": "1700000000000000000", "asInt": "7"}]}
				}]
			}]
		}]
	}`
	metricReq := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader(metricJSON))
	metricReq.Header.Set("Content-Type", "application/json")
	metricRec := httptest.NewRecorder()
	h.ServeHTTP(metricRec, metricReq)
	if metricRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/metrics = %d, want 200: %s", metricRec.Code, metricRec.Body.String())
	}

	// 3. Ingest logs as JSON + gzip
	logJSON := `{
		"resourceLogs": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "orders-api"}}]},
			"scopeLogs": [{
				"logRecords": [{
					"timeUnixNano": "1700000000000000000",
					"severityText": "INFO",
					"body": {"stringValue": "order created"}
				}]
			}]
		}]
	}`
	var logGz bytes.Buffer
	gzLog := gzip.NewWriter(&logGz)
	_, _ = gzLog.Write([]byte(logJSON))
	_ = gzLog.Close()

	logReq := httptest.NewRequest(http.MethodPost, "/v1/logs", &logGz)
	logReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	logReq.Header.Set("Content-Encoding", "gzip")
	logRec := httptest.NewRecorder()
	h.ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/logs = %d, want 200: %s", logRec.Code, logRec.Body.String())
	}

	// 4. Flush buffer to storage engine
	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}

	// 5. Authenticate and query via /api/v1/*
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"e2e-admin-password"}`))
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/setup = %d, want 201", setupRec.Code)
	}
	cookie := setupRec.Result().Cookies()[0]

	queryJSON := func(path string) map[string]any {
		t.Helper()
		qReq := httptest.NewRequest(http.MethodGet, path, nil)
		qReq.AddCookie(cookie)
		qRec := httptest.NewRecorder()
		h.ServeHTTP(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, qRec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return out
	}

	services := queryJSON("/api/v1/services")
	if svcs, _ := services["services"].([]any); len(svcs) != 1 || svcs[0] != "orders-api" {
		t.Fatalf("unexpected services response: %+v", services)
	}

	traces := queryJSON("/api/v1/traces?service=orders-api")
	if traces["count"] != float64(1) {
		t.Fatalf("unexpected traces response: %+v", traces)
	}

	metrics := queryJSON("/api/v1/metrics?service=orders-api")
	if metrics["count"] != float64(1) {
		t.Fatalf("unexpected metrics response: %+v", metrics)
	}

	logs := queryJSON("/api/v1/logs?service=orders-api")
	if logs["count"] != float64(1) {
		t.Fatalf("unexpected logs response: %+v", logs)
	}
}
