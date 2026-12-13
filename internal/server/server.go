package server

import (
	"github.com/championswimmer/duckparq/internal/settings"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/mcp"
	"github.com/championswimmer/duckparq/internal/query"
)

const (
	corsAllowMethods = "GET, POST, PUT, DELETE, OPTIONS"
	corsAllowHeaders = "Content-Type, Content-Encoding, Authorization, X-API-Key, DD-API-KEY, traceparent, tracestate, baggage"
	corsMaxAge       = "86400"
)

// Options configures optional HTTP server middleware and routing behavior.
type Options struct {
	StaticDir          string
	CORSAllowedOrigins []string
	Datadog            *ingest.DatadogHandler
	Settings           *settings.Store
	Dashboards         *dashboards.Store
}

// NewHandler wires OTLP ingestion routes, Auth routes, Query API routes,
// CORS middleware, and static React SPA serving into a single http.Handler.
func NewHandler(otlp *ingest.OTLPHandler, api *query.API, authHandler *auth.Handler, staticDir string) http.Handler {
	return NewHandlerWithOptions(otlp, api, authHandler, Options{
		StaticDir: staticDir,
	})
}

// NewHandlerWithOptions builds the root HTTP handler with explicit Options.
func NewHandlerWithOptions(otlp *ingest.OTLPHandler, api *query.API, authHandler *auth.Handler, opts Options) http.Handler {
	mux := http.NewServeMux()

	// OTLP HTTP ingestion (protected by ingest API key middleware when configured)
	mux.HandleFunc("POST /v1/traces", authHandler.RequireIngestAuth(otlp.HandleTraces))
	mux.HandleFunc("POST /v1/metrics", authHandler.RequireIngestAuth(otlp.HandleMetrics))
	mux.HandleFunc("POST /v1/logs", authHandler.RequireIngestAuth(otlp.HandleLogs))

	// Datadog Agent API key validation & native Datadog HTTP intake
	mux.HandleFunc("GET /api/v1/validate", authHandler.RequireIngestAuth(authHandler.HandleValidate))
	if opts.Datadog != nil {
		mux.HandleFunc("POST /api/v2/logs", authHandler.RequireIngestAuth(opts.Datadog.HandleLogs))
		mux.HandleFunc("POST /v1/input", authHandler.RequireIngestAuth(opts.Datadog.HandleLogs))
		mux.HandleFunc("POST /v1/input/{apiKey}", authHandler.RequireIngestAuth(opts.Datadog.HandleLogs))
		mux.HandleFunc("POST /api/v2/series", authHandler.RequireIngestAuth(opts.Datadog.HandleSeriesV2))
		mux.HandleFunc("POST /api/v1/series", authHandler.RequireIngestAuth(opts.Datadog.HandleSeriesV1))
		mux.HandleFunc("POST /api/v1/distribution_points", authHandler.RequireIngestAuth(opts.Datadog.HandleDistributionPoints))
		mux.HandleFunc("POST /api/v1/sketches", authHandler.RequireIngestAuth(opts.Datadog.HandleSketches))
		mux.HandleFunc("GET /info", authHandler.RequireIngestAuth(opts.Datadog.HandleInfo))
		mux.HandleFunc("POST /v0.4/traces", authHandler.RequireIngestAuth(opts.Datadog.HandleTraces))
		mux.HandleFunc("PUT /v0.4/traces", authHandler.RequireIngestAuth(opts.Datadog.HandleTraces))
		mux.HandleFunc("POST /v0.3/traces", authHandler.RequireIngestAuth(opts.Datadog.HandleTraces))
		mux.HandleFunc("PUT /v0.3/traces", authHandler.RequireIngestAuth(opts.Datadog.HandleTraces))
	}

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

	mux.HandleFunc("GET /api/v1/auth/agent-keys", authHandler.RequireAuth(authHandler.HandleListAgentKeys))
	mux.HandleFunc("POST /api/v1/auth/agent-keys", authHandler.RequireAuth(authHandler.HandleCreateAgentKey))
	mux.HandleFunc("DELETE /api/v1/auth/agent-keys/{id}", authHandler.RequireAuth(authHandler.HandleRevokeAgentKey))
	mux.HandleFunc("POST /api/v1/auth/agent-keys/{id}/revoke", authHandler.RequireAuth(authHandler.HandleRevokeAgentKey))

	if opts.Dashboards != nil {
		opts.Dashboards.RegisterRoutes(mux, authHandler.RequireAuth)
	}
	if opts.Settings != nil {
		opts.Settings.RegisterRoutes(mux, authHandler.RequireAuth)
	}

	// Protected Query REST API: session OR read-only agent key (GET/HEAD and POST /api/v1/query only);
	// PUT /api/v1/service-tags and dashboards stay session-only.
	mux.HandleFunc("POST /api/v1/query", authHandler.RequireReadAuth(api.HandleAggregate))
	mux.HandleFunc("GET /api/v1/query/names", authHandler.RequireReadAuth(api.HandleQueryNames))
	mux.HandleFunc("GET /api/v1/query/attributes", authHandler.RequireReadAuth(api.HandleQueryAttributes))
	mux.HandleFunc("GET /api/v1/stats", authHandler.RequireReadAuth(api.HandleStats))
	mux.HandleFunc("GET /api/v1/tags", authHandler.RequireReadAuth(api.HandleTags))
	mux.HandleFunc("PUT /api/v1/service-tags", authHandler.RequireAuth(api.HandleReplaceTags))
	mux.HandleFunc("GET /api/v1/services", authHandler.RequireReadAuth(api.HandleServices))
	mux.HandleFunc("GET /api/v1/traces/search", authHandler.RequireReadAuth(api.HandleTraceSearch))
	mux.HandleFunc("GET /api/v1/traces/{trace_id}", authHandler.RequireReadAuth(api.HandleTraceDetail))
	mux.HandleFunc("GET /api/v1/traces", authHandler.RequireReadAuth(api.HandleTraces))
	mux.HandleFunc("GET /api/v1/metrics", authHandler.RequireReadAuth(api.HandleMetrics))
	mux.HandleFunc("GET /api/v1/logs/search", authHandler.RequireReadAuth(api.HandleLogSearch))
	mux.HandleFunc("GET /api/v1/metrics/discover", authHandler.RequireReadAuth(api.HandleMetricDiscovery))
	mux.HandleFunc("GET /api/v1/logs", authHandler.RequireReadAuth(api.HandleLogs))

	// Read-only MCP endpoint (Streamable HTTP). It is bearer-only (agent key) and
	// every tool call re-enters the mux below with the caller's Authorization
	// header, so the REST API boundary, not MCP, enforces permissions. It is
	// registered for all methods so it never falls through to the SPA catch-all.
	mcpHandler := mcp.NewHTTPHandler(mcp.NewHandlerBackend(mux), mcp.Options{
		Name:           "duckparq",
		AllowedOrigins: opts.CORSAllowedOrigins,
	})
	mux.HandleFunc("/mcp", authHandler.RequireAgentAuth(mcpHandler.ServeHTTP))
	// Unknown API paths (and wrong methods on known ones) get a JSON 404 rather than
	// falling through to the SPA's 200 HTML, so clients can tell nothing was served.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	})
	// MCP clients probe OAuth discovery after a 401; answer with JSON 404, not the SPA.
	mux.HandleFunc("/.well-known/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	})

	// Static SPA or fallback status page
	mux.Handle("/", spaHandler(opts.StaticDir))

	return withCORS(mux, opts.CORSAllowedOrigins)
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

func withCORS(next http.Handler, allowedOrigins []string) http.Handler {
	allowAll := len(allowedOrigins) == 0 || slices.Contains(allowedOrigins, "*")
	normalized := make([]string, 0, len(allowedOrigins))
	for _, o := range allowedOrigins {
		trimmed := strings.TrimRight(strings.TrimSpace(o), "/")
		if trimmed != "" {
			normalized = append(normalized, trimmed)
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allowAll {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else {
			w.Header().Add("Vary", "Origin")
			if origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/"); origin != "" && isOriginAllowed(origin, normalized) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			}
		}
		w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
		w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
		w.Header().Set("Access-Control-Max-Age", corsMaxAge)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isOriginAllowed(origin string, allowed []string) bool {
	for _, candidate := range allowed {
		if strings.EqualFold(origin, candidate) {
			return true
		}
	}
	return false
}
