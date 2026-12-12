package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/auth/authtest"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/mcp"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

const (
	mcpTraceID  = "0123456789abcdef0123456789abcdef"
	mcpRootSpan = "00112233445566aa"
	mcpChildSpn = "00112233445566bb"
)

type mcpE2E struct {
	srv     *httptest.Server
	session []*http.Cookie
	// base is the start of the seeded window; the gauge has one point per minute from base+1m.
	base time.Time
	// agentKey is a DB-backed key, and agentID its id (for revocation).
	agentKey string
	agentID  string
}

func newMCPE2E(t *testing.T) *mcpE2E {
	t.Helper()
	root := t.TempDir()
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(root, "catalog.ducklake"),
		DataPath:    filepath.Join(root, "ducklake_data"),
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	store, err := auth.NewSQLiteStore(filepath.Join(root, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authSvc := auth.NewService(store, time.Hour)
	authtest.SeedIngestKey(t, store, "mcp-e2e-ingest", "mcp-e2e-ingest-key")
	buffer := ingest.NewBuffer(100000, time.Hour, engine)
	registry := testRegistry(t, store)
	dash, err := dashboards.NewStore(store.DB(), registry)
	if err != nil {
		t.Fatal(err)
	}
	api := query.NewAPI(engine, false, registry)
	api.SetIngestStats(buffer)
	srv := httptest.NewServer(NewHandlerWithOptions(
		ingest.NewOTLPHandler(buffer), api, auth.NewHandler(authSvc),
		Options{Dashboards: dash, Datadog: ingest.NewDatadogHandler(buffer)},
	))
	t.Cleanup(srv.Close)

	h := &mcpE2E{srv: srv, base: time.Now().UTC().Truncate(time.Minute).Add(-20 * time.Minute)}

	// Admin setup, then mint an agent key through the real admin API.
	code, hdr, body := h.do(t, "POST", "/api/v1/auth/setup", []byte(`{"password":"mcp-e2e-password-123"}`), nil)
	if code != http.StatusCreated {
		t.Fatalf("setup = %d %s", code, body)
	}
	_ = hdr
	resp, err := http.Post(srv.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"password":"mcp-e2e-password-123"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	h.session = resp.Cookies()
	code, _, body = h.do(t, "POST", "/api/v1/auth/agent-keys", []byte(`{"name":"e2e agent"}`), nil)
	if code != http.StatusCreated {
		t.Fatalf("create agent key = %d %s", code, body)
	}
	var created struct {
		Key   struct{ ID string }
		Token string
	}
	if err := json.Unmarshal(body, &created); err != nil || !strings.HasPrefix(created.Token, "dpqa_") {
		t.Fatalf("agent key response %s: %v", body, err)
	}
	h.agentKey, h.agentID = created.Token, created.Key.ID

	// Seed: a gauge series (3,5,8,13,21 one per minute), a failing two-service
	// trace with a linked ERROR log, noise, and a bulk of large logs.
	b := h.base
	for i, v := range []float64{3, 5, 8, 13, 21} {
		buffer.AddMetrics(ingest.MetricPoint{
			Name: "checkout.queue.depth", ServiceName: "checkout", Type: "gauge",
			Timestamp: b.Add(time.Duration(i+1) * time.Minute).Add(10 * time.Second), Value: v, Unit: "item",
		})
	}
	spanAt := b.Add(5*time.Minute + 30*time.Second)
	buffer.AddSpans(
		ingest.Span{
			TraceID: mcpTraceID, SpanID: mcpRootSpan, ServiceName: "checkout", Name: "POST /checkout", Kind: "SERVER",
			StartTime: spanAt, EndTime: spanAt.Add(1200 * time.Millisecond), DurationMs: 1200, StatusCode: "ERROR", StatusMessage: "payment declined",
		},
		ingest.Span{
			TraceID: mcpTraceID, SpanID: mcpChildSpn, ParentSpanID: mcpRootSpan, ServiceName: "payments", Name: "charge", Kind: "CLIENT",
			StartTime: spanAt.Add(100 * time.Millisecond), EndTime: spanAt.Add(900 * time.Millisecond), DurationMs: 800, StatusCode: "ERROR",
		},
	)
	buffer.AddLogs(
		ingest.LogRecord{Timestamp: spanAt.Add(850 * time.Millisecond), ServiceName: "checkout", Severity: "ERROR", Body: "payment declined for order 42", TraceID: mcpTraceID, SpanID: mcpRootSpan},
		ingest.LogRecord{Timestamp: spanAt.Add(2 * time.Second), ServiceName: "checkout", Severity: "INFO", Body: "order 41 ok"},
		ingest.LogRecord{Timestamp: spanAt.Add(3 * time.Second), ServiceName: "payments", Severity: "INFO", Body: "heartbeat"},
	)
	big := strings.Repeat("x", 3000)
	for i := 0; i < 150; i++ {
		buffer.AddLogs(ingest.LogRecord{
			Timestamp: b.Add(2*time.Minute + time.Duration(i)*time.Millisecond), ServiceName: "bulk", Severity: "WARN",
			Body: fmt.Sprintf("%04d %s", i, big),
		})
	}
	if err := buffer.Flush(t.Context()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	return h
}

func (h *mcpE2E) do(t *testing.T, method, path string, body []byte, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, h.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if hdr["Authorization"] == "" {
		for _, c := range h.session {
			req.AddCookie(c)
		}
	}
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, raw
}

// directJSON reads the REST API with the admin session, exactly as the explorer does.
func (h *mcpE2E) directJSON(t *testing.T, method, path string, body []byte) any {
	t.Helper()
	code, _, raw := h.do(t, method, path, body, nil)
	if code != http.StatusOK {
		t.Fatalf("direct %s %s = %d %s", method, path, code, raw)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

type bearerRT struct{ token string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// mcpClient is a connected MCP client session plus a tool-call helper.
type mcpClient struct{ cs *sdk.ClientSession }

func (c mcpClient) call(t *testing.T, tool string, args map[string]any) (mcp.Envelope, *mcp.ErrorEnvelope, *sdk.CallToolResult) {
	t.Helper()
	res, err := c.cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", tool, err)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		var e mcp.ErrorEnvelope
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			t.Fatalf("%s error not an envelope: %s", tool, text)
		}
		return mcp.Envelope{}, &e, res
	}
	var env mcp.Envelope
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("%s result not an envelope: %v\n%s", tool, err, text)
	}
	return env, nil, res
}

func (c mcpClient) ok(t *testing.T, tool string, args map[string]any) mcp.Envelope {
	t.Helper()
	env, e, _ := c.call(t, tool, args)
	if e != nil {
		t.Fatalf("%s failed: %+v", tool, e.Error)
	}
	return env
}

func (c mcpClient) fail(t *testing.T, tool string, args map[string]any, kind string) {
	t.Helper()
	_, e, _ := c.call(t, tool, args)
	if e == nil || e.Error.Kind != kind {
		t.Fatalf("%s: want error kind %q, got %+v", tool, kind, e)
	}
}

// transports under test: the in-server /mcp endpoint, and the stdio proxy path
// (HTTPBackend against the REST API, as cmd/duckparq-mcp uses it).
type mcpTransport struct {
	name    string
	connect func(t *testing.T, h *mcpE2E, token string) mcpClient
}

func mcpTransports() []mcpTransport {
	return []mcpTransport{
		{"http-endpoint", func(t *testing.T, h *mcpE2E, token string) mcpClient {
			t.Helper()
			cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e", Version: "1"}, nil).Connect(t.Context(),
				&sdk.StreamableClientTransport{
					Endpoint: h.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{token}}, DisableStandaloneSSE: true,
				}, nil)
			if err != nil {
				t.Fatalf("connect /mcp: %v", err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			return mcpClient{cs}
		}},
		{"stdio-proxy", func(t *testing.T, h *mcpE2E, token string) mcpClient {
			t.Helper()
			st, ct := sdk.NewInMemoryTransports()
			server := mcp.NewServer(mcp.NewHTTPBackend(h.srv.URL, token, h.srv.Client()), mcp.Options{Name: "duckparq"})
			ss, err := server.Connect(t.Context(), st, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ss.Close() })
			cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e", Version: "1"}, nil).Connect(t.Context(), ct, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			return mcpClient{cs}
		}},
	}
}

func decodeData(t *testing.T, env mcp.Envelope) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(env.Data, &m); err != nil {
		t.Fatalf("data: %v\n%s", err, env.Data)
	}
	return m
}

func sameJSON(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", " ")
		w, _ := json.MarshalIndent(want, "", " ")
		t.Fatalf("%s: MCP result differs from direct API read\n--- mcp ---\n%s\n--- api ---\n%s", what, g, w)
	}
}

func TestE2EMCPDiscoverLogsTraceAndMetricsAgreeWithAPI(t *testing.T) {
	h := newMCPE2E(t)
	start, end := h.base, h.base.Add(15*time.Minute)
	win := map[string]any{"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)}
	q := func(extra string) string {
		return "start=" + url.QueryEscape(start.Format(time.RFC3339)) + "&end=" + url.QueryEscape(end.Format(time.RFC3339)) + extra
	}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range win {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	for _, tr := range mcpTransports() {
		t.Run(tr.name, func(t *testing.T) {
			c := tr.connect(t, h, h.agentKey)

			tools, err := c.cs.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, tool := range tools.Tools {
				names[tool.Name] = true
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Errorf("tool %s is not annotated read-only", tool.Name)
				}
			}
			for _, want := range []string{"get_instance_status", "list_services", "discover_metrics", "query_metrics", "search_logs", "search_traces", "get_trace"} {
				if !names[want] {
					t.Errorf("tool %s missing", want)
				}
			}

			// 0. connection check
			c.ok(t, "get_instance_status", nil)

			// 1. discover the service.
			env := c.ok(t, "list_services", with(nil))
			sameJSON(t, "list_services", decodeData(t, env), h.directJSON(t, "GET", "/api/v1/services?"+q(""), nil))
			if !strings.Contains(string(env.Data), `"checkout"`) || !strings.Contains(string(env.Data), `"payments"`) {
				t.Fatalf("services missing checkout/payments: %s", env.Data)
			}

			// 2. discover the metric (name, type, unit).
			env = c.ok(t, "discover_metrics", with(map[string]any{"prefix": "checkout."}))
			sameJSON(t, "discover_metrics", decodeData(t, env),
				h.directJSON(t, "GET", "/api/v1/metrics/discover?"+q("&prefix=checkout."), nil))
			if !strings.Contains(string(env.Data), "checkout.queue.depth") || !strings.Contains(string(env.Data), `"item"`) {
				t.Fatalf("discovery missing metric or unit: %s", env.Data)
			}

			// 2b. fuzzy word search through MCP matches the REST call.
			env = c.ok(t, "discover_metrics", with(map[string]any{"search": "DEPTH queue"}))
			sameJSON(t, "discover_metrics search", decodeData(t, env),
				h.directJSON(t, "GET", "/api/v1/metrics/discover?"+q("&q=DEPTH%20queue"), nil))
			if !strings.Contains(string(env.Data), "checkout.queue.depth") {
				t.Fatalf("search discovery missing metric: %s", env.Data)
			}

			// 3. filter logs by service and time; find the error linked to the trace.
			env = c.ok(t, "search_logs", with(map[string]any{"service": "checkout", "severity": "ERROR"}))
			sameJSON(t, "search_logs", decodeData(t, env),
				h.directJSON(t, "GET", "/api/v1/logs/search?"+q("&service=checkout&severity=ERROR"), nil))
			if env.Empty == nil || *env.Empty || env.Count == nil || *env.Count != 1 {
				t.Fatalf("expected exactly one ERROR log, got count=%v empty=%v", env.Count, env.Empty)
			}
			logs := decodeData(t, env)["logs"].([]any)
			rec := logs[0].(map[string]any)
			if rec["trace_id"] != mcpTraceID || rec["span_id"] != mcpRootSpan || !strings.Contains(rec["body"].(string), "payment declined") {
				t.Fatalf("log not linked to trace: %v", rec)
			}
			if env.Window == nil {
				t.Fatalf("log search envelope has no effective window")
			}

			// 4. open the trace from the log's correlation id.
			traceID := rec["trace_id"].(string)
			env = c.ok(t, "get_trace", map[string]any{"trace_id": traceID})
			sameJSON(t, "get_trace", decodeData(t, env), h.directJSON(t, "GET", "/api/v1/traces/"+traceID, nil))
			if env.Count == nil || *env.Count != 2 || env.Truncated {
				t.Fatalf("trace detail: count=%v truncated=%v", env.Count, env.Truncated)
			}
			// search finds the same trace, including via a child-service filter.
			env = c.ok(t, "search_traces", with(map[string]any{"service": "payments", "error": true}))
			sameJSON(t, "search_traces", decodeData(t, env),
				h.directJSON(t, "GET", "/api/v1/traces/search?"+q("&service=payments&error=true"), nil))
			if !strings.Contains(string(env.Data), mcpTraceID) {
				t.Fatalf("trace search missing %s: %s", mcpTraceID, env.Data)
			}

			// 5. metric values for that window agree with the API and the seeded series.
			env = c.ok(t, "query_metrics", with(map[string]any{
				"name": "checkout.queue.depth", "operation": "gauge_level", "metric_type": "gauge", "unit": "item",
				"service": "checkout", "shape": "timeseries",
			}))
			direct := h.directJSON(t, "POST", "/api/v1/query", mustJSON(t, map[string]any{
				"signal": "metrics", "name": "checkout.queue.depth", "operation": "gauge_level", "metric_type": "gauge", "unit": "item",
				"service": "checkout", "shape": "timeseries", "range": map[string]any{"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)},
			}))
			sameJSON(t, "query_metrics", decodeData(t, env), direct)
			if env.Unit != "item" {
				t.Fatalf("metric envelope unit = %q, want item", env.Unit)
			}
			var got []float64
			for _, s := range decodeData(t, env)["series"].([]any) {
				for _, v := range s.(map[string]any)["values"].([]any) {
					if v != nil {
						got = append(got, v.(float64))
					}
				}
			}
			if fmt.Sprint(got) != "[3 5 8 13 21]" {
				t.Fatalf("metric values = %v, want the seeded [3 5 8 13 21]", got)
			}
		})
	}
}

func TestE2EMCPEmptyOversizedAndInvalid(t *testing.T) {
	h := newMCPE2E(t)
	start, end := h.base, h.base.Add(15*time.Minute)
	win := func(extra map[string]any) map[string]any {
		m := map[string]any{"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for _, tr := range mcpTransports() {
		t.Run(tr.name, func(t *testing.T) {
			c := tr.connect(t, h, h.agentKey)

			// empty is a successful, explicit result, not an error.
			env := c.ok(t, "search_logs", win(map[string]any{"service": "no-such-service"}))
			if env.Empty == nil || !*env.Empty || env.Count == nil || *env.Count != 0 || env.Truncated {
				t.Fatalf("empty result: %+v", env)
			}
			env = c.ok(t, "list_services", win(map[string]any{"tags": []string{"env:nowhere"}}))
			if env.Empty == nil || !*env.Empty {
				t.Fatalf("unknown tag should be empty, got %s", env.Data)
			}

			// oversized: 150 x 3KB logs exceed the response cap -> trimmed, flagged, with a way to continue.
			env = c.ok(t, "search_logs", win(map[string]any{"service": "bulk", "limit": 150}))
			if !env.Truncated || env.Next == "" || env.Count == nil || *env.Count >= 150 || *env.Count == 0 {
				t.Fatalf("oversized result not trimmed correctly: truncated=%v count=%v next=%q", env.Truncated, env.Count, env.Next)
			}
			if len(env.Data) > 250_000 {
				t.Fatalf("payload not bounded: %d bytes", len(env.Data))
			}
			// REST pages when the limit is below the matching set, and the cursor continues.
			env = c.ok(t, "search_logs", win(map[string]any{"service": "bulk", "limit": 10}))
			if env.NextCursor == "" || env.Count == nil || *env.Count != 10 {
				t.Fatalf("expected a 10-record page with a cursor: %+v", env)
			}
			next := c.ok(t, "search_logs", win(map[string]any{"service": "bulk", "limit": 10, "cursor": env.NextCursor}))
			if next.Count == nil || *next.Count != 10 || next.NextCursor == env.NextCursor {
				t.Fatalf("second page: %+v", next)
			}

			// invalid is distinguishable from empty.
			c.fail(t, "get_trace", map[string]any{"trace_id": "not-a-trace"}, "invalid_query")
			c.fail(t, "search_logs", win(map[string]any{"trace_id": "zzz"}), "invalid_query")
			c.fail(t, "search_logs", map[string]any{"since": "1h", "start": start.Format(time.RFC3339)}, "invalid_query")
			c.fail(t, "search_logs", map[string]any{"start": start.Add(-90 * 24 * time.Hour).Format(time.RFC3339), "end": end.Format(time.RFC3339)}, "invalid_query")
			c.fail(t, "search_logs", win(map[string]any{"cursor": "bogus"}), "invalid_query")
			// a valid but absent trace is explicit: not_found, or an empty result; never data.
			absent, e, _ := c.call(t, "get_trace", map[string]any{"trace_id": strings.Repeat("ab", 16)})
			if e != nil {
				if e.Error.Kind != "not_found" {
					t.Fatalf("absent trace error kind = %s", e.Error.Kind)
				}
			} else if absent.Count == nil || *absent.Count != 0 || absent.Empty == nil || !*absent.Empty {
				t.Fatalf("absent trace returned data: %+v", absent)
			}
		})
	}
}

func TestE2EMCPAuthRejectionRevocationAndReadOnly(t *testing.T) {
	h := newMCPE2E(t)
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	post := func(hdr map[string]string) (int, http.Header, []byte) {
		m := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
		for k, v := range hdr {
			m[k] = v
		}
		return h.do(t, "POST", "/mcp", []byte(initBody), m)
	}

	// protected instance: missing / invalid / ingest-key / session cookie credentials are all 401 at /mcp.
	for name, hdr := range map[string]map[string]string{
		"no credential": {"Authorization": ""},
		"garbage key":   {"Authorization": "Bearer dpqa_garbage"},
		"ingest key":    {"Authorization": "Bearer mcp-e2e-ingest-key"},
		"basic scheme":  {"Authorization": "Basic " + h.agentKey},
	} {
		code, rh, body := post(hdr)
		if code != http.StatusUnauthorized {
			t.Errorf("%s: /mcp = %d %s, want 401", name, code, body)
		}
		if !strings.Contains(rh.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: missing WWW-Authenticate", name)
		}
	}
	// the admin session cookie alone is not accepted on /mcp (bearer-only).
	req, _ := http.NewRequest("POST", h.srv.URL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for _, c := range h.session {
		req.AddCookie(c)
	}
	if resp, err := h.srv.Client().Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("cookie-only /mcp: %v %v, want 401", resp, err)
	}
	// a valid key initializes.
	if code, _, body := post(map[string]string{"Authorization": "Bearer " + h.agentKey}); code != http.StatusOK {
		t.Fatalf("valid key /mcp = %d %s", code, body)
	}
	// GET/DELETE are not served by the SPA catch-all; foreign Origin is refused; OAuth discovery is a JSON 404.
	for _, m := range []string{"GET", "DELETE"} {
		if code, _, _ := h.do(t, m, "/mcp", nil, map[string]string{"Authorization": "Bearer " + h.agentKey}); code != http.StatusMethodNotAllowed {
			t.Errorf("%s /mcp = %d, want 405", m, code)
		}
	}
	if code, _, _ := post(map[string]string{"Authorization": "Bearer " + h.agentKey, "Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Errorf("foreign origin = %d, want 403", code)
	}
	if code, hdr, body := h.do(t, "GET", "/.well-known/oauth-authorization-server", nil, nil); code != http.StatusNotFound || !strings.Contains(hdr.Get("Content-Type"), "json") {
		t.Errorf("well-known = %d %s %s", code, hdr.Get("Content-Type"), body)
	}

	// a connected client keeps working until the key is revoked, then is refused on the very next call.
	for _, tr := range mcpTransports() {
		t.Run("revocation/"+tr.name, func(t *testing.T) {
			code, _, body := h.do(t, "POST", "/api/v1/auth/agent-keys", []byte(`{"name":"short lived"}`), nil)
			if code != http.StatusCreated {
				t.Fatalf("%d %s", code, body)
			}
			var k struct {
				Key   struct{ ID string }
				Token string
			}
			_ = json.Unmarshal(body, &k)
			c := tr.connect(t, h, k.Token)
			c.ok(t, "get_instance_status", nil)
			if code, _, body := h.do(t, "POST", "/api/v1/auth/agent-keys/"+k.Key.ID+"/revoke", nil, nil); code != http.StatusOK {
				t.Fatalf("revoke = %d %s", code, body)
			}
			res, err := c.cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "get_instance_status"})
			switch {
			case err != nil: // HTTP 401 surfaced as a transport error on the /mcp endpoint
				if !strings.Contains(strings.ToLower(err.Error()), "unauthorized") && !strings.Contains(err.Error(), "401") {
					t.Fatalf("revoked key: unexpected error %v", err)
				}
			default: // proxy path: REST 401 mapped to an auth tool error
				if !res.IsError || !strings.Contains(res.Content[0].(*sdk.TextContent).Text, `"auth"`) {
					t.Fatalf("revoked key still works: %+v", res)
				}
			}
		})
	}

	// write operations are denied with an agent credential at the API boundary,
	// and no MCP tool can express a write.
	agent := map[string]string{"Authorization": "Bearer " + h.agentKey}
	for _, w := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/service-tags", `{"service":"checkout","tags":{"project":"x"}}`},
		{"POST", "/api/v1/dashboards", `{"name":"d"}`},
		{"POST", "/api/v1/auth/ingest-keys", `{"name":"escalate"}`},
		{"POST", "/api/v1/auth/agent-keys", `{"name":"escalate"}`},
		{"POST", "/api/v1/auth/agent-keys/" + h.agentID + "/revoke", ``},
	} {
		if code, _, body := h.do(t, w.method, w.path, []byte(w.body), agent); code != http.StatusForbidden {
			t.Errorf("agent %s %s = %d %s, want 403", w.method, w.path, code, body)
		}
	}
	// wrong-method calls on read routes are not served as the SPA's 200 HTML.
	for _, w := range []struct{ method, path string }{{"DELETE", "/api/v1/query"}, {"POST", "/api/v1/logs/search"}, {"PUT", "/api/v1/services"}} {
		if code, hdr, body := h.do(t, w.method, w.path, []byte(`{}`), agent); code == http.StatusOK || !strings.Contains(hdr.Get("Content-Type"), "json") {
			t.Errorf("agent %s %s = %d %s %s, want a JSON non-200", w.method, w.path, code, hdr.Get("Content-Type"), body)
		}
	}
	if code, _, _ := h.do(t, "POST", "/v1/logs", []byte(`{}`), agent); code != http.StatusUnauthorized {
		t.Errorf("agent key on ingest = %d, want 401", code)
	}
	// the surviving key is untouched by the denied revoke attempt.
	if code, _, _ := h.do(t, "GET", "/api/v1/services", nil, agent); code != http.StatusOK {
		t.Errorf("agent key stopped working: %d", code)
	}
	c := mcpTransports()[0].connect(t, h, h.agentKey)
	if _, err := c.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "put_service_tags", Arguments: map[string]any{}}); err == nil {
		t.Error("calling a non-existent write tool must fail")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
