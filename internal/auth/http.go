package auth

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// SessionCookieName is the cookie storing the opaque session token.
	SessionCookieName = "duckparq_session"

	maxAuthBodyBytes = 8 << 10
	loginRateLimit   = 10
	loginRateWindow  = time.Minute
)

type contextKey struct{}

// UserFromContext returns the authenticated user stored by RequireAuth, if any.
func UserFromContext(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(contextKey{}).(User)
	return u, ok
}

// Handler exposes HTTP authentication endpoints and middleware.
type Handler struct {
	service *Service
	limiter *rateLimiter
}

// NewHandler creates an auth HTTP handler backed by service.
func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
		limiter: newRateLimiter(loginRateLimit, loginRateWindow),
	}
}

type passwordRequest struct {
	Password string `json:"password"`
}

type createIngestKeyRequest struct {
	Name string `json:"name"`
}

// HandleStatus returns whether initial admin setup has completed and whether the caller
// has an active session. Unauthenticated callers never see envPasswordActive.
func (h *Handler) HandleStatus(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	initialized, err := h.service.IsInitialized(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to check auth status")
		return
	}

	if initialized {
		if token := readSessionCookie(r); token != "" {
			if user, err := h.service.Authenticate(r.Context(), token); err == nil {
				writeJSON(w, http.StatusOK, h.authenticatedPayload(user))
				return
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"initialized":   initialized,
		"authenticated": false,
	})
}

// HandleSetup completes first-time Trust-on-First-Use admin password creation.
func (h *Handler) HandleSetup(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	req, ok := decodePasswordRequest(w, r)
	if !ok {
		return
	}

	user, token, expiresAt, err := h.service.SetupInitialAdmin(r.Context(), req.Password)
	if err != nil {
		switch {
		case errors.Is(err, ErrWeakPassword):
			writeJSONError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, ErrAlreadyInitialized):
			writeJSONError(w, http.StatusConflict, "admin password is already configured")
		default:
			writeJSONError(w, http.StatusInternalServerError, "failed to initialize admin")
		}
		return
	}

	setSessionCookie(w, r, token, expiresAt)
	writeJSON(w, http.StatusCreated, h.authenticatedPayload(user))
}

// HandleLogin authenticates the single admin user and sets the session cookie.
func (h *Handler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	if allowed, retryAfter := h.limiter.Allow(clientIP(r)); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSONError(w, http.StatusTooManyRequests, "too many login attempts; please try again shortly")
		return
	}

	req, ok := decodePasswordRequest(w, r)
	if !ok {
		return
	}

	user, token, expiresAt, err := h.service.Login(r.Context(), req.Password)
	if err != nil {
		switch {
		case errors.Is(err, ErrSetupRequired):
			writeJSONError(w, http.StatusConflict, "admin setup is required before signing in")
		case errors.Is(err, ErrInvalidCredentials):
			writeJSONError(w, http.StatusUnauthorized, "invalid admin password")
		default:
			writeJSONError(w, http.StatusInternalServerError, "failed to authenticate")
		}
		return
	}

	setSessionCookie(w, r, token, expiresAt)
	writeJSON(w, http.StatusOK, h.authenticatedPayload(user))
}

// HandleLogout revokes the current session and clears the session cookie.
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	if token := readSessionCookie(r); token != "" {
		if err := h.service.Logout(r.Context(), token); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to log out")
			return
		}
	}

	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// RequireAuth protects API handlers by requiring a valid admin session cookie.
func (h *Handler) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if token := readSessionCookie(r); token != "" {
			if user, err := h.service.Authenticate(r.Context(), token); err == nil {
				ctx := context.WithValue(r.Context(), contextKey{}, user)
				next(w, r.WithContext(ctx))
				return
			}
		}

		initialized, err := h.service.IsInitialized(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to verify authentication state")
			return
		}
		if !initialized {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error":   "setup_required",
				"message": "admin onboarding is required",
			})
			return
		}

		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error":   "unauthorized",
			"message": "authentication required",
		})
	}
}

// RequireIngestAuth protects ingest endpoints using Authorization: Bearer <token>,
// X-API-Key: <token>, DD-API-KEY: <token>, dd-api-key query param, or {apiKey} path param
// when ingest authentication is active.
func (h *Handler) RequireIngestAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractIngestToken(r)
		if err := h.service.VerifyIngestToken(r.Context(), token); err != nil {
			if errors.Is(err, ErrInvalidCredentials) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="duckparq"`)
				writeJSON(w, http.StatusUnauthorized, map[string]string{
					"error":   "unauthorized",
					"message": "valid ingest API key required",
				})
				return
			}
			writeJSONError(w, http.StatusInternalServerError, "failed to verify ingest credentials")
			return
		}
		next(w, r)
	}
}

// HandleValidate implements Datadog Agent API key validation (GET /api/v1/validate).
// Wrap with RequireIngestAuth so valid keys return {"valid": true}.
func (h *Handler) HandleValidate(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)
	writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
}

// HandleListIngestKeys returns SQLite-managed ingest API keys and active auth metadata.
func (h *Handler) HandleListIngestKeys(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	keys, err := h.service.ListIngestKeys(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to list ingest keys")
		return
	}
	active, err := h.service.IsIngestAuthActive(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to check ingest auth state")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"keys":               keys,
		"envKeyCount":        h.service.EnvIngestKeyCount(),
		"ingestAuthRequired": h.service.IngestAuthRequired(),
		"ingestAuthActive":   active,
	})
}

// HandleCreateIngestKey creates a new SQLite-managed ingest API key and returns the raw token once.
func (h *Handler) HandleCreateIngestKey(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	var req createIngestKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}

	key, rawToken, err := h.service.CreateIngestKey(r.Context(), req.Name)
	if err != nil {
		if errors.Is(err, ErrInvalidIngestKeyName) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to create ingest key")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"key":   key,
		"token": rawToken,
	})
}

// HandleRevokeIngestKey revokes a SQLite-managed ingest API key by ID.
func (h *Handler) HandleRevokeIngestKey(w http.ResponseWriter, r *http.Request) {
	setNoStore(w)

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "ingest key id is required")
		return
	}

	key, err := h.service.RevokeIngestKey(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "ingest key not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to revoke ingest key")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"key": key,
	})
}

func extractIngestToken(r *http.Request) string {
	if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
		scheme, creds, ok := strings.Cut(authHeader, " ")
		if ok && strings.EqualFold(scheme, "Bearer") {
			if token := strings.TrimSpace(creds); token != "" {
				return token
			}
		}
	}
	if apiKey := strings.TrimSpace(r.Header.Get("X-API-Key")); apiKey != "" {
		return apiKey
	}
	if ddKey := strings.TrimSpace(r.Header.Get("DD-API-KEY")); ddKey != "" {
		return ddKey
	}
	if qKey := strings.TrimSpace(r.URL.Query().Get("dd-api-key")); qKey != "" {
		return qKey
	}
	if pathKey := strings.TrimSpace(r.PathValue("apiKey")); pathKey != "" {
		return pathKey
	}
	return ""
}

func (h *Handler) authenticatedPayload(user User) map[string]any {
	return map[string]any{
		"initialized":       true,
		"authenticated":     true,
		"user":              user,
		"envPasswordActive": h.service.EnvPasswordActive(),
	}
}

func decodePasswordRequest(w http.ResponseWriter, r *http.Request) (passwordRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	var req passwordRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
		return passwordRequest{}, false
	}
	return req, true
}

func readSessionCookie(r *http.Request) string {
	c, err := r.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func setNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
