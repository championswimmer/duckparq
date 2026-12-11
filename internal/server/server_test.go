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

	"github.com/vmihailenco/msgpack/v5"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/auth/authtest"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

func testRegistry(t *testing.T, store *auth.SQLiteStore) *tags.Registry {
	t.Helper()
	reg, err := tags.NewRegistry(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// testIngestKey is the seeded DB ingest key used by tests that need to write telemetry.
// Ingest authentication is always enforced, so every ingest request needs a key.
const testIngestKey = "test-ingest-key"

func newTestServerDeps(t *testing.T) (http.Handler, *ingest.Buffer, *auth.Service) {
	t.Helper()
	return newTestServerDepsWithKeys(t, true)
}

// newTestServerDepsWithKeys builds the test server; seedIngestKey controls whether the
// shared testIngestKey exists in the auth DB (false = no keys at all, ingest fails closed).
func newTestServerDepsWithKeys(t *testing.T, seedIngestKey bool) (http.Handler, *ingest.Buffer, *auth.Service) {
	t.Helper()
	engine := storage.NewMemoryStubEngine()
	buf := ingest.NewBuffer(100, time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })
	api := query.NewAPI(engine, false, testRegistry(t, authStore))
	api.SetIngestStats(buf)

	authSvc := auth.NewService(authStore, time.Hour)
	if seedIngestKey {
		authtest.SeedIngestKey(t, authStore, "test-ingest", testIngestKey)
	}
	authHandler := auth.NewHandler(authSvc)
	dd := ingest.NewDatadogHandler(buf)
	return NewHandlerWithOptions(otlp, api, authHandler, Options{Datadog: dd}), buf, authSvc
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

	// OTLP ingest requires a key even before admin setup; without one it is rejected.
	for _, path := range []string{"/v1/traces", "/v1/metrics", "/v1/logs"} {
		for _, withKey := range []bool{false, true} {
			ingReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
			ingReq.Header.Set("Content-Type", "application/json")
			want := http.StatusUnauthorized
			if withKey {
				ingReq.Header.Set("Authorization", "Bearer "+testIngestKey)
				want = http.StatusOK
			}
			ingRec := httptest.NewRecorder()
			h.ServeHTTP(ingRec, ingReq)
			if ingRec.Code != want {
				t.Fatalf("POST %s (key=%v) status = %d, want %d", path, withKey, ingRec.Code, want)
			}
		}
	}

	protectedPaths := []string{"/api/v1/services", "/api/v1/traces", "/api/v1/traces/search", "/api/v1/metrics", "/api/v1/logs/search", "/api/v1/logs"}
	for _, path := range protectedPaths {
		pReq := httptest.NewRequest(http.MethodGet, path, nil)
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s before setup = %d, want 401", path, pRec.Code)
		}
	}
	for _, path := range protectedPaths {
		pReq := httptest.NewRequest(http.MethodGet, path, nil)
		pReq.Header.Set("Authorization", "Bearer "+testIngestKey)
		pRec := httptest.NewRecorder()
		h.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s with ingest key alone = %d, want 401", path, pRec.Code)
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

func TestTraceRoutesRequireSessionNotIngestKey(t *testing.T) {
	h, _ := newTestServer(t)
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"trace-route-password"}`))
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("setup = %d: %s", setupRec.Code, setupRec.Body.String())
	}
	cookie := setupRec.Result().Cookies()[0]

	paths := []struct {
		path        string
		sessionCode int
	}{
		{"/api/v1/traces", http.StatusOK},
		{"/api/v1/traces/search", http.StatusOK},
		{"/api/v1/traces/0000000000000000000000000000000a", http.StatusNotFound},
	}
	for _, tc := range paths {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+testIngestKey)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s with ingest key = %d, want 401: %s", tc.path, rec.Code, rec.Body.String())
		}

		req = httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.AddCookie(cookie)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.sessionCode {
			t.Fatalf("GET %s with session = %d, want %d: %s", tc.path, rec.Code, tc.sessionCode, rec.Body.String())
		}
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
	ingReq.Header.Set("Authorization", "Bearer "+testIngestKey)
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
	traceReq.Header.Set("Authorization", "Bearer "+testIngestKey)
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
	metricReq.Header.Set("Authorization", "Bearer "+testIngestKey)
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
	logReq.Header.Set("Authorization", "Bearer "+testIngestKey)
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

func TestServerIngestAPIKeyAuth(t *testing.T) {
	h, _ := newTestServer(t)

	otlpPaths := []string{"/v1/traces", "/v1/metrics", "/v1/logs"}
	postOTLP := func(headerName, headerVal string) {
		t.Helper()
		for _, path := range otlpPaths {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			if headerName != "" {
				req.Header.Set(headerName, headerVal)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s (%s) = %d, want 200 (%s)", path, headerName, rec.Code, rec.Body.String())
			}
		}
	}
	assertOTLP401 := func(headerName, headerVal string) {
		t.Helper()
		for _, path := range otlpPaths {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			if headerName != "" {
				req.Header.Set(headerName, headerVal)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("POST %s (%s) = %d, want 401", path, headerName, rec.Code)
			}
		}
	}
	assertHealth200 := func() {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/health = %d, want 200", rec.Code)
		}
	}

	// 1. CORS preflight includes DELETE and X-API-Key
	optReq := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/ingest-keys/123", nil)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS = %d, want 204", optRec.Code)
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Methods"), "DELETE") {
		t.Fatalf("expected DELETE in Allow-Methods, got %q", optRec.Header().Get("Access-Control-Allow-Methods"))
	}
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Headers"), "X-API-Key") {
		t.Fatalf("expected X-API-Key in Allow-Headers, got %q", optRec.Header().Get("Access-Control-Allow-Headers"))
	}

	// 2. Seeded DB key active
	assertOTLP401("", "")
	assertOTLP401("Authorization", "Bearer wrong")
	assertOTLP401("X-API-Key", "wrong")
	postOTLP("Authorization", "Bearer "+testIngestKey)
	postOTLP("X-API-Key", testIngestKey)
	assertHealth200()

	// 3. Key lifecycle via admin HTTP endpoints (no keys at all is covered by
	//    TestServerIngestRejectedWhenNoKeysConfigured)
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"admin-password-123"}`))
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("setup = %d, want 201", setupRec.Code)
	}
	cookie := setupRec.Result().Cookies()[0]

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/ingest-keys", strings.NewReader(`{"name":"external-app"}`))
	createReq.AddCookie(cookie)
	createRec := httptest.NewRecorder()
	h.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create ingest key = %d, want 201 (%s)", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created key: %v", err)
	}

	assertOTLP401("", "")
	postOTLP("Authorization", "Bearer "+created.Token)
	postOTLP("X-API-Key", created.Token)
	assertHealth200()

	// Revoke immediately rejects on all 3 endpoints; health stays 200
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/ingest-keys/"+created.Key.ID, nil)
	delReq.AddCookie(cookie)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE ingest key = %d, want 200", delRec.Code)
	}

	assertOTLP401("Authorization", "Bearer "+created.Token)
	assertOTLP401("X-API-Key", created.Token)
	assertOTLP401("", "")
	assertHealth200()
}

