package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
)

func newTestAuthMux(t *testing.T) (*Handler, *Service, *http.ServeMux) {
	t.Helper()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore error: %v", err)
	}

	t.Cleanup(func() { _ = store.Close() })

	svc := NewService(store, time.Hour)
	h := NewHandler(svc)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/auth/status", h.HandleStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", h.HandleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", h.HandleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", h.HandleLogout)
	mux.HandleFunc("GET /api/v1/auth/ingest-keys", h.RequireAuth(h.HandleListIngestKeys))
	mux.HandleFunc("POST /api/v1/auth/ingest-keys", h.RequireAuth(h.HandleCreateIngestKey))
	mux.HandleFunc("DELETE /api/v1/auth/ingest-keys/{id}", h.RequireAuth(h.HandleRevokeIngestKey))
	mux.HandleFunc("POST /api/v1/auth/ingest-keys/{id}/revoke", h.RequireAuth(h.HandleRevokeIngestKey))
	mux.HandleFunc("POST /v1/ingest-test", h.RequireIngestAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /v1/input/{apiKey}", h.RequireIngestAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /api/v1/validate", h.RequireIngestAuth(h.HandleValidate))
	mux.HandleFunc("GET /api/v1/protected", h.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusInternalServerError, "missing user in context")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"username": u.Username})
	}))
	return h, svc, mux
}

