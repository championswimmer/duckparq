package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var fixedNow = time.Date(2026, 12, 11, 12, 0, 0, 500_000_000, time.UTC) // sub-second part is truncated in windows

// fakeBackend captures requests and answers with a scripted response.
type fakeBackend struct {
	mu    sync.Mutex
	reqs  []Request
	auths []string
	fn    func(Request) (Response, error)
}

func (f *fakeBackend) Do(ctx context.Context, r Request) (Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.auths = append(f.auths, AuthorizationFrom(ctx))
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(r)
	}
	return Response{Status: 200, Body: []byte(`{}`)}, nil
}

func (f *fakeBackend) last(t *testing.T) Request {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		t.Fatal("backend received no request")
	}
	return f.reqs[len(f.reqs)-1]
}

func (f *fakeBackend) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func respond(status int, body string) func(Request) (Response, error) {
	return func(Request) (Response, error) { return Response{Status: status, Body: []byte(body)}, nil }
}

func testOpts() Options { return Options{Now: func() time.Time { return fixedNow }} }

func connect(t *testing.T, b Backend, opts Options) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := sdk.NewInMemoryTransports()
	srv := NewServer(b, opts)
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *sdk.ClientSession, name string, args any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	return res
}

func resultText(t *testing.T, res *sdk.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("no content")
	}
	tc, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("content[0] is %T", res.Content[0])
	}
	return tc.Text
}

type env struct {
	OK         bool            `json:"ok"`
	Window     *Window         `json:"window"`
	Count      *int            `json:"count"`
	Empty      *bool           `json:"empty"`
	Truncated  bool            `json:"truncated"`
	NextCursor string          `json:"next_cursor"`
	Next       string          `json:"next"`
	Unit       string          `json:"unit"`
	Data       json.RawMessage `json:"data"`
	Error      *ErrorBody      `json:"error"`
}

func decode(t *testing.T, res *sdk.CallToolResult) env {
	t.Helper()
	var e env
	if err := json.Unmarshal([]byte(resultText(t, res)), &e); err != nil {
		t.Fatalf("bad envelope %q: %v", resultText(t, res), err)
	}
	return e
}

func wantErr(t *testing.T, res *sdk.CallToolResult, kind string) env {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected tool error %q, got %s", kind, resultText(t, res))
	}
	e := decode(t, res)
	if e.OK || e.Error == nil || e.Error.Kind != kind {
		t.Fatalf("want error kind %q, got %s", kind, resultText(t, res))
	}
	return e
}

func wantOK(t *testing.T, res *sdk.CallToolResult) env {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", resultText(t, res))
	}
	e := decode(t, res)
	if !e.OK {
		t.Fatalf("ok=false: %s", resultText(t, res))
	}
	return e
}

var allTools = []string{
	"get_instance_status", "list_services", "list_tags", "discover_metrics", "list_telemetry_names",
	"list_attribute_keys", "query_metrics", "query_telemetry", "search_logs", "search_traces", "get_trace",
}

func TestToolsListAllReadOnly(t *testing.T) {
	cs := connect(t, &fakeBackend{}, testOpts())
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*sdk.Tool{}
	for _, tool := range list.Tools {
		got[tool.Name] = tool
	}
	if len(got) != len(allTools) {
		t.Fatalf("tools = %d, want %d", len(got), len(allTools))
	}
	for _, name := range allTools {
		tool := got[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s: ReadOnlyHint not set", name)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Errorf("%s: OpenWorldHint must be false", name)
		}
		if len(tool.Description) < 100 {
			t.Errorf("%s: description too short for an LLM", name)
		}
		schema := tool.InputSchema.(map[string]any)
		if schema["type"] != "object" {
			t.Errorf("%s: input schema type = %v", name, schema["type"])
		}
	}
	// Optional fields must not be required, or LLM calls fail validation.
	req := func(name string) []any {
		r, _ := got[name].InputSchema.(map[string]any)["required"].([]any)
		return r
	}
	if r := req("query_metrics"); len(r) != 1 || r[0] != "name" {
		t.Errorf("query_metrics required = %v, want [name]", r)
	}
	if r := req("search_logs"); len(r) != 0 {
		t.Errorf("search_logs required = %v, want none", r)
	}
	if r := req("get_trace"); len(r) != 1 || r[0] != "trace_id" {
		t.Errorf("get_trace required = %v", r)
	}
	props := got["search_logs"].InputSchema.(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"since", "start", "end", "service", "tags", "query", "severity", "trace_id", "span_id", "event_name", "attribute_key", "attribute_value", "limit", "cursor"} {
		p, ok := props[k].(map[string]any)
		if !ok {
			t.Errorf("search_logs missing property %s", k)
			continue
		}
		if p["description"] == nil || p["description"] == "" {
			t.Errorf("search_logs.%s has no description", k)
		}
	}
	if types, _ := props["start"].(map[string]any)["type"].([]any); len(types) != 2 {
		t.Errorf("start should accept string or number, got %v", props["start"])
	}
	if e, _ := got["query_metrics"].InputSchema.(map[string]any)["properties"].(map[string]any)["operation"].(map[string]any)["enum"].([]any); len(e) != 9 {
		t.Errorf("operation enum = %v", e)
	}
	if _, ok := got["query_metrics"].InputSchema.(map[string]any)["properties"].(map[string]any)["step"]; ok {
		t.Error("step must not be offered: the REST aggregation has no step field")
	}
}

