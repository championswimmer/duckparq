package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
