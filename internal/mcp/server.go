package mcp

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Defaults for Options.
const (
	DefaultMaxResponseBytes = 200_000
	DefaultMaxWindow        = 30 * 24 * time.Hour
	DefaultWindow           = time.Hour
)

// Options tunes the MCP server. The zero value is usable.
type Options struct {
	// Name and Version identify the server to clients (defaults "duckparq", "dev").
	Name, Version string
	// MaxResponseBytes caps the serialized tool result envelope (default 200000).
	MaxResponseBytes int
	// MaxWindow is the longest time window a tool accepts (default 30d). Longer
	// windows are rejected with invalid_query, never clamped.
	MaxWindow time.Duration
	// DefaultWindow is used when no time input is given (default 1h).
	DefaultWindow time.Duration
	// AllowedOrigins lists extra Origin values accepted by the HTTP handler. An
	// Origin equal to the request Host is always accepted; no Origin is accepted.
	AllowedOrigins []string
	// Now overrides the clock (tests).
	Now func() time.Time
	// Logger receives diagnostics; it must never write to stdout (stdio transport).
	Logger *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.Name == "" {
		o.Name = "duckparq"
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	if o.MaxResponseBytes <= 0 {
		o.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if o.MaxWindow <= 0 {
		o.MaxWindow = DefaultMaxWindow
	}
	if o.DefaultWindow <= 0 {
		o.DefaultWindow = DefaultWindow
	}
	return o
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

const serverInstructions = `Duckparq is a small observability store (metrics, logs, traces) queried read-only through these tools.
Typical flows: get_instance_status (connection check) -> list_services -> discover_metrics -> query_metrics; search_logs -> get_trace (use the trace_id of a log record); search_traces -> get_trace.
All timestamps are UTC (RFC3339). Time-windowed tools take either since ("30m", "6h", "7d") or start/end; the default window is 1h and the maximum is 30d.
Logs and traces become visible only after the ingest flush interval (default 1m), so very recent data may be missing; an empty result is a valid success, not an error.
Every result is JSON {ok, window, count, empty, truncated, next_cursor, next, unit, data}; failures have isError=true and {ok:false, error:{kind,message}}.
When next_cursor is present, call the same tool again with cursor=<next_cursor>, the same filters and the same start/end shown in window.`

// NewServer builds the SDK server with every Duckparq tool registered. All
// REST access goes through b.
func NewServer(b Backend, opts Options) *sdk.Server {
	opts = opts.withDefaults()
	s := sdk.NewServer(&sdk.Implementation{Name: opts.Name, Title: "Duckparq", Version: opts.Version}, &sdk.ServerOptions{
		Instructions: serverInstructions,
		Logger:       opts.Logger,
	})
	registerTools(s, &toolkit{b: b, o: opts})
	return s
}

// NewHTTPHandler serves MCP over stateless Streamable HTTP with JSON
// responses. Only POST is accepted (GET and DELETE answer 405); an Origin
// header, when present, must match the request Host or Options.AllowedOrigins;
// the incoming Authorization header is forwarded to the Backend through the
// request context (see WithAuthorization).
func NewHTTPHandler(b Backend, opts Options) http.Handler {
	opts = opts.withDefaults()
	server := NewServer(b, opts)
	inner := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		Logger:       opts.Logger,
	})
	allowed := make(map[string]bool, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		allowed[strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/"))] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeHTTPError(w, http.StatusMethodNotAllowed, "method_not_allowed", "this MCP endpoint is stateless; use POST")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, r.Host, allowed) {
			writeHTTPError(w, http.StatusForbidden, "forbidden_origin", "origin not allowed")
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "" {
			r = r.WithContext(WithAuthorization(r.Context(), auth))
		}
		inner.ServeHTTP(w, r)
	})
}

func originAllowed(origin, host string, allowed map[string]bool) bool {
	if allowed[strings.ToLower(strings.TrimRight(origin, "/"))] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func writeHTTPError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(marshalNoEscape(map[string]string{"error": code, "message": msg}))
}
