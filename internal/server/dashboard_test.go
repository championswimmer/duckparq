package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestDashboardCRUDAndEffectiveQuery(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	h := newE2EHarness(t, now, 0, nil, nil)
	const base = "/api/v1/dashboards"
	for _, route := range []struct{ method, path string }{
		{"GET", base}, {"POST", base}, {"GET", base + "/1"}, {"PUT", base + "/1"}, {"DELETE", base + "/1"},
		{"POST", base + "/1/widgets"}, {"PUT", "/api/v1/widgets/1"}, {"DELETE", "/api/v1/widgets/1"}, {"PUT", base + "/1/order"},
	} {
		code, _, body := h.doReq(t, route.method, route.path, nil, nil)
		if code != 401 {
			t.Fatalf("unauthenticated %s %s => %d: %s", route.method, route.path, code, body)
		}
	}
	code, headers, body := h.doReq(t, "POST", "/api/v1/auth/setup", []byte(`{"password":"dashboard-test-password"}`), nil)
	if code != 201 {
		t.Fatalf("setup => %d %s", code, body)
	}
	cookies := (&http.Response{Header: headers}).Cookies()
	request := func(method, path, body string, status int, target any) {
		t.Helper()
		code, _, raw := h.doReq(t, method, path, []byte(body), nil, cookies...)
		if code != status {
			t.Fatalf("%s %s => %d want %d: %s", method, path, code, status, raw)
		}
		if target != nil {
			if err := json.Unmarshal(raw, target); err != nil {
				t.Fatalf("%s %s: %s: %v", method, path, raw, err)
			}
		}
	}
	var d dashboards.Dashboard
	request("POST", base, `{"name":"Future","default_range":"6h","tags":{"project":"future","lang":"js"}}`, 201, &d)
	path := fmt.Sprintf("%s/%d", base, d.ID)
	const widget = `{"title":"Log count","kind":"stat","width":"third","query":{"signal":"logs","agg":"count","range":"1h","tags":{"lang":"go"}}}`
	for _, invalid := range []string{
		strings.Replace(widget, `"stat"`, `"chart"`, 1),
		strings.Replace(widget, `"third"`, `"custom"`, 1),
		strings.Replace(widget, `"count"`, `"p99"`, 1),
		strings.Replace(widget, `"range":"1h"`, `"range":"1h","step":30`, 1),
		strings.Replace(widget, `"lang":"go"`, `"lang":"invalid_value"`, 1),
	} {
		var failure struct{ Error string }
		request("POST", path+"/widgets", invalid, 400, &failure)
		if failure.Error == "" {
			t.Fatalf("missing validation error: %s", invalid)
		}
	}
	request("POST", base, `{"name":"invalid","tags":{"bad key":"tag"}}`, 400, nil)
	request("POST", base, `{"name":"invalid","default_range":"30d"}`, 400, nil)

	var w dashboards.Widget
	request("POST", path+"/widgets", widget, 201, &w)
	wpath := fmt.Sprintf("/api/v1/widgets/%d", w.ID)
	var detail dashboards.Detail
	request("GET", path, "", 200, &detail)
	if len(detail.Widgets) != 1 || detail.Widgets[0].EffectiveTags["project"] != "future" || detail.Widgets[0].EffectiveTags["lang"] != "go" {
		t.Fatalf("detail: %+v", detail)
	}
	if err := h.engine.InsertLogs(t.Context(), []ingest.LogRecord{{ServiceName: "api", Timestamp: now.Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	effective := detail.Widgets[0].Query
	effective.Tags = detail.Widgets[0].EffectiveTags
	payload, err := json.Marshal(effective)
	if err != nil {
		t.Fatal(err)
	}
	var value struct{ Value *float64 }
	request("POST", "/api/v1/query", string(payload), 200, &value)
	if value.Value != nil {
		t.Fatal("pre-tagged dashboard returned unrelated logs")
	}
	request("PUT", "/api/v1/service-tags", `{"service":"api","tags":{"project":"future","lang":"go"}}`, 204, nil)
	request("POST", "/api/v1/query", string(payload), 200, &value)
	if value.Value == nil || *value.Value != 1 {
		t.Fatal("retagging did not expose historical logs")
	}
	request("PUT", "/api/v1/service-tags", `{"service":"api","tags":{}}`, 204, nil)
	request("POST", "/api/v1/query", string(payload), 200, &value)
	if value.Value != nil {
		t.Fatal("removed tags still match")
	}
	request("PUT", path, `{"name":"Renamed","tags":{"project":"new"}}`, 200, nil)
	request("PUT", wpath, strings.Replace(widget, "Log count", "Updated title", 1), 200, &w)
	if w.Title != "Updated title" || w.EffectiveTags["project"] != "new" {
		t.Fatalf("updated widget: %+v", w)
	}
	request("PUT", path+"/order", fmt.Sprintf("[%d]", w.ID), 204, nil)
	var list struct{ Dashboards []dashboards.Dashboard }
	request("GET", base, "", 200, &list)
	if len(list.Dashboards) != 1 || list.Dashboards[0].Name != "Renamed" {
		t.Fatalf("list: %+v", list)
	}
	request("DELETE", wpath, "", 204, nil)
	request("DELETE", wpath, "", 404, nil)
	request("DELETE", path, "", 204, nil)
	request("GET", path, "", 404, nil)
}