func TestServerBrowserCORSPreflightAndAllowedOrigins(t *testing.T) {
	t.Run("default wildcard CORS allows browser OTel JS SDK headers on preflight", func(t *testing.T) {
		h, _ := newTestServer(t)

		req := httptest.NewRequest(http.MethodOptions, "/v1/traces", nil)
		req.Header.Set("Origin", "https://web.example.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "Content-Encoding, Authorization, traceparent")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS /v1/traces = %d, want 204", rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("Allow-Origin = %q, want *", rec.Header().Get("Access-Control-Allow-Origin"))
		}
		allowHeaders := rec.Header().Get("Access-Control-Allow-Headers")
		for _, want := range []string{"Content-Type", "Content-Encoding", "Authorization", "X-API-Key", "DD-API-KEY", "traceparent", "tracestate", "baggage"} {
			if !strings.Contains(allowHeaders, want) {
				t.Fatalf("Allow-Headers %q missing %q", allowHeaders, want)
			}
		}
	})

	t.Run("configured DUCKPARQ_CORS_ALLOWED_ORIGINS restricts origins", func(t *testing.T) {
		engine := storage.NewMemoryStubEngine()
		buf := ingest.NewBuffer(100, time.Second, engine)
		otlp := ingest.NewOTLPHandler(buf)
		authStore, err := auth.NewSQLiteStore(":memory:")
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		t.Cleanup(func() { _ = authStore.Close() })
		api := query.NewAPI(engine, false, testRegistry(t, authStore))
		authSvc := auth.NewService(authStore, time.Hour)
		authtest.SeedIngestKey(t, authStore, "test-ingest", testIngestKey)
		h := NewHandlerWithOptions(otlp, api, auth.NewHandler(authSvc), Options{
			CORSAllowedOrigins: []string{"https://allowed.example.com", "http://localhost:5173"},
		})

		reqAllowed := httptest.NewRequest(http.MethodOptions, "/v1/traces", nil)
		reqAllowed.Header.Set("Origin", "https://allowed.example.com")
		recAllowed := httptest.NewRecorder()
		h.ServeHTTP(recAllowed, reqAllowed)
		if recAllowed.Code != http.StatusNoContent {
			t.Fatalf("allowed OPTIONS = %d, want 204", recAllowed.Code)
		}
		if recAllowed.Header().Get("Access-Control-Allow-Origin") != "https://allowed.example.com" {
			t.Fatalf("Allow-Origin = %q, want https://allowed.example.com", recAllowed.Header().Get("Access-Control-Allow-Origin"))
		}
		if recAllowed.Header().Get("Vary") != "Origin" {
			t.Fatalf("Vary = %q, want Origin", recAllowed.Header().Get("Vary"))
		}

		reqBlocked := httptest.NewRequest(http.MethodOptions, "/v1/traces", nil)
		reqBlocked.Header.Set("Origin", "https://evil.example.com")
		recBlocked := httptest.NewRecorder()
		h.ServeHTTP(recBlocked, reqBlocked)
		if recBlocked.Code != http.StatusNoContent {
			t.Fatalf("blocked OPTIONS = %d, want 204", recBlocked.Code)
		}
		if got := recBlocked.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected empty Allow-Origin for disallowed origin, got %q", got)
		}
	})
}