type mapCase struct {
	name   string
	tool   string
	args   map[string]any
	method string
	path   string
	query  url.Values
	body   map[string]any // expected JSON body (nil for GET)
}

func ts(s time.Time) string { return s.UTC().Format(time.RFC3339Nano) }

func mappingCases() []mapCase {
	end := "2026-12-11T12:00:00Z"
	h1 := "2026-12-11T11:00:00Z"
	d7 := "2026-12-04T12:00:00Z"
	return []mapCase{
		{name: "status", tool: "get_instance_status", args: map[string]any{}, method: "GET", path: "/api/v1/stats", query: url.Values{}},
		{name: "services default window", tool: "list_services", args: map[string]any{}, method: "GET", path: "/api/v1/services",
			query: url.Values{"start": {h1}, "end": {end}}},
		{name: "services all time", tool: "list_services", args: map[string]any{"all_time": true, "tags": []string{"environment:prod"}},
			method: "GET", path: "/api/v1/services", query: url.Values{"tag": {"environment:prod"}}},
		{name: "services since+tags", tool: "list_services", args: map[string]any{"since": "7d", "tags": []string{"environment:prod", "team:core"}},
			method: "GET", path: "/api/v1/services", query: url.Values{"start": {d7}, "end": {end}, "tag": {"environment:prod", "team:core"}}},
		{name: "tags", tool: "list_tags", args: map[string]any{}, method: "GET", path: "/api/v1/tags", query: url.Values{}},
		{name: "discover", tool: "discover_metrics", args: map[string]any{
			"prefix": "http.", "service": "orders", "tags": []string{"environment:prod"}, "metric_type": "cumulative_counter",
			"unit": "request", "limit": 50, "cursor": "abc", "aggregation_temporality": "CUMULATIVE", "monotonic": true},
			method: "GET", path: "/api/v1/metrics/discover", query: url.Values{
				"start": {h1}, "end": {end}, "prefix": {"http."}, "service": {"orders"}, "tag": {"environment:prod"},
				"metric_type": {"cumulative_counter"}, "unit": {"request"}, "limit": {"50"}, "cursor": {"abc"},
				"aggregation_temporality": {"CUMULATIVE"}, "monotonic": {"true"}}},
		{name: "discover empty unit", tool: "discover_metrics", args: map[string]any{"unit": "", "name": "x"},
			method: "GET", path: "/api/v1/metrics/discover", query: url.Values{"start": {h1}, "end": {end}, "unit": {""}, "name": {"x"}}},
		{name: "names", tool: "list_telemetry_names", args: map[string]any{"signal": "spans", "tags": []string{"a:b"}},
			method: "GET", path: "/api/v1/query/names", query: url.Values{"signal": {"spans"}, "tag": {"a:b"}}},
		{name: "attributes", tool: "list_attribute_keys", args: map[string]any{"signal": "metrics", "name": "http.requests"},
			method: "GET", path: "/api/v1/query/attributes", query: url.Values{"signal": {"metrics"}, "name": {"http.requests"}}},
		{name: "query_metrics operation", tool: "query_metrics", args: map[string]any{
			"name": "http.requests", "operation": "throughput", "metric_type": "cumulative_counter", "unit": "request",
			"service": "orders", "tags": []string{"environment:prod"}, "filters": []map[string]any{{"key": "region", "eq": "us-east"}},
			"group_by": "tag:team", "shape": "top", "since": "6h"},
			method: "POST", path: "/api/v1/query", body: map[string]any{
				"signal": "metrics", "name": "http.requests", "operation": "throughput", "metric_type": "cumulative_counter", "unit": "request",
				"service": "orders", "tags": map[string]any{"environment": "prod"}, "filters": []any{map[string]any{"key": "region", "eq": "us-east"}},
				"group_by": "tag:team", "shape": "top", "range": map[string]any{"start": "2026-12-11T06:00:00Z", "end": end}}},
		{name: "query_metrics empty unit and explicit range", tool: "query_metrics", args: map[string]any{
			"name": "q", "operation": "gauge_level", "metric_type": "gauge", "unit": "", "start": 1796972400, "end": "2026-12-11T08:00:00Z"},
			method: "POST", path: "/api/v1/query", body: map[string]any{
				"signal": "metrics", "name": "q", "operation": "gauge_level", "metric_type": "gauge", "unit": "",
				"range": map[string]any{"start": "2026-12-11T07:00:00Z", "end": "2026-12-11T08:00:00Z"}}},
		{name: "query_telemetry", tool: "query_telemetry", args: map[string]any{
			"signal": "spans", "agg": "p99", "name": "GET /checkout", "group_by": "service_name", "shape": "timeseries"},
			method: "POST", path: "/api/v1/query", body: map[string]any{
				"signal": "spans", "agg": "p99", "name": "GET /checkout", "group_by": "service_name", "shape": "timeseries",
				"range": map[string]any{"start": h1, "end": end}}},
		{name: "search_logs", tool: "search_logs", args: map[string]any{
			"since": "30m", "service": "checkout", "tags": []string{"environment:prod"}, "query": "payment failed", "severity": "ERROR",
			"trace_id": "0123456789abcdef0123456789abcdef", "span_id": "0123456789abcdef", "event_name": "exception",
			"attribute_key": "http.route", "attribute_value": "/checkout", "limit": 25},
			method: "GET", path: "/api/v1/logs/search", query: url.Values{
				"start": {"2026-12-11T11:30:00Z"}, "end": {end}, "service": {"checkout"}, "tag": {"environment:prod"}, "q": {"payment failed"},
				"severity": {"ERROR"}, "trace_id": {"0123456789abcdef0123456789abcdef"}, "span_id": {"0123456789abcdef"},
				"event_name": {"exception"}, "attribute_key": {"http.route"}, "attribute_value": {"/checkout"}, "limit": {"25"}}},
		{name: "search_logs cursor", tool: "search_logs", args: map[string]any{"start": h1, "end": end, "cursor": "CUR"},
			method: "GET", path: "/api/v1/logs/search", query: url.Values{"start": {h1}, "end": {end}, "cursor": {"CUR"}}},
		{name: "search_traces", tool: "search_traces", args: map[string]any{
			"service": "orders", "operation": "POST /orders", "error": true, "min_elapsed_ms": 250.5, "max_elapsed_ms": 9000, "limit": 10, "cursor": "", "start": h1, "end": end},
			method: "GET", path: "/api/v1/traces/search", query: url.Values{
				"start": {h1}, "end": {end}, "service": {"orders"}, "operation": {"POST /orders"}, "error": {"true"},
				"min_elapsed_ms": {"250.5"}, "max_elapsed_ms": {"9000"}, "limit": {"10"}}},
		{name: "get_trace", tool: "get_trace", args: map[string]any{"trace_id": "0123456789ABCDEF0123456789abcdef", "limit": 500},
			method: "GET", path: "/api/v1/traces/0123456789abcdef0123456789abcdef", query: url.Values{"limit": {"500"}}},
	}
}

