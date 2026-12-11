package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/auth/authtest"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

const (
	agentTestSeedKey  = "seeded-agent-key-1"
	agentTestPassword = "agent-test-admin-password"
	queryBody         = `{"signal":"logs","agg":"count","range":"1h"}`
)

type agentAuthHarness struct {
	h       http.Handler
	svc     *auth.Service
	cookie  *http.Cookie
	agent   string // DB-managed agent key token
	agentID string
}

func newAgentAuthHarness(t *testing.T) *agentAuthHarness {
	t.Helper()
	engine := storage.NewMemoryStubEngine()
	buf := ingest.NewBuffer(100, time.Second, engine)
	authStore, err := auth.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = authStore.Close() })
	reg := testRegistry(t, authStore)
	dash, err := dashboards.NewStore(authStore.DB(), reg)
	if err != nil {
		t.Fatal(err)
	}
	api := query.NewAPI(engine, false, reg)
	api.SetIngestStats(buf)

	svc := auth.NewService(authStore, time.Hour)
	authtest.SeedIngestKey(t, authStore, "test-ingest", testIngestKey)
	authtest.SeedAgentKey(t, authStore, "seeded-agent", agentTestSeedKey)
	h := NewHandlerWithOptions(ingest.NewOTLPHandler(buf), api, auth.NewHandler(svc), Options{
		Datadog:    ingest.NewDatadogHandler(buf),
		Dashboards: dash,
	})

	ah := &agentAuthHarness{h: h, svc: svc}
	rec := ah.do(http.MethodPost, "/api/v1/auth/setup", `{"password":"`+agentTestPassword+`"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup = %d: %s", rec.Code, rec.Body.String())
	}
	ah.cookie = rec.Result().Cookies()[0]

	rec = ah.do(http.MethodPost, "/api/v1/auth/agent-keys", `{"name":"ci agent"}`, ah.session())
	if rec.Code != http.StatusCreated {
		t.Fatalf("create agent key = %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Key   auth.AgentKey `json:"key"`
		Token string        `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, "dpqa_") || created.Key.KeyPrefix != created.Token[:12] || created.Key.ID == "" {
		t.Fatalf("unexpected created agent key: %+v token-prefix=%q", created.Key, created.Token[:5])
	}
	ah.agent, ah.agentID = created.Token, created.Key.ID
	return ah
}

type reqOpt func(*http.Request)

func bearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func (ah *agentAuthHarness) session() reqOpt {
	return func(r *http.Request) { r.AddCookie(ah.cookie) }
}

func (ah *agentAuthHarness) do(method, path, body string, opt reqOpt) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if opt != nil {
		opt(req)
	}
	rec := httptest.NewRecorder()
	ah.h.ServeHTTP(rec, req)
	return rec
}

func errorField(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("non-JSON error body %q: %v", rec.Body.String(), err)
	}
	return body["error"], body["message"]
}

var agentReadRoutes = []struct{ method, path, body string }{
	{"GET", "/api/v1/stats", ""},
	{"GET", "/api/v1/tags", ""},
	{"GET", "/api/v1/services", ""},
	{"GET", "/api/v1/query/names?signal=metrics", ""},
	{"GET", "/api/v1/query/attributes?signal=metrics", ""},
	{"GET", "/api/v1/metrics", ""},
	{"GET", "/api/v1/metrics/discover", ""},
	{"GET", "/api/v1/logs", ""},
	{"GET", "/api/v1/logs/search", ""},
	{"GET", "/api/v1/traces", ""},
	{"GET", "/api/v1/traces/search", ""},
	{"GET", "/api/v1/traces/0000000000000000000000000000000a", ""},
	{"POST", "/api/v1/query", queryBody},
}

func TestAgentKeyReadAllowlist(t *testing.T) {
	ah := newAgentAuthHarness(t)
	for _, tok := range []struct{ name, token string }{{"db key", ah.agent}, {"seeded key", agentTestSeedKey}} {
		for _, rt := range agentReadRoutes {
			t.Run(tok.name+" "+rt.method+" "+rt.path, func(t *testing.T) {
				want := ah.do(rt.method, rt.path, rt.body, ah.session())
				if want.Code == http.StatusUnauthorized || want.Code == http.StatusForbidden {
					t.Fatalf("session baseline = %d", want.Code)
				}
				got := ah.do(rt.method, rt.path, rt.body, bearer(tok.token))
				if got.Code != want.Code {
					t.Fatalf("agent = %d (%s), want same as session %d", got.Code, got.Body.String(), want.Code)
				}
			})
		}
	}

	// HEAD is read-only and allowed on GET routes.
	if rec := ah.do(http.MethodHead, "/api/v1/services", "", bearer(ah.agent)); rec.Code != http.StatusOK {
		t.Fatalf("HEAD /api/v1/services = %d", rec.Code)
	}
}