func TestServerBufferBackpressure429AndStatsEndpoints(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	buf := ingest.NewBufferWithMaxRecords(100, 1, 2*time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })
	api := query.NewAPI(engine, false, testRegistry(t, authStore))
	api.SetIngestStats(buf)
	authSvc := auth.NewService(authStore, time.Hour)
	authtest.SeedIngestKey(t, authStore, "test-ingest", testIngestKey)
	h := NewHandler(otlp, api, auth.NewHandler(authSvc), "")

	traceJSON := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}}]},"scopeSpans":[{"spans":[{"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060708","name":"op"}]}]}]}`

	req1 := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader(traceJSON))
	req1.Header.Set("Authorization", "Bearer "+testIngestKey)
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first POST /v1/traces = %d, want 200", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader(traceJSON))
	req2.Header.Set("Authorization", "Bearer "+testIngestKey)
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second POST /v1/traces = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", rec2.Header().Get("Retry-After"))
	}

	// /api/v1/health exposes ingest counters
	hReq := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d, want 200", hRec.Code)
	}
	var healthBody map[string]any
	if err := json.Unmarshal(hRec.Body.Bytes(), &healthBody); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}
	ingestStats, ok := healthBody["ingest"].(map[string]any)
	if !ok {
		t.Fatalf("expected ingest object on /api/v1/health, got %+v", healthBody)
	}
	if ingestStats["accepted_spans"] != float64(1) || ingestStats["dropped_records"] != float64(1) {
		t.Fatalf("unexpected health ingest stats: %+v", ingestStats)
	}

	// /api/v1/stats requires auth and returns ingest stats once authenticated
	unauthStats := httptest.NewRecorder()
	h.ServeHTTP(unauthStats, httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil))
	if unauthStats.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/v1/stats = %d, want 401", unauthStats.Code)
	}

	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"stats-admin-password"}`)))
	cookie := setupRec.Result().Cookies()[0]

	statsReq := httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil)
	statsReq.AddCookie(cookie)
	statsRec := httptest.NewRecorder()
	h.ServeHTTP(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/stats = %d, want 200", statsRec.Code)
	}
	var statsBody map[string]any
	if err := json.Unmarshal(statsRec.Body.Bytes(), &statsBody); err != nil {
		t.Fatalf("unmarshal stats: %v", err)
	}
	if statsObj, ok := statsBody["ingest"].(map[string]any); !ok || statsObj["max_records"] != float64(1) {
		t.Fatalf("unexpected /api/v1/stats body: %+v", statsBody)
	}
}