func TestToolsMapToRESTRequests(t *testing.T) {
	for _, tc := range mappingCases() {
		t.Run(tc.name, func(t *testing.T) {
			fb := &fakeBackend{}
			cs := connect(t, fb, testOpts())
			res := callTool(t, cs, tc.tool, tc.args)
			wantOK(t, res)
			r := fb.last(t)
			if r.Method != tc.method || r.Path != tc.path {
				t.Fatalf("request = %s %s, want %s %s", r.Method, r.Path, tc.method, tc.path)
			}
			if tc.body == nil {
				want := tc.query
				if want == nil {
					want = url.Values{}
				}
				got := r.Query
				if got == nil {
					got = url.Values{}
				}
				if got.Encode() != want.Encode() {
					t.Fatalf("query = %s\nwant    %s", got.Encode(), want.Encode())
				}
				if len(r.Body) != 0 {
					t.Fatalf("GET carried a body: %s", r.Body)
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(r.Body, &got); err != nil {
				t.Fatal(err)
			}
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(tc.body)
			if string(gb) != string(wb) {
				t.Fatalf("body = %s\nwant   %s", gb, wb)
			}
		})
	}
}

// The aggregation endpoint rejects unknown fields; the body must only contain
// fields of its Spec.
func TestQueryBodyOnlyHasSpecFields(t *testing.T) {
	spec := map[string]bool{"signal": true, "name": true, "service": true, "filters": true, "agg": true, "operation": true,
		"metric_type": true, "type": true, "unit": true, "metric_unit": true, "aggregation_temporality": true, "temporality": true,
		"monotonic": true, "field": true, "group_by": true, "tags": true, "range": true, "shape": true}
	fb := &fakeBackend{}
	cs := connect(t, fb, testOpts())
	callTool(t, cs, "query_metrics", map[string]any{"name": "n", "agg": "avg", "monotonic": true, "aggregation_temporality": "DELTA"})
	callTool(t, cs, "query_telemetry", map[string]any{"signal": "spans", "agg": "avg", "field": "duration_ms"})
	for _, r := range fb.reqs {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(r.Body, &m); err != nil {
			t.Fatal(err)
		}
		for k := range m {
			if !spec[k] {
				t.Errorf("body field %q is not part of the REST spec", k)
			}
		}
		if _, ok := m["range"]; !ok {
			t.Error("range is required by the REST spec")
		}
	}
}

// Every tool, whatever its input, can only produce GET or the read-only query POST.
func TestNoToolCanProduceAWriteRequest(t *testing.T) {
	fb := &fakeBackend{}
	cs := connect(t, fb, testOpts())
	for _, tc := range mappingCases() {
		callTool(t, cs, tc.tool, tc.args)
	}
	if fb.count() < len(mappingCases()) {
		t.Fatalf("only %d requests captured", fb.count())
	}
	for _, r := range fb.reqs {
		ok := r.Method == http.MethodGet || (r.Method == http.MethodPost && r.Path == "/api/v1/query")
		if !ok {
			t.Errorf("tool produced %s %s", r.Method, r.Path)
		}
		if !strings.HasPrefix(r.Path, "/api/v1/") {
			t.Errorf("path outside the REST API: %s", r.Path)
		}
	}
	// Path traversal through get_trace is impossible.
	before := fb.count()
	wantErr(t, callTool(t, cs, "get_trace", map[string]any{"trace_id": "../auth/agent-keys"}), KindInvalidQuery)
	if fb.count() != before {
		t.Error("invalid trace_id reached the backend")
	}
}

func TestGuardRejectsWrites(t *testing.T) {
	for _, r := range []Request{
		{Method: "PUT", Path: "/api/v1/service-tags"},
		{Method: "DELETE", Path: "/api/v1/auth/agent-keys/1"},
		{Method: "POST", Path: "/api/v1/auth/agent-keys"},
		{Method: "POST", Path: "/api/v1/query/names"},
		{Method: "PATCH", Path: "/api/v1/query"},
		{Method: "GET", Path: "/admin"},
		{Method: "GET", Path: "/api/v1/../auth"},
	} {
		if guard(r) == nil {
			t.Errorf("guard allowed %s %s", r.Method, r.Path)
		}
	}
	for _, r := range []Request{{Method: "GET", Path: "/api/v1/stats"}, {Method: "POST", Path: "/api/v1/query"}} {
		if err := guard(r); err != nil {
			t.Errorf("guard rejected %s %s", r.Method, r.Path)
		}
	}
}

func TestWindowResolution(t *testing.T) {
	o := testOpts().withDefaults()
	type tc struct {
		name         string
		since        string
		start, end   Instant
		wantS, wantE string
		wantErr      string
	}
	for _, c := range []tc{
		{name: "default", wantS: "2026-12-11T11:00:00Z", wantE: "2026-12-11T12:00:00Z"},
		{name: "since", since: "90m", wantS: "2026-12-11T10:30:00Z", wantE: "2026-12-11T12:00:00Z"},
		{name: "since days and weeks", since: "2w", wantS: "2026-11-27T12:00:00Z", wantE: "2026-12-11T12:00:00Z"},
		{name: "since with end", since: "1h", end: "2026-12-10T00:00:00Z", wantS: "2026-12-09T23:00:00Z", wantE: "2026-12-10T00:00:00Z"},
		{name: "start only", start: "2026-12-11T10:00:00Z", wantS: "2026-12-11T10:00:00Z", wantE: "2026-12-11T12:00:00Z"},
		{name: "unix seconds", start: "1796972400", end: "1796976000", wantS: "2026-12-11T07:00:00Z", wantE: "2026-12-11T08:00:00Z"},
		{name: "rfc3339 offset normalised to UTC", start: "2026-12-11T10:00:00+02:00", end: "2026-12-11T09:00:00Z", wantS: "2026-12-11T08:00:00Z", wantE: "2026-12-11T09:00:00Z"},
		{name: "exactly max", since: "30d", wantS: "2026-11-11T12:00:00Z", wantE: "2026-12-11T12:00:00Z"},
		{name: "too large", since: "31d", wantErr: "exceeds the maximum of 720h"},
		{name: "too large explicit", start: "2026-01-01T00:00:00Z", end: "2026-12-01T00:00:00Z", wantErr: "exceeds the maximum"},
		{name: "end before start", start: "2026-12-11T10:00:00Z", end: "2026-12-11T09:00:00Z", wantErr: "must be after start"},
		{name: "empty window", start: "2026-12-11T10:00:00Z", end: "2026-12-11T10:00:00Z", wantErr: "must be after start"},
		{name: "since and start", since: "1h", start: "2026-12-11T10:00:00Z", wantErr: "cannot be combined"},
		{name: "bad since", since: "soon", wantErr: "invalid since"},
		{name: "zero since", since: "0h", wantErr: "positive"},
		{name: "bad start", start: "yesterday", wantErr: "invalid start"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := o.resolveWindow(c.since, c.start, c.end)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := w.window(); got.Start != c.wantS || got.End != c.wantE {
				t.Fatalf("window = %s..%s, want %s..%s", got.Start, got.End, c.wantS, c.wantE)
			}
		})
	}
}

func TestWindowErrorsAreInvalidQuery(t *testing.T) {
	fb := &fakeBackend{}
	cs := connect(t, fb, testOpts())
	e := wantErr(t, callTool(t, cs, "search_logs", map[string]any{"since": "45d"}), KindInvalidQuery)
	if !strings.Contains(e.Error.Message, "maximum") {
		t.Errorf("message = %q", e.Error.Message)
	}
	wantErr(t, callTool(t, cs, "list_services", map[string]any{"start": "2026-12-11T10:00:00Z", "end": "2026-12-11T09:00:00Z"}), KindInvalidQuery)
	wantErr(t, callTool(t, cs, "list_services", map[string]any{"all_time": true, "since": "1h"}), KindInvalidQuery)
	wantErr(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "since": "400d"}), KindInvalidQuery)
	if fb.count() != 0 {
		t.Errorf("invalid windows reached the backend (%d requests)", fb.count())
	}
	// Custom bounds from Options.
	cs2 := connect(t, fb, Options{Now: testOpts().Now, MaxWindow: 2 * time.Hour, DefaultWindow: 15 * time.Minute})
	wantErr(t, callTool(t, cs2, "search_logs", map[string]any{"since": "3h"}), KindInvalidQuery)
	wantOK(t, callTool(t, cs2, "search_logs", map[string]any{}))
	if got := fb.last(t).Query.Get("start"); got != "2026-12-11T11:45:00Z" {
		t.Errorf("default window start = %s", got)
	}
}