func TestAgentKeyForbiddenOutsideAllowlist(t *testing.T) {
	ah := newAgentAuthHarness(t)
	routes := []struct{ method, path, body string }{
		{"PUT", "/api/v1/service-tags", `{}`},
		{"GET", "/api/v1/dashboards", ""},
		{"POST", "/api/v1/dashboards", `{"name":"x"}`},
		{"GET", "/api/v1/dashboards/1", ""},
		{"PUT", "/api/v1/dashboards/1", `{"name":"x"}`},
		{"DELETE", "/api/v1/dashboards/1", ""},
		{"POST", "/api/v1/dashboards/1/widgets", `{}`},
		{"PUT", "/api/v1/widgets/1", `{}`},
		{"DELETE", "/api/v1/widgets/1", ""},
		{"PUT", "/api/v1/dashboards/1/order", `{}`},
		{"GET", "/api/v1/auth/ingest-keys", ""},
		{"POST", "/api/v1/auth/ingest-keys", `{"name":"x"}`},
		{"DELETE", "/api/v1/auth/ingest-keys/abc", ""},
		{"POST", "/api/v1/auth/ingest-keys/abc/revoke", ""},
		// agent keys cannot manage agent keys (including minting new ones)
		{"GET", "/api/v1/auth/agent-keys", ""},
		{"POST", "/api/v1/auth/agent-keys", `{"name":"escalate"}`},
		{"DELETE", "/api/v1/auth/agent-keys/abc", ""},
		{"POST", "/api/v1/auth/agent-keys/abc/revoke", ""},
	}

	for _, tok := range []string{ah.agent, agentTestSeedKey} {
		for _, rt := range routes {
			rec := ah.do(rt.method, rt.path, rt.body, bearer(tok))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s with agent key = %d, want 403: %s", rt.method, rt.path, rec.Code, rec.Body.String())
			}
			if e, m := errorField(t, rec); e != "forbidden" || m != "agent keys are read-only" {
				t.Fatalf("%s %s body = %q/%q", rt.method, rt.path, e, m)
			}
		}
	}

	// The only POST allowed on the read middleware is exactly /api/v1/query. Verify the
	// middleware itself denies other methods/paths even though the mux has no such route.
	reader := auth.NewHandler(ah.svc).RequireReadAuth(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/anything", http.StatusNoContent},
		{"HEAD", "/anything", http.StatusNoContent},
		{"POST", "/api/v1/query", http.StatusNoContent},
		{"POST", "/api/v1/query/names", http.StatusForbidden},
		{"POST", "/api/v1/logs", http.StatusForbidden},
		{"PUT", "/api/v1/query", http.StatusForbidden},
		{"DELETE", "/api/v1/query", http.StatusForbidden},
		{"PATCH", "/api/v1/stats", http.StatusForbidden},
		{"DELETE", "/api/v1/stats", http.StatusForbidden},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+ah.agent)
		rec := httptest.NewRecorder()
		reader(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("middleware %s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

func TestAgentKeyInvalidCredentials401(t *testing.T) {
	ah := newAgentAuthHarness(t)

	// Revoke a second key to test revoked credentials.
	rec := ah.do("POST", "/api/v1/auth/agent-keys", `{"name":"to revoke"}`, ah.session())
	var created struct {
		Key   auth.AgentKey `json:"key"`
		Token string        `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if rec := ah.do("DELETE", "/api/v1/auth/agent-keys/"+created.Key.ID, "", ah.session()); rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d: %s", rec.Code, rec.Body.String())
	}

	cases := []struct {
		name string
		opt  reqOpt
	}{
		{"missing", nil},
		{"garbage", bearer("not-a-real-key")},
		{"garbage dpqa prefix", bearer("dpqa_" + strings.Repeat("A", 43))},
		{"revoked", bearer(created.Token)},
		{"ingest key", bearer(testIngestKey)},
		{"empty bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }},
		{"basic scheme", func(r *http.Request) { r.Header.Set("Authorization", "Basic "+ah.agent) }},
		{"agent key via X-API-Key", func(r *http.Request) { r.Header.Set("X-API-Key", ah.agent) }},
		{"agent key via cookie value", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: ah.agent})
		}},
	}
	for _, c := range cases {
		for _, rt := range agentReadRoutes {
			rec := ah.do(rt.method, rt.path, rt.body, c.opt)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s: %s %s = %d, want 401: %s", c.name, rt.method, rt.path, rec.Code, rec.Body.String())
			}
			if e, _ := errorField(t, rec); e != "unauthorized" {
				t.Fatalf("%s: error = %q", c.name, e)
			}
			if rec.Header().Get("WWW-Authenticate") != `Bearer realm="duckparq"` {
				t.Fatalf("%s: missing WWW-Authenticate: %v", c.name, rec.Header())
			}
		}
		// Session-only routes keep 401 for non-agent credentials.
		if rec := ah.do("PUT", "/api/v1/service-tags", `{}`, c.opt); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: PUT service-tags = %d, want 401", c.name, rec.Code)
		}
	}
}

func TestAgentKeyRevocationEffectiveImmediately(t *testing.T) {
	ah := newAgentAuthHarness(t)
	if rec := ah.do("GET", "/api/v1/services", "", bearer(ah.agent)); rec.Code != http.StatusOK {
		t.Fatalf("before revoke = %d", rec.Code)
	}
	if rec := ah.do("POST", "/api/v1/auth/agent-keys/"+ah.agentID+"/revoke", "", ah.session()); rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := ah.do("GET", "/api/v1/services", "", bearer(ah.agent)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke = %d, want 401", rec.Code)
	}
	// A revoked key is no longer "valid", so session-only routes also answer 401 not 403.
	if rec := ah.do("PUT", "/api/v1/service-tags", `{}`, bearer(ah.agent)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key on session-only route = %d, want 401", rec.Code)
	}
	// Revoking again is idempotent; unknown ids are 404.
	if rec := ah.do("DELETE", "/api/v1/auth/agent-keys/"+ah.agentID, "", ah.session()); rec.Code != http.StatusOK {
		t.Fatalf("second revoke = %d", rec.Code)
	}
	if rec := ah.do("DELETE", "/api/v1/auth/agent-keys/nope", "", ah.session()); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown revoke = %d, want 404", rec.Code)
	}
	// Other key unaffected.
	if rec := ah.do("GET", "/api/v1/services", "", bearer(agentTestSeedKey)); rec.Code != http.StatusOK {
		t.Fatalf("seeded key = %d", rec.Code)
	}
}

func TestAgentKeyNotAcceptedOnIngest(t *testing.T) {
	ah := newAgentAuthHarness(t)
	for _, path := range []string{"/v1/logs", "/v1/metrics", "/v1/traces", "/api/v1/validate"} {
		method := http.MethodPost
		if path == "/api/v1/validate" {
			method = http.MethodGet
		}
		for _, tok := range []string{ah.agent, agentTestSeedKey} {
			rec := ah.do(method, path, "{}", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+tok)
				r.Header.Set("X-API-Key", tok)
				r.Header.Set("DD-API-KEY", tok)
			})
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s with agent key = %d, want 401", path, rec.Code)
			}
		}
		// Control: the ingest key still works.
		if rec := ah.do(method, path, "{}", bearer(testIngestKey)); rec.Code != http.StatusOK {
			t.Fatalf("%s with ingest key = %d, want 200", path, rec.Code)
		}
	}
}

func TestAgentKeyAdminRoutesSessionOnly(t *testing.T) {
	ah := newAgentAuthHarness(t)

	// Unauthenticated -> 401.
	for _, rt := range []struct{ method, path string }{
		{"GET", "/api/v1/auth/agent-keys"}, {"POST", "/api/v1/auth/agent-keys"},
		{"DELETE", "/api/v1/auth/agent-keys/x"}, {"POST", "/api/v1/auth/agent-keys/x/revoke"},
	} {
		if rec := ah.do(rt.method, rt.path, `{"name":"x"}`, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauth = %d", rt.method, rt.path, rec.Code)
		}
	}

	rec := ah.do("GET", "/api/v1/auth/agent-keys", "", ah.session())
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d", rec.Code)
	}
	var list struct {
		Keys []map[string]any `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Keys) != 2 {
		t.Fatalf("list = %+v", list)
	}
	if _, leaked := list.Keys[0]["tokenHash"]; leaked || strings.Contains(rec.Body.String(), ah.agent) {
		t.Fatalf("list leaks secret material: %s", rec.Body.String())
	}
	if rec := ah.do("POST", "/api/v1/auth/agent-keys", `{"name":"  "}`, ah.session()); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank name = %d, want 400", rec.Code)
	}

	// Ingest-key admin list must not contain agent keys and vice versa.
	rec = ah.do("GET", "/api/v1/auth/ingest-keys", "", ah.session())
	if strings.Contains(rec.Body.String(), "ci agent") {
		t.Fatalf("agent key leaked into ingest key list: %s", rec.Body.String())
	}
}

func TestSessionStillWorksEverywhereWithAgentKeysConfigured(t *testing.T) {
	ah := newAgentAuthHarness(t)
	for _, rt := range agentReadRoutes {
		if rec := ah.do(rt.method, rt.path, rt.body, ah.session()); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Fatalf("session %s %s = %d", rt.method, rt.path, rec.Code)
		}
	}
	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/api/v1/dashboards", ""},
		{"GET", "/api/v1/auth/ingest-keys", ""},
		{"GET", "/api/v1/auth/agent-keys", ""},
		{"PUT", "/api/v1/service-tags", `{}`},
	} {
		if rec := ah.do(rt.method, rt.path, rt.body, ah.session()); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Fatalf("session %s %s = %d: %s", rt.method, rt.path, rec.Code, rec.Body.String())
		}
	}
	// Session wins even if a (bad) bearer header is also present.
	if rec := ah.do("GET", "/api/v1/services", "", func(r *http.Request) {
		r.AddCookie(ah.cookie)
		r.Header.Set("Authorization", "Bearer garbage")
	}); rec.Code != http.StatusOK {
		t.Fatalf("session+garbage bearer = %d", rec.Code)
	}
}