func TestServerDuckLakeFullFidelityEndToEnd(t *testing.T) {
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: ":memory:",
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	buf := ingest.NewBuffer(100, time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })
	api := query.NewAPI(engine, false, testRegistry(t, authStore))
	api.SetIngestStats(buf)
	authSvc := auth.NewService(authStore, time.Hour)
	authtest.SeedIngestKey(t, authStore, "test-ingest", testIngestKey)
	h := NewHandler(otlp, api, auth.NewHandler(authSvc), "")

	// Ingest trace with exception event, status_message, and link
	traceJSON := `{
		"resourceSpans": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "billing"}}]},
			"scopeSpans": [{
				"scope": {"name": "tracer-js", "version": "1.0.0"},
				"spans": [{
					"traceId": "AQIDBAUGBwgJCgsMDQ4PEA==",
					"spanId": "ERITFBUWFxg=",
					"traceState": "rojo=1",
					"name": "charge",
					"kind": 2,
					"startTimeUnixNano": "1700000000000000000",
					"endTimeUnixNano": "1700000000050000000",
					"status": {"code": 2, "message": "upstream timeout"},
					"events": [{
						"timeUnixNano": "1700000000025000000",
						"name": "exception",
						"attributes": [
							{"key": "exception.type", "value": {"stringValue": "TimeoutError"}},
							{"key": "exception.message", "value": {"stringValue": "deadline exceeded"}}
						]
					}],
					"links": [{
						"traceId": "qrvM3e7/ABEiM0RVZneImQ==",
						"spanId": "ISIjJCUmJyg=",
						"attributes": [{"key": "kind", "value": {"stringValue": "retry"}}]
					}]
				}]
			}]
		}]
	}`
	traceReq := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader(traceJSON))
	traceReq.Header.Set("Authorization", "Bearer "+testIngestKey)
	traceReq.Header.Set("Content-Type", "application/json")
	traceRec := httptest.NewRecorder()
	h.ServeHTTP(traceRec, traceReq)
	if traceRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/traces = %d: %s", traceRec.Code, traceRec.Body.String())
	}

	// Ingest histogram + cumulative sum
	metricJSON := `{
		"resourceMetrics": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "billing"}}]},
			"scopeMetrics": [{
				"scope": {"name": "meter-js", "version": "1.0.0"},
				"metrics": [{
					"name": "charge.latency",
					"unit": "ms",
					"histogram": {
						"aggregationTemporality": 2,
						"dataPoints": [{
							"startTimeUnixNano": "1700000000000000000",
							"timeUnixNano": "1700000000050000000",
							"count": "3",
							"sum": 45,
							"min": 5,
							"max": 25,
							"explicitBounds": [10, 50],
							"bucketCounts": ["1", "2", "0"]
						}]
					}
				}]
			}]
		}]
	}`
	metricReq := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader(metricJSON))
	metricReq.Header.Set("Authorization", "Bearer "+testIngestKey)
	metricReq.Header.Set("Content-Type", "application/json")
	metricRec := httptest.NewRecorder()
	h.ServeHTTP(metricRec, metricReq)
	if metricRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/metrics = %d: %s", metricRec.Code, metricRec.Body.String())
	}

	// Ingest log with severity_number and observed_timestamp
	logJSON := `{
		"resourceLogs": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "billing"}}]},
			"scopeLogs": [{
				"logRecords": [{
					"timeUnixNano": "1700000000000000000",
					"observedTimeUnixNano": "1700000000010000000",
					"severityNumber": 17,
					"severityText": "ERROR",
					"eventName": "billing.failed",
					"body": {"stringValue": "charge failed"},
					"traceId": "AQIDBAUGBwgJCgsMDQ4PEA==",
					"spanId": "ERITFBUWFxg="
				}]
			}]
		}]
	}`
	logReq := httptest.NewRequest(http.MethodPost, "/v1/logs", strings.NewReader(logJSON))
	logReq.Header.Set("Authorization", "Bearer "+testIngestKey)
	logReq.Header.Set("Content-Type", "application/json")
	logRec := httptest.NewRecorder()
	h.ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/logs = %d: %s", logRec.Code, logRec.Body.String())
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}

	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"duckdb-e2e-password"}`)))
	cookie := setupRec.Result().Cookies()[0]

	getJSON := func(path string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return out
	}

	tracesOut := getJSON("/api/v1/traces?service=billing")
	spansSlice := tracesOut["spans"].([]any)
	sp := spansSlice[0].(map[string]any)
	if sp["status_message"] != "upstream timeout" || sp["trace_state"] != "rojo=1" || sp["scope_name"] != "tracer-js" {
		t.Fatalf("unexpected trace API payload: %+v", sp)
	}
	if events := sp["events"].([]any); len(events) != 1 || events[0].(map[string]any)["name"] != "exception" {
		t.Fatalf("unexpected trace events API payload: %+v", sp["events"])
	}
	if links := sp["links"].([]any); len(links) != 1 || links[0].(map[string]any)["trace_id"] != "aabbccddeeff00112233445566778899" {
		t.Fatalf("unexpected trace links API payload: %+v", sp["links"])
	}

	metricsOut := getJSON("/api/v1/metrics?service=billing")
	mp := metricsOut["metrics"].([]any)[0].(map[string]any)
	if mp["aggregation_temporality"] != "CUMULATIVE" {
		t.Fatalf("unexpected metric temporality: %+v", mp)
	}
	hist := mp["histogram"].(map[string]any)
	if hist["count"] != float64(3) || len(hist["explicit_bounds"].([]any)) != 2 || len(hist["bucket_counts"].([]any)) != 3 {
		t.Fatalf("unexpected metric histogram API payload: %+v", hist)
	}

	logsOut := getJSON("/api/v1/logs?service=billing")
	lg := logsOut["logs"].([]any)[0].(map[string]any)
	if lg["severity_number"] != float64(17) || lg["event_name"] != "billing.failed" || lg["observed_timestamp"] == nil {
		t.Fatalf("unexpected log API payload: %+v", lg)
	}
}

func TestServerDatadogEndToEndAndAuth(t *testing.T) {
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: ":memory:",
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	buf := ingest.NewBuffer(100, time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	dd := ingest.NewDatadogHandler(buf)
	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = authStore.Close() })
	api := query.NewAPI(engine, false, testRegistry(t, authStore))
	api.SetIngestStats(buf)
	authSvc := auth.NewService(authStore, time.Hour)
	authtest.SeedIngestKey(t, authStore, "dd-secret", "dd-secret-key")

	h := NewHandlerWithOptions(otlp, api, auth.NewHandler(authSvc), Options{Datadog: dd})

	// 1. Unauthenticated Datadog routes fail with 401; SPA fallback still serves 200 HTML.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/validate"},
		{http.MethodGet, "/info"},
		{http.MethodPost, "/api/v2/logs"},
		{http.MethodPost, "/v1/input"},
		{http.MethodPost, "/v1/input/wrong-key"},
		{http.MethodPost, "/api/v2/series"},
		{http.MethodPost, "/api/v1/series"},
		{http.MethodPost, "/api/v1/distribution_points"},
		{http.MethodPost, "/api/v1/sketches"},
		{http.MethodPost, "/v0.4/traces"},
		{http.MethodPost, "/v0.3/traces"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	spaReq := httptest.NewRequest(http.MethodGet, "/traces", nil)
	spaRec := httptest.NewRecorder()
	h.ServeHTTP(spaRec, spaReq)
	if spaRec.Code != http.StatusOK || !strings.Contains(spaRec.Body.String(), "duckparq") {
		t.Fatalf("SPA fallback /traces = %d", spaRec.Code)
	}

	// 2. Validate & /info succeed with DD-API-KEY
	valReq := httptest.NewRequest(http.MethodGet, "/api/v1/validate", nil)
	valReq.Header.Set("DD-API-KEY", "dd-secret-key")
	valRec := httptest.NewRecorder()
	h.ServeHTTP(valRec, valReq)
	if valRec.Code != http.StatusOK || !strings.Contains(valRec.Body.String(), `"valid":true`) {
		t.Fatalf("GET /api/v1/validate = %d (%s)", valRec.Code, valRec.Body.String())
	}

	infoReq := httptest.NewRequest(http.MethodGet, "/info", nil)
	infoReq.Header.Set("DD-API-KEY", "dd-secret-key")
	infoRec := httptest.NewRecorder()
	h.ServeHTTP(infoRec, infoReq)
	if infoRec.Code != http.StatusOK || !strings.Contains(infoRec.Body.String(), "/v0.4/traces") {
		t.Fatalf("GET /info = %d (%s)", infoRec.Code, infoRec.Body.String())
	}

	// 3. Ingest Datadog MsgPack trace, v2 metric, and gzipped v2 log + /v1/input/{apiKey} log
	traceBytes, err := msgpack.Marshal([][]map[string]any{
		{
			{
				"trace_id":  uint64(98765),
				"span_id":   uint64(1111),
				"parent_id": uint64(0),
				"name":      "http.request",
				"resource":  "GET /checkout",
				"service":   "dd-checkout",
				"type":      "web",
				"start":     int64(1700000000_000_000_000),
				"duration":  int64(42_000_000),
				"error":     0,
				"meta":      map[string]string{"env": "prod"},
			},
		},
	})
	if err != nil {
		t.Fatalf("msgpack.Marshal: %v", err)
	}
	trReq := httptest.NewRequest(http.MethodPost, "/v0.4/traces", bytes.NewReader(traceBytes))
	trReq.Header.Set("Content-Type", "application/msgpack")
	trReq.Header.Set("DD-API-KEY", "dd-secret-key")
	trRec := httptest.NewRecorder()
	h.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("POST /v0.4/traces = %d (%s)", trRec.Code, trRec.Body.String())
	}

	metReq := httptest.NewRequest(http.MethodPost, "/api/v2/series", strings.NewReader(`{
		"series": [{
			"metric": "checkout.orders",
			"type": 1,
			"points": [{"timestamp": 1700000000, "value": 5}],
			"tags": ["service:dd-checkout", "env:prod"]
		}]
	}`))
	metReq.Header.Set("Content-Type", "application/json")
	metReq.Header.Set("DD-API-KEY", "dd-secret-key")
	metRec := httptest.NewRecorder()
	h.ServeHTTP(metRec, metReq)
	if metRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v2/series = %d (%s)", metRec.Code, metRec.Body.String())
	}

	var logGz bytes.Buffer
	gz := gzip.NewWriter(&logGz)
	_, _ = gz.Write([]byte(`[{"message":"checkout ok","service":"dd-checkout","status":"info","dd.trace_id":"98765","dd.span_id":"1111","ddtags":"env:prod"}]`))
	_ = gz.Close()

	logReq := httptest.NewRequest(http.MethodPost, "/api/v2/logs", &logGz)
	logReq.Header.Set("Content-Type", "application/json")
	logReq.Header.Set("Content-Encoding", "gzip")
	logReq.Header.Set("DD-API-KEY", "dd-secret-key")
	logRec := httptest.NewRecorder()
	h.ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v2/logs = %d (%s)", logRec.Code, logRec.Body.String())
	}

	pathLogReq := httptest.NewRequest(http.MethodPost, "/v1/input/dd-secret-key", strings.NewReader(`{"message":"legacy input","service":"dd-checkout","status":"warn"}`))
	pathLogReq.Header.Set("Content-Type", "application/json")
	pathLogRec := httptest.NewRecorder()
	h.ServeHTTP(pathLogRec, pathLogReq)
	if pathLogRec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/input/{apiKey} = %d (%s)", pathLogRec.Code, pathLogRec.Body.String())
	}

	// OTLP route still works alongside Datadog routes
	otlpReq := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader("{}"))
	otlpReq.Header.Set("Content-Type", "application/json")
	otlpReq.Header.Set("DD-API-KEY", "dd-secret-key")
	otlpRec := httptest.NewRecorder()
	h.ServeHTTP(otlpRec, otlpReq)
	if otlpRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/traces = %d", otlpRec.Code)
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}

	// 4. Query DuckDB via /api/v1/* and verify correlated trace_id & span_id
	setupRec := httptest.NewRecorder()
	h.ServeHTTP(setupRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"dd-e2e-admin-password"}`)))
	cookie := setupRec.Result().Cookies()[0]

	queryMap := func(path string) map[string]any {
		t.Helper()
		qReq := httptest.NewRequest(http.MethodGet, path, nil)
		qReq.AddCookie(cookie)
		qRec := httptest.NewRecorder()
		h.ServeHTTP(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, qRec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(qRec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return out
	}

	traces := queryMap("/api/v1/traces?service=dd-checkout")
	if traces["count"] != float64(1) {
		t.Fatalf("expected 1 trace span, got %+v", traces)
	}
	sp := traces["spans"].([]any)[0].(map[string]any)

	metrics := queryMap("/api/v1/metrics?service=dd-checkout")
	if metrics["count"] != float64(1) {
		t.Fatalf("expected 1 metric, got %+v", metrics)
	}

	logs := queryMap("/api/v1/logs?service=dd-checkout")
	if logs["count"] != float64(2) {
		t.Fatalf("expected 2 logs, got %+v", logs)
	}
	var correlated bool
	for _, item := range logs["logs"].([]any) {
		lg := item.(map[string]any)
		if lg["trace_id"] == sp["trace_id"] && lg["span_id"] == sp["span_id"] && lg["trace_id"] != "" {
			correlated = true
		}
	}
	if !correlated {
		t.Fatalf("expected correlated trace_id/span_id between span (%v/%v) and logs (%+v)", sp["trace_id"], sp["span_id"], logs["logs"])
	}
}

// TestServerIngestRejectedWhenNoKeysConfigured guards the fail-closed invariant:
// with no keys in the auth DB, no ingest route accepts a request, with or
// without credentials. There must be no "open" mode that a public deployment can
// fall into by forgetting to configure a key.
func TestServerIngestRejectedWhenNoKeysConfigured(t *testing.T) {
	h, _, _ := newTestServerDepsWithKeys(t, false)

	routes := []struct{ method, path string }{
		{http.MethodPost, "/v1/traces"},
		{http.MethodPost, "/v1/metrics"},
		{http.MethodPost, "/v1/logs"},
		{http.MethodGet, "/api/v1/validate"},
		{http.MethodGet, "/info"},
		{http.MethodPost, "/api/v2/logs"},
		{http.MethodPost, "/v1/input"},
		{http.MethodPost, "/v1/input/anything"},
		{http.MethodPost, "/api/v2/series"},
		{http.MethodPost, "/api/v1/series"},
		{http.MethodPost, "/api/v1/distribution_points"},
		{http.MethodPost, "/api/v1/sketches"},
		{http.MethodPost, "/v0.4/traces"},
		{http.MethodPut, "/v0.4/traces"},
		{http.MethodPost, "/v0.3/traces"},
		{http.MethodPut, "/v0.3/traces"},
	}
	for _, rt := range routes {
		for _, hdr := range []map[string]string{
			nil,
			{"Authorization": "Bearer "},
			{"Authorization": "Bearer anything"},
			{"X-API-Key": "anything"},
			{"DD-API-KEY": "anything"},
		} {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader("{}"))
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s with %v and no keys configured = %d, want 401", rt.method, rt.path, hdr, rec.Code)
			}
		}
	}
}

func TestWidgetRoutesRequireAuthentication(t *testing.T) {
	h, _ := newTestServer(t)
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/query"},
		{http.MethodGet, "/api/v1/query/names"},
		{http.MethodGet, "/api/v1/query/attributes"},
		{http.MethodGet, "/api/v1/metrics/discover?start=1700000000&end=1700003600"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(route.method, route.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s => %d", route.method, route.path, rec.Code)
		}
	}
}