func TestEffectiveWindowInEnvelope(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, `{"logs":[],"count":0}`)}
	cs := connect(t, fb, testOpts())
	e := wantOK(t, callTool(t, cs, "search_logs", map[string]any{"since": "2h"}))
	if e.Window == nil || e.Window.Start != "2026-12-11T10:00:00Z" || e.Window.End != "2026-12-11T12:00:00Z" {
		t.Fatalf("window = %+v", e.Window)
	}
}

func logsPage(n int, bodyLen int, cursor string) string {
	var b strings.Builder
	b.WriteString(`{"logs":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"%020d","timestamp":"2026-12-11T11:59:00Z","service_name":"checkout","severity":"ERROR","body":"%s <&> ","trace_id":"0123456789abcdef0123456789abcdef"}`, i, strings.Repeat("x", bodyLen))
	}
	fmt.Fprintf(&b, `],"count":%d,"start":"2026-12-11T11:00:00Z","end":"2026-12-11T12:00:00Z"`, n)
	if cursor != "" {
		fmt.Fprintf(&b, `,"next_cursor":%q`, cursor)
	}
	b.WriteString("}")
	return b.String()
}

func TestOversizedResponseIsTrimmed(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, logsPage(200, 1000, "CUR1"))}
	opts := testOpts()
	opts.MaxResponseBytes = 20_000
	cs := connect(t, fb, opts)
	res := callTool(t, cs, "search_logs", map[string]any{"limit": 200})
	e := wantOK(t, res)
	if len(resultText(t, res)) > 20_000 {
		t.Fatalf("envelope is %d bytes, cap 20000", len(resultText(t, res)))
	}
	if !e.Truncated {
		t.Fatal("truncated=false for a trimmed payload")
	}
	var data struct {
		Logs      []json.RawMessage `json:"logs"`
		Count     int               `json:"count"`
		Truncated bool              `json:"truncated"`
	}
	if err := json.Unmarshal(e.Data, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Logs) == 0 || len(data.Logs) >= 200 {
		t.Fatalf("kept %d logs", len(data.Logs))
	}
	if e.Count == nil || *e.Count != len(data.Logs) || data.Count != len(data.Logs) {
		t.Fatalf("count mismatch: env=%v data=%d logs=%d", e.Count, data.Count, len(data.Logs))
	}
	// The kept records are the leading ones, verbatim.
	if !strings.Contains(string(data.Logs[0]), `"id":"00000000000000000000"`) {
		t.Fatal("first record was not preserved")
	}
	// A cursor over a trimmed page would silently skip records, so it is withheld.
	if e.NextCursor != "" || strings.Contains(string(e.Data), "CUR1") {
		t.Fatal("next_cursor must not be offered after trimming")
	}
	if !strings.Contains(e.Next, "limit=") || !strings.Contains(e.Next, "truncated") {
		t.Fatalf("next hint = %q", e.Next)
	}
	if strings.Contains(resultText(t, res), `<`) {
		t.Error("HTML escaping inflates log bodies")
	}
	// structuredContent mirrors the text.
	sc, _ := json.Marshal(res.StructuredContent)
	if len(sc) == 0 || !strings.Contains(string(sc), `"truncated":true`) {
		t.Errorf("structuredContent missing: %s", sc[:min(len(sc), 100)])
	}
}