func TestRequireAgentAuthBearerOnly(t *testing.T) {
	ah := newAgentAuthHarness(t)
	guard := auth.NewHandler(ah.svc).RequireAgentAuth(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tc := range []struct {
		name   string
		method string
		opt    reqOpt
		want   int
	}{
		{"db key GET", "GET", bearer(ah.agent), http.StatusNoContent},
		{"db key POST", "POST", bearer(ah.agent), http.StatusNoContent},
		{"seeded key", "POST", bearer(agentTestSeedKey), http.StatusNoContent},
		{"missing", "POST", nil, http.StatusUnauthorized},
		{"garbage", "POST", bearer("nope"), http.StatusUnauthorized},
		{"ingest key", "POST", bearer(testIngestKey), http.StatusUnauthorized},
		{"session cookie only", "POST", ah.session(), http.StatusUnauthorized},
		{"X-API-Key only", "POST", func(r *http.Request) { r.Header.Set("X-API-Key", ah.agent) }, http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(tc.method, "/mcp", nil)
		if tc.opt != nil {
			tc.opt(req)
		}
		rec := httptest.NewRecorder()
		guard(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s = %d, want %d", tc.name, rec.Code, tc.want)
		}
		if tc.want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != `Bearer realm="duckparq"` {
			t.Fatalf("%s: missing WWW-Authenticate", tc.name)
		}
	}
}

func TestAgentKeyBeforeAdminSetup(t *testing.T) {
	h, authSvc := newTestServer(t)
	_, agentKey, err := authSvc.CreateAgentKey(t.Context(), "pre-setup-agent")
	if err != nil {
		t.Fatalf("CreateAgentKey: %v", err)
	}
	do := func(method, path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("GET", "/api/v1/services", ""); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "setup_required") {
		t.Fatalf("no credential before setup = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("GET", "/api/v1/services", agentKey); rec.Code != http.StatusOK {
		t.Fatalf("agent key before setup = %d", rec.Code)
	}
	if rec := do("PUT", "/api/v1/service-tags", agentKey); rec.Code != http.StatusForbidden {
		t.Fatalf("agent key on session-only route before setup = %d, want 403", rec.Code)
	}
}
