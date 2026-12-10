package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
)

// NewHandler wires OTLP ingestion routes, Auth routes, Query API routes,
// CORS middleware, and static React SPA serving into a single http.Handler.
func NewHandler(otlp *ingest.OTLPHandler, api *query.API, authHandler *auth.Handler, staticDir string) http.Handler {
	mux := http.NewServeMux()

	// OTLP HTTP ingestion (protected by ingest API key middleware when configured)
	mux.HandleFunc("POST /v1/traces", authHandler.RequireIngestAuth(otlp.HandleTraces))
	mux.HandleFunc("POST /v1/metrics", authHandler.RequireIngestAuth(otlp.HandleMetrics))
	mux.HandleFunc("POST /v1/logs", authHandler.RequireIngestAuth(otlp.HandleLogs))

	// Healthcheck & Auth endpoints
	mux.HandleFunc("GET /api/v1/health", api.HandleHealth)
	mux.HandleFunc("GET /api/v1/auth/status", authHandler.HandleStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", authHandler.HandleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", authHandler.HandleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", authHandler.HandleLogout)
	mux.HandleFunc("GET /api/v1/auth/ingest-keys", authHandler.RequireAuth(authHandler.HandleListIngestKeys))
	mux.HandleFunc("POST /api/v1/auth/ingest-keys", authHandler.RequireAuth(authHandler.HandleCreateIngestKey))
	mux.HandleFunc("DELETE /api/v1/auth/ingest-keys/{id}", authHandler.RequireAuth(authHandler.HandleRevokeIngestKey))
	mux.HandleFunc("POST /api/v1/auth/ingest-keys/{id}/revoke", authHandler.RequireAuth(authHandler.HandleRevokeIngestKey))

	// Protected Query REST API
	mux.HandleFunc("GET /api/v1/services", authHandler.RequireAuth(api.HandleServices))
	mux.HandleFunc("GET /api/v1/traces", authHandler.RequireAuth(api.HandleTraces))
	mux.HandleFunc("GET /api/v1/metrics", authHandler.RequireAuth(api.HandleMetrics))
	mux.HandleFunc("GET /api/v1/logs", authHandler.RequireAuth(api.HandleLogs))

	// Static SPA or fallback status page
	mux.Handle("/", spaHandler(staticDir))

	return withCORS(mux)
}

func spaHandler(staticDir string) http.Handler {
	if staticDir != "" {
		indexPath := filepath.Join(staticDir, "index.html")
		if info, err := os.Stat(indexPath); err == nil && !info.IsDir() {
			fs := http.FileServer(http.Dir(staticDir))
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqPath := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
				target := filepath.Join(staticDir, reqPath)
				if fi, err := os.Stat(target); err == nil && !fi.IsDir() {
					fs.ServeHTTP(w, r)
					return
				}
				http.ServeFile(w, r, indexPath)
			})
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>duckparq</title></head><body style="font-family:system-ui;background:#09090b;color:#fafafa;padding:2rem"><h1>duckparq</h1><p>Backend is running. Build the frontend (<code>make ui-build</code>) or run <code>make ui-dev</code> for the dashboard.</p><p>Healthcheck: <a href="/api/v1/health" style="color:#facc15">/api/v1/health</a></p></body></html>`))
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