func TestSingleRecordTooLarge(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, logsPage(3, 5000, ""))}
	opts := testOpts()
	opts.MaxResponseBytes = 1000
	cs := connect(t, fb, opts)
	wantErr(t, callTool(t, cs, "search_logs", map[string]any{}), KindTooLarge)
}

func TestTrimmedWithoutLimitToolSuggestsNarrowing(t *testing.T) {
	var series []string
	for i := 0; i < 10; i++ {
		series = append(series, fmt.Sprintf(`{"name":"s%d","values":[%s]}`, i, strings.TrimSuffix(strings.Repeat("1.5,", 100), ",")))
	}
	body := `{"timestamps":[` + strings.TrimSuffix(strings.Repeat("1796972400,", 100), ",") + `],"series":[` + strings.Join(series, ",") + `],"truncated":false}`
	fb := &fakeBackend{fn: respond(200, body)}
	opts := testOpts()
	opts.MaxResponseBytes = 3000
	cs := connect(t, fb, opts)
	e := wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "operation": "gauge_level", "metric_type": "gauge", "unit": "By"}))
	if !e.Truncated || !strings.Contains(e.Next, "Narrow") {
		t.Fatalf("truncated=%v next=%q", e.Truncated, e.Next)
	}
}

func TestCursorPassThroughAndHint(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, logsPage(2, 10, "NEXTCUR"))}
	cs := connect(t, fb, testOpts())
	e := wantOK(t, callTool(t, cs, "search_logs", map[string]any{"start": "2026-12-11T11:00:00Z", "end": "2026-12-11T12:00:00Z", "service": "checkout"}))
	if e.NextCursor != "NEXTCUR" || e.Truncated {
		t.Fatalf("next_cursor=%q truncated=%v", e.NextCursor, e.Truncated)
	}
	for _, want := range []string{"search_logs", `cursor="NEXTCUR"`, "2026-12-11T11:00:00Z", "2026-12-11T12:00:00Z", "same start and end"} {
		if !strings.Contains(e.Next, want) && !strings.Contains(e.Next, strings.ReplaceAll(want, "same start and end", "same start=")) {
			t.Errorf("next hint %q lacks %q", e.Next, want)
		}
	}
	// Follow up: cursor is forwarded unchanged with the same window.
	callTool(t, cs, "search_logs", map[string]any{"start": "2026-12-11T11:00:00Z", "end": "2026-12-11T12:00:00Z", "service": "checkout", "cursor": "NEXTCUR"})
	r := fb.last(t)
	if r.Query.Get("cursor") != "NEXTCUR" || r.Query.Get("start") != "2026-12-11T11:00:00Z" {
		t.Fatalf("query = %v", r.Query)
	}
	// Last page has no cursor and no hint.
	fb.fn = respond(200, logsPage(1, 10, ""))
	e = wantOK(t, callTool(t, cs, "search_logs", map[string]any{}))
	if e.NextCursor != "" || e.Next != "" {
		t.Fatalf("unexpected paging fields: %+v", e)
	}
	// Relative windows move, so a cursor needs explicit start and end.
	n := fb.count()
	msg := wantErr(t, callTool(t, cs, "search_logs", map[string]any{"since": "1h", "cursor": "X"}), KindInvalidQuery)
	if !strings.Contains(msg.Error.Message, "start and end") || fb.count() != n {
		t.Fatalf("message = %q", msg.Error.Message)
	}
	wantErr(t, callTool(t, cs, "search_traces", map[string]any{"cursor": "X"}), KindInvalidQuery)
}