func TestRequireReadAuthTimingLogIsPrivacySafe(t *testing.T) {
	h, svc, _ := newTestAuthMux(t)
	_, token, _, err := svc.SetupInitialAdmin(t.Context(), "super-secret-pw")
	if err != nil {
		t.Fatalf("SetupInitialAdmin: %v", err)
	}

	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	const service = "private-customer-service"
	handler := h.RequireReadAuth(func(w http.ResponseWriter, r *http.Request) {
		for _, stage := range []string{
			diagnostics.StageQueryParams,
			diagnostics.StageRegistry,
			diagnostics.StageEngineAdmission,
			diagnostics.StageConnection,
			diagnostics.StageSQL,
			diagnostics.StageRows,
			diagnostics.StageMerge,
			diagnostics.StageResponse,
		} {
			diagnostics.StartStage(r.Context(), stage)()
		}
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services?service="+service, nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	output := log.String()
	for _, secret := range []string{token, service, "service=" + service, "SELECT ", req.URL.RawQuery} {
		if strings.Contains(output, secret) {
			t.Fatalf("timing log exposed %q: %s", secret, output)
		}
	}
	for _, safe := range []string{"operation=service_discovery", "outcome=ok", "auth=session", "stage.auth.count=1", "stage.sql.count=1"} {
		if !strings.Contains(output, safe) {
			t.Fatalf("timing log missing %q: %s", safe, output)
		}
	}
}

func TestRequireReadAuthLogsRejectedAndVerificationOutcomes(t *testing.T) {
	next := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

	t.Run("unauthorized", func(t *testing.T) {
		h, svc, _ := newTestAuthMux(t)
		if _, _, _, err := svc.SetupInitialAdmin(t.Context(), "super-secret-pw"); err != nil {
			t.Fatal(err)
		}
		output, rec := captureReadAuthLog(t, h, "", func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
		}, next)
		assertReadAuthLog(t, output, rec.Code, http.StatusUnauthorized, "outcome=unauthorized", "auth=none")
	})

	t.Run("forbidden", func(t *testing.T) {
		h, svc, _ := newTestAuthMux(t)
		if _, _, _, err := svc.SetupInitialAdmin(t.Context(), "super-secret-pw"); err != nil {
			t.Fatal(err)
		}
		_, token, err := svc.CreateAgentKey(t.Context(), "review-agent")
		if err != nil {
			t.Fatal(err)
		}
		output, rec := captureReadAuthLog(t, h, token, func() *http.Request {
			return httptest.NewRequest(http.MethodPut, "/api/v1/services", nil)
		}, next)
		assertReadAuthLog(t, output, rec.Code, http.StatusForbidden, "outcome=forbidden", "auth=agent_key")
		if strings.Contains(output, token) {
			t.Fatalf("credential leaked in log: %s", output)
		}
	})

	t.Run("verification error", func(t *testing.T) {
		store, err := NewSQLiteStore(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		h := NewHandler(NewService(store, time.Hour))
		_ = store.Close()
		output, rec := captureReadAuthLog(t, h, "dpqa_invalid", func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
		}, next)
		assertReadAuthLog(t, output, rec.Code, http.StatusInternalServerError, "outcome=error", "auth=agent_key")
	})

	t.Run("verification canceled", func(t *testing.T) {
		h, _, _ := newTestAuthMux(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		output, rec := captureReadAuthLog(t, h, "dpqa_canceled", func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/v1/services", nil).WithContext(ctx)
		}, next)
		assertReadAuthLog(t, output, rec.Code, http.StatusInternalServerError, "outcome=canceled", "auth=agent_key")
	})
}

func captureReadAuthLog(
	t *testing.T,
	h *Handler,
	token string,
	request func() *http.Request,
	next http.HandlerFunc,
) (string, *httptest.ResponseRecorder) {
	t.Helper()
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	r := request()
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.RequireReadAuth(next)(rec, r)
	return log.String(), rec
}

func assertReadAuthLog(t *testing.T, output string, gotStatus, wantStatus int, attrs ...string) {
	t.Helper()
	if gotStatus != wantStatus {
		t.Fatalf("status = %d, want %d; log=%s", gotStatus, wantStatus, output)
	}
	for _, attr := range attrs {
		if !strings.Contains(output, attr) {
			t.Fatalf("log missing %q: %s", attr, output)
		}
	}
	if strings.Count(output, "duckparq authenticated request timing") != 1 {
		t.Fatalf("expected exactly one timing log: %s", output)
	}
	if !strings.Contains(output, "stage.auth.count=1") {
		t.Fatalf("auth stage missing: %s", output)
	}
}

func TestHTTPAuthLifecycleAndCookies(t *testing.T) {
	_, _, mux := newTestAuthMux(t)

	// 1. Uninitialized status (does not expose envPasswordActive)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var status map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["initialized"] != false || status["authenticated"] != false {
		t.Fatalf("unexpected status: %+v", status)
	}
	if _, leaked := status["envPasswordActive"]; leaked {
		t.Fatalf("envPasswordActive leaked to unauthenticated caller: %+v", status)
	}

	// 2. Protected route before setup returns 401 setup_required
	protReq := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	protRec := httptest.NewRecorder()
	mux.ServeHTTP(protRec, protReq)
	if protRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET protected before setup = %d, want 401", protRec.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(protRec.Body.Bytes(), &errBody)
	if errBody["error"] != "setup_required" {
		t.Fatalf("expected setup_required error, got %+v", errBody)
	}

	// 3. Setup weak password -> 400
	weakReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"short"}`))
	weakRec := httptest.NewRecorder()
	mux.ServeHTTP(weakRec, weakReq)
	if weakRec.Code != http.StatusBadRequest {
		t.Fatalf("POST setup weak = %d, want 400", weakRec.Code)
	}

	// 4. Setup valid password via X-Forwarded-Proto: https -> 201 + Secure HttpOnly cookie
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"strong-password-1"}`))
	setupReq.Header.Set("X-Forwarded-Proto", "https")
	setupRec := httptest.NewRecorder()
	mux.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("POST setup valid = %d, want 201 (%s)", setupRec.Code, setupRec.Body.String())
	}
	cookies := setupRec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	sessCookie := cookies[0]
	if sessCookie.Name != SessionCookieName || !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected cookie attributes: %+v", sessCookie)
	}

	// 5. Protected route with cookie -> 200
	protReq2 := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	protReq2.AddCookie(sessCookie)
	protRec2 := httptest.NewRecorder()
	mux.ServeHTTP(protRec2, protReq2)
	if protRec2.Code != http.StatusOK {
		t.Fatalf("GET protected with cookie = %d, want 200", protRec2.Code)
	}

	// 6. Second setup -> 409
	setupAgainReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"strong-password-2"}`))
	setupAgainRec := httptest.NewRecorder()
	mux.ServeHTTP(setupAgainRec, setupAgainReq)
	if setupAgainRec.Code != http.StatusConflict {
		t.Fatalf("second POST setup = %d, want 409", setupAgainRec.Code)
	}

	// 7. Logout -> clears cookie, revokes session
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.AddCookie(sessCookie)
	logoutRec := httptest.NewRecorder()
	mux.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST logout = %d, want 200", logoutRec.Code)
	}

	protReq3 := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	protReq3.AddCookie(sessCookie)
	protRec3 := httptest.NewRecorder()
	mux.ServeHTTP(protRec3, protReq3)
	if protRec3.Code != http.StatusUnauthorized {
		t.Fatalf("GET protected after logout = %d, want 401", protRec3.Code)
	}
}

func TestHTTPLoginRateLimit(t *testing.T) {
	_, svc, mux := newTestAuthMux(t)
	if _, _, _, err := svc.SetupInitialAdmin(t.Context(), "valid-admin-pass"); err != nil {
		t.Fatalf("SetupInitialAdmin error: %v", err)
	}

	for i := range loginRateLimit {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"wrong-pass"}`))
		req.RemoteAddr = "203.0.113.10:4242"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"valid-admin-pass"}`))
	req.RemoteAddr = "203.0.113.10:4242"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited request status = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429 response")
	}
}

func TestHTTPIngestKeyManagementAndMiddleware(t *testing.T) {
	_, _, mux := newTestAuthMux(t)

	// Unauthenticated admin endpoints fail with 401.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/auth/ingest-keys", ""},
		{http.MethodPost, "/api/v1/auth/ingest-keys", `{"name":"prod"}`},
		{http.MethodDelete, "/api/v1/auth/ingest-keys/key-1", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without admin auth = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	// Setup admin session.
	setupReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", strings.NewReader(`{"password":"strong-password-1"}`))
	setupRec := httptest.NewRecorder()
	mux.ServeHTTP(setupRec, setupReq)
	if setupRec.Code != http.StatusCreated {
		t.Fatalf("setup = %d, want 201", setupRec.Code)
	}
	adminCookie := setupRec.Result().Cookies()[0]

	// Unconfigured ingest is rejected (fail closed; there is no open dev mode).
	devIngestReq := httptest.NewRequest(http.MethodPost, "/v1/ingest-test", nil)
	devIngestRec := httptest.NewRecorder()
	mux.ServeHTTP(devIngestRec, devIngestReq)
	if devIngestRec.Code != http.StatusUnauthorized {
		t.Fatalf("unconfigured ingest = %d, want 401", devIngestRec.Code)
	}

	// Empty name rejected with 400.
	badCreateReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/ingest-keys", strings.NewReader(`{"name":"  "}`))
	badCreateReq.AddCookie(adminCookie)
	badCreateRec := httptest.NewRecorder()
	mux.ServeHTTP(badCreateRec, badCreateReq)
	if badCreateRec.Code != http.StatusBadRequest {
		t.Fatalf("create blank name = %d, want 400", badCreateRec.Code)
	}

	// Create key -> 201 + no-store + one-time token.
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/ingest-keys", strings.NewReader(`{"name":"prod-collector"}`))
	createReq.AddCookie(adminCookie)
	createRec := httptest.NewRecorder()
	mux.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create key = %d, want 201 (%s)", createRec.Code, createRec.Body.String())
	}
	if createRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", createRec.Header().Get("Cache-Control"))
	}
	var createResp struct {
		Key   IngestKey `json:"key"`
		Token string    `json:"token"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if createResp.Key.ID == "" || createResp.Key.Name != "prod-collector" || createResp.Token == "" {
		t.Fatalf("unexpected create response: %+v", createResp)
	}
	if !strings.HasPrefix(createResp.Token, createResp.Key.KeyPrefix) {
		t.Fatalf("expected token %q to have prefix %q", createResp.Token, createResp.Key.KeyPrefix)
	}

	// List returns metadata without raw token or tokenHash.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/ingest-keys", nil)
	listReq.AddCookie(adminCookie)
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list keys = %d, want 200", listRec.Code)
	}
	if strings.Contains(listRec.Body.String(), createResp.Token) || strings.Contains(listRec.Body.String(), "tokenHash") {
		t.Fatalf("list response leaked secret/hash: %s", listRec.Body.String())
	}
	var listResp struct {
		Keys []IngestKey `json:"keys"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list response: %v", err)
	}
	if len(listResp.Keys) != 1 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	// Valid headers: Bearer, case-insensitive bearer, X-API-Key.
	for _, hdr := range []struct {
		name string
		val  string
	}{
		{"Authorization", "Bearer " + createResp.Token},
		{"Authorization", "bearer " + createResp.Token},
		{"X-API-Key", createResp.Token},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/ingest-test", nil)
		req.Header.Set(hdr.name, hdr.val)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest with %s = %d, want 200", hdr.name, rec.Code)
		}
	}

	// Missing, invalid, or Basic auth header -> 401 with WWW-Authenticate.
	for _, tc := range []struct {
		name string
		val  string
	}{
		{"", ""},
		{"Authorization", "Bearer wrong-token"},
		{"Authorization", "Basic dXNlcjpwYXNz"},
		{"X-API-Key", "wrong-token"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/ingest-test", nil)
		if tc.name != "" {
			req.Header.Set(tc.name, tc.val)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("invalid ingest (%s=%q) = %d, want 401", tc.name, tc.val, rec.Code)
		}
		if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Fatalf("expected WWW-Authenticate Bearer header, got %q", rec.Header().Get("WWW-Authenticate"))
		}
	}

	// Revoke via DELETE -> 200, and token immediately rejected.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/ingest-keys/"+createResp.Key.ID, nil)
	delReq.AddCookie(adminCookie)
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE ingest key = %d, want 200", delRec.Code)
	}

	revokedReq := httptest.NewRequest(http.MethodPost, "/v1/ingest-test", nil)
	revokedReq.Header.Set("Authorization", "Bearer "+createResp.Token)
	revokedRec := httptest.NewRecorder()
	mux.ServeHTTP(revokedRec, revokedReq)
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d, want 401", revokedRec.Code)
	}

	// Revoking unknown key -> 404; POST .../revoke also works for existing key.
	notFoundReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/ingest-keys/does-not-exist/revoke", nil)
	notFoundReq.AddCookie(adminCookie)
	notFoundRec := httptest.NewRecorder()
	mux.ServeHTTP(notFoundRec, notFoundReq)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("revoke missing key = %d, want 404", notFoundRec.Code)
	}

	reRevokeReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/ingest-keys/"+createResp.Key.ID+"/revoke", nil)
	reRevokeReq.AddCookie(adminCookie)
	reRevokeRec := httptest.NewRecorder()
	mux.ServeHTTP(reRevokeRec, reRevokeReq)
	if reRevokeRec.Code != http.StatusOK {
		t.Fatalf("POST revoke existing key = %d, want 200", reRevokeRec.Code)
	}
}

func TestHTTPDatadogAPIKeyAndValidate(t *testing.T) {
	_, svc, mux := newTestAuthMux(t)

	// With no keys configured, /api/v1/validate returns 401.
	devValReq := httptest.NewRequest(http.MethodGet, "/api/v1/validate", nil)
	devValRec := httptest.NewRecorder()
	mux.ServeHTTP(devValRec, devValReq)
	if devValRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/validate with no keys = %d, want 401", devValRec.Code)
	}

	// Enable ingest auth with two named keys.
	_, dbKey, err := svc.CreateIngestKey(t.Context(), "dd-agent")
	if err != nil {
		t.Fatalf("CreateIngestKey: %v", err)
	}
	_, dbKey2, err := svc.CreateIngestKey(t.Context(), "dd-agent-2")
	if err != nil {
		t.Fatalf("CreateIngestKey: %v", err)
	}

	for _, key := range []string{dbKey, dbKey2} {
		// DD-API-KEY header on /api/v1/validate
		valReq := httptest.NewRequest(http.MethodGet, "/api/v1/validate", nil)
		valReq.Header.Set("DD-API-KEY", key)
		valRec := httptest.NewRecorder()
		mux.ServeHTTP(valRec, valReq)
		if valRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/validate with DD-API-KEY = %d, want 200", valRec.Code)
		}
		var valBody map[string]bool
		if err := json.Unmarshal(valRec.Body.Bytes(), &valBody); err != nil || !valBody["valid"] {
			t.Fatalf("unexpected validate payload: %s", valRec.Body.String())
		}

		// dd-api-key query param on ingest
		qReq := httptest.NewRequest(http.MethodPost, "/v1/ingest-test?dd-api-key="+key, nil)
		qRec := httptest.NewRecorder()
		mux.ServeHTTP(qRec, qReq)
		if qRec.Code != http.StatusOK {
			t.Fatalf("POST with dd-api-key query = %d, want 200", qRec.Code)
		}

		// /v1/input/{apiKey} path param on ingest
		pReq := httptest.NewRequest(http.MethodPost, "/v1/input/"+key, nil)
		pRec := httptest.NewRecorder()
		mux.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusOK {
			t.Fatalf("POST /v1/input/{apiKey} = %d, want 200", pRec.Code)
		}
	}

	// Missing or invalid keys return 401 on /api/v1/validate and ingest routes.
	for _, tc := range []struct {
		method string
		target string
		hdrKey string
		hdrVal string
	}{
		{http.MethodGet, "/api/v1/validate", "", ""},
		{http.MethodGet, "/api/v1/validate", "DD-API-KEY", "wrong-key"},
		{http.MethodPost, "/v1/ingest-test?dd-api-key=wrong-key", "", ""},
		{http.MethodPost, "/v1/input/wrong-key", "", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		if tc.hdrKey != "" {
			req.Header.Set(tc.hdrKey, tc.hdrVal)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s (%s=%q) = %d, want 401", tc.method, tc.target, tc.hdrKey, tc.hdrVal, rec.Code)
		}
	}
}
