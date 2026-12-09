package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

func newTestServer(t *testing.T) (http.Handler, *auth.Service) {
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
	return NewHandler(otlp, api, authHandler, ""), authSvc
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
		ingRec := httptest.NewRecorder()
		h.ServeHTTP(ingRec, ingReq)
		if ingRec.Code != http.StatusAccepted {
			t.Fatalf("POST %s status = %d, want 202", path, ingRec.Code)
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
	ingRec := httptest.NewRecorder()
	h.ServeHTTP(ingRec, ingReq)
	if ingRec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/traces = %d, want 202", ingRec.Code)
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