func TestEmptyIsSuccess(t *testing.T) {
	cases := map[string]string{
		"search_logs":          `{"logs":[],"count":0}`,
		"search_traces":        `{"traces":[]}`,
		"list_services":        `{"services":[],"serviceDetails":[]}`,
		"discover_metrics":     `{"metrics":[]}`,
		"list_telemetry_names": `{"names":[]}`,
		"list_tags":            `{"axes":{}}`,
	}
	for tool, body := range cases {
		args := map[string]any{}
		if tool == "list_telemetry_names" {
			args["signal"] = "logs"
		}
		cs := connect(t, &fakeBackend{fn: respond(200, body)}, testOpts())
		res := callTool(t, cs, tool, args)
		e := wantOK(t, res)
		if e.Empty == nil || !*e.Empty || e.Count == nil || *e.Count != 0 || e.Truncated {
			t.Errorf("%s: want empty=true count=0, got %s", tool, resultText(t, res))
		}
	}
	// Non-empty axes object.
	cs := connect(t, &fakeBackend{fn: respond(200, `{"axes":{"environment":["prod"],"team":["a"]}}`)}, testOpts())
	e := wantOK(t, callTool(t, cs, "list_tags", map[string]any{}))
	if e.Count == nil || *e.Count != 2 || *e.Empty {
		t.Errorf("axes: %+v", e)
	}
	// Query shapes.
	cs = connect(t, &fakeBackend{fn: respond(200, `{"value":null,"previous":null,"delta":null}`)}, testOpts())
	e = wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "agg": "count", "shape": "single"}))
	if e.Empty == nil || !*e.Empty {
		t.Errorf("single null should be empty: %+v", e)
	}
	cs = connect(t, &fakeBackend{fn: respond(200, `{"value":3,"previous":null,"delta":null,"unit":"count"}`)}, testOpts())
	e = wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "agg": "count", "shape": "single"}))
	if *e.Empty || *e.Count != 1 || e.Unit != "count" {
		t.Errorf("single value: %+v", e)
	}
	cs = connect(t, &fakeBackend{fn: respond(200, `{"rows":[{"name":"a","value":1}],"truncated":true}`)}, testOpts())
	e = wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "agg": "count", "shape": "top"}))
	if *e.Count != 1 || !e.Truncated || !strings.Contains(e.Next, "10 series") {
		t.Errorf("top rows: %+v", e)
	}
	cs = connect(t, &fakeBackend{fn: respond(200, `{"timestamps":[],"series":[],"truncated":false}`)}, testOpts())
	e = wantOK(t, callTool(t, cs, "query_telemetry", map[string]any{"signal": "logs", "agg": "count"}))
	if !*e.Empty {
		t.Errorf("empty series: %+v", e)
	}
}

func TestMetricUnitFromData(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, `{"timestamps":[1],"series":[{"name":"orders","values":[1.5]}],"truncated":false,"unit":"request/second"}`)}
	cs := connect(t, fb, testOpts())
	e := wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "operation": "throughput", "metric_type": "delta_counter", "unit": "request"}))
	if e.Unit != "request/second" {
		t.Fatalf("unit = %q", e.Unit)
	}
	// No data.unit -> no envelope unit (never guessed).
	fb.fn = respond(200, `{"timestamps":[1],"series":[{"name":"orders","values":[1.5]}],"truncated":false}`)
	e = wantOK(t, callTool(t, cs, "query_metrics", map[string]any{"name": "x", "operation": "throughput", "metric_type": "delta_counter", "unit": "request"}))
	if e.Unit != "" {
		t.Fatalf("unit = %q, want none", e.Unit)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		kind   string
		substr string
	}{
		{400, `{"error":"delta_counter requires DELTA temporality"}`, KindInvalidQuery, "delta_counter requires DELTA temporality"},
		{422, `{"error":"query exceeds 100000 matching rows; narrow the range or filters"}`, KindInvalidQuery, "narrow the range"},
		{401, `{"error":"unauthorized","message":"invalid agent key"}`, KindAuth, "invalid agent key"},
		{403, `{"error":"forbidden","message":"agent keys are read-only"}`, KindForbidden, "agent keys are read-only"},
		{404, `{"error":"trace not found"}`, KindNotFound, "trace not found"},
		{429, `{"error":"slow down"}`, KindRateLimited, "slow down"},
		{413, `{"error":"too big"}`, KindTooLarge, "too big"},
		{504, `{"error":"metric discovery timed out; narrow the time range or selectors"}`, KindUnavailable, "narrow"},
		{500, `{"error":"unable to query telemetry"}`, KindUnavailable, "unable to query"},
		{501, `{"error":"widget queries require DuckLake"}`, KindUnavailable, "DuckLake"},
		{502, `<html>bad gateway</html>`, KindUnavailable, "bad gateway"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			cs := connect(t, &fakeBackend{fn: respond(c.status, c.body)}, testOpts())
			e := wantErr(t, callTool(t, cs, "search_logs", map[string]any{}), c.kind)
			if e.Error.Status != c.status {
				t.Errorf("status = %d", e.Error.Status)
			}
			if !strings.Contains(e.Error.Message, c.substr) {
				t.Errorf("message %q lacks %q", e.Error.Message, c.substr)
			}
		})
	}
	// Transport failures.
	for name, err := range map[string]error{
		"dial":      errors.New("dial tcp: connection refused"),
		"timeout":   context.DeadlineExceeded,
		"too large": ErrResponseTooLarge,
	} {
		want := KindUnavailable
		if name == "too large" {
			want = KindTooLarge
		}
		cs := connect(t, &fakeBackend{fn: func(Request) (Response, error) { return Response{}, err }}, testOpts())
		wantErr(t, callTool(t, cs, "get_instance_status", map[string]any{}), want)
	}
	// 404 for a trace is not an empty result.
	cs := connect(t, &fakeBackend{fn: respond(404, `{"error":"trace not found"}`)}, testOpts())
	e := wantErr(t, callTool(t, cs, "get_trace", map[string]any{"trace_id": strings.Repeat("a", 32)}), KindNotFound)
	if !strings.Contains(e.Error.Message, "flush") {
		t.Errorf("not_found should mention flush delay: %q", e.Error.Message)
	}
	// Non-JSON 200.
	cs = connect(t, &fakeBackend{fn: respond(200, `<html>`)}, testOpts())
	wantErr(t, callTool(t, cs, "get_instance_status", map[string]any{}), KindUnavailable)
}

func TestInvalidInputIsReportedAsToolError(t *testing.T) {
	fb := &fakeBackend{}
	cs := connect(t, fb, testOpts())
	for name, args := range map[string]map[string]any{
		"query_metrics":   {"name": "x", "tags": []string{"environment:prod", "environment:dev"}},
		"query_telemetry": {"signal": "metrics", "agg": "count"},
		"search_logs":     {"limit": 5000},
	} {
		res := callTool(t, cs, name, args)
		if !res.IsError {
			t.Errorf("%s: want a tool error, got %s", name, resultText(t, res))
		}
	}
	if fb.count() != 0 {
		t.Errorf("invalid input reached the backend")
	}
}

func TestAuthorizationForwardedFromRequestHeader(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, `{"status":"ok"}`)}
	h := NewHTTPHandler(fb, testOpts())
	rec := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_instance_status","arguments":{}}}`, map[string]string{"Authorization": "Bearer dpqa_secret"})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `\"ok\":true`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if len(fb.auths) != 1 || fb.auths[0] != "Bearer dpqa_secret" {
		t.Fatalf("backend saw auth %v", fb.auths)
	}
	// No header -> no credential invented.
	post(t, h, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_instance_status","arguments":{}}}`, nil)
	if fb.auths[1] != "" {
		t.Fatalf("auth = %q", fb.auths[1])
	}
}

func post(t *testing.T, h http.Handler, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPHandlerMethodsOriginsAndNotifications(t *testing.T) {
	h := NewHTTPHandler(&fakeBackend{}, Options{AllowedOrigins: []string{"https://claude.ai"}, Now: testOpts().Now})
	for _, m := range []string{http.MethodGet, http.MethodDelete, http.MethodPut, http.MethodOptions} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/mcp", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, rec.Code)
		}
		if rec.Header().Get("Allow") != "POST" {
			t.Errorf("%s: Allow = %q", m, rec.Header().Get("Allow"))
		}
	}
	const ping = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for origin, want := range map[string]int{
		"":                       200,
		"https://evil.example":   403,
		"http://example.com":     200, // equals the request Host (httptest uses example.com)
		"https://claude.ai":      200, // allow-listed
		"https://claude.ai.evil": 403,
		"null":                   403,
		"not a url":              403,
	} {
		hdr := map[string]string{}
		if origin != "" {
			hdr["Origin"] = origin
		}
		rec := post(t, h, ping, hdr)
		if rec.Code != want {
			t.Errorf("Origin %q = %d, want %d (%s)", origin, rec.Code, want, rec.Body.String())
		}
	}
	// tools/list over JSON response includes all tools.
	rec := post(t, h, ping, nil)
	if got := strings.Count(rec.Body.String(), `"readOnlyHint":true`); got != len(allTools) {
		t.Errorf("readOnlyHint count = %d, want %d", got, len(allTools))
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type = %q, want JSON responses", ct)
	}
	// Notifications are acknowledged with 202 and no body.
	rec = post(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if rec.Code != http.StatusAccepted {
		t.Errorf("notification = %d, want 202", rec.Code)
	}
}

func TestStreamableHTTPClientEndToEnd(t *testing.T) {
	fb := &fakeBackend{fn: respond(200, `{"services":["orders"],"serviceDetails":[{"name":"orders"}]}`)}
	srv := httptest.NewServer(NewHTTPHandler(fb, testOpts()))
	defer srv.Close()
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("Authorization", "Bearer dpqa_e2e")
		return http.DefaultTransport.RoundTrip(r)
	})
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "e2e", Version: "1"}, nil).Connect(context.Background(),
		&sdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: rt}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	e := wantOK(t, callTool(t, cs, "list_services", map[string]any{"since": "24h"}))
	if e.Count == nil || *e.Count != 1 {
		t.Fatalf("env = %+v", e)
	}
	if fb.last(t).Path != "/api/v1/services" || fb.auths[len(fb.auths)-1] != "Bearer dpqa_e2e" {
		t.Fatalf("path=%s auth=%v", fb.last(t).Path, fb.auths)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPBackend(t *testing.T) {
	var got struct {
		method, path, rawQuery, auth, ctype string
		body                                []byte
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.rawQuery = r.Method, r.URL.Path, r.URL.RawQuery
		got.auth, got.ctype = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		got.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(418)
		_, _ = w.Write([]byte(`{"error":"teapot"}`))
	}))
	defer srv.Close()

	for _, base := range []string{srv.URL, srv.URL + "/", srv.URL + "/duckparq", srv.URL + "/duckparq/", srv.URL + "/a/b/"} {
		prefix := strings.TrimRight(strings.TrimPrefix(base, srv.URL), "/")
		b := NewHTTPBackend(base, "dpqa_tok", nil)
		q := url.Values{"start": {"2026-12-11T10:00:00Z"}, "tag": {"a:b", "c:d"}}
		resp, err := b.Do(context.Background(), Request{Method: "GET", Path: "/api/v1/services", Query: q})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Status != 418 || !strings.Contains(string(resp.Body), "teapot") {
			t.Fatalf("response = %+v", resp)
		}
		if got.path != prefix+"/api/v1/services" {
			t.Errorf("base %q: path = %q", base, got.path)
		}
		if got.auth != "Bearer dpqa_tok" {
			t.Errorf("auth = %q", got.auth)
		}
		if got.rawQuery != q.Encode() {
			t.Errorf("query = %q", got.rawQuery)
		}
	}
	b := NewHTTPBackend(srv.URL+"/p", "tok", &http.Client{Timeout: 5 * time.Second})
	if _, err := b.Do(context.Background(), Request{Method: "POST", Path: "/api/v1/query", Body: []byte(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.ctype != "application/json" || string(got.body) != `{"a":1}` || got.path != "/p/api/v1/query" {
		t.Errorf("post = %+v", got)
	}
	// Unreachable server -> error (mapped to unavailable by the tools).
	dead := httptest.NewServer(nil)
	dead.Close()
	if _, err := NewHTTPBackend(dead.URL, "t", nil).Do(context.Background(), Request{Method: "GET", Path: "/api/v1/stats"}); err == nil {
		t.Error("expected a transport error")
	}
}

func TestHTTPBackendBoundsResponseSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := bytes.Repeat([]byte("x"), 1<<20)
		for i := 0; i < 17; i++ {
			_, _ = w.Write(chunk)
		}
	}))
	defer srv.Close()
	_, err := NewHTTPBackend(srv.URL, "t", nil).Do(context.Background(), Request{Method: "GET", Path: "/api/v1/stats"})
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestHandlerBackendForwardsContextCredential(t *testing.T) {
	var gotAuth, gotPath, gotQuery, gotMethod string
	var gotBody []byte
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath, gotQuery, gotMethod = r.Header.Get("Authorization"), r.URL.Path, r.URL.RawQuery, r.Method
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"hello":"world"}`))
	})
	b := NewHandlerBackend(inner)
	ctx := WithAuthorization(context.Background(), "Bearer dpqa_ctx")
	resp, err := b.Do(ctx, Request{Method: "POST", Path: "/api/v1/query", Query: url.Values{"x": {"1"}}, Body: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 201 || string(resp.Body) != `{"hello":"world"}` {
		t.Fatalf("resp = %+v", resp)
	}
	if gotAuth != "Bearer dpqa_ctx" || gotPath != "/api/v1/query" || gotQuery != "x=1" || gotMethod != "POST" || string(gotBody) != "{}" {
		t.Fatalf("inner saw %q %q %q %q %q", gotAuth, gotPath, gotQuery, gotMethod, gotBody)
	}
	// No credential in ctx -> none sent.
	if _, err := b.Do(context.Background(), Request{Method: "GET", Path: "/api/v1/stats"}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Fatalf("auth = %q", gotAuth)
	}
}

// The full chain used by the server: HTTP request -> handler -> HandlerBackend -> inner mux.
func TestHandlerBackendThroughHTTPHandler(t *testing.T) {
	var sawAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/stats", func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	h := NewHTTPHandler(NewHandlerBackend(mux), testOpts())
	rec := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_instance_status","arguments":{}}}`, map[string]string{"Authorization": "Bearer dpqa_chain"})
	if rec.Code != 200 || sawAuth != "Bearer dpqa_chain" {
		t.Fatalf("code=%d auth=%q body=%s", rec.Code, sawAuth, rec.Body.String())
	}
}
