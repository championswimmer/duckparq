package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestSettingsAPI(t *testing.T) {
	h := newE2EHarness(t, time.Now().UTC(), 0, nil, nil)
	for _, method := range []string{"GET", "PUT"} {
		if code, _, body := h.doReq(t, method, "/api/v1/settings", []byte(`{"settings":{"retention":"24h"}}`), nil); code != 401 {
			t.Fatalf("unauthenticated %s => %d: %s", method, code, body)
		}
	}
	code, headers, body := h.doReq(t, "POST", "/api/v1/auth/setup", []byte(`{"password":"settings-test-password"}`), nil)
	if code != 201 {
		t.Fatalf("setup => %d %s", code, body)
	}
	cookies := (&http.Response{Header: headers}).Cookies()

	type resp struct {
		Settings map[string]string `json:"settings"`
		Defaults map[string]string `json:"defaults"`
		Error    string            `json:"error"`
		Key      string            `json:"key"`
	}
	do := func(method, payload string, want int) resp {
		t.Helper()
		code, _, raw := h.doReq(t, method, "/api/v1/settings", []byte(payload), nil, cookies...)
		if code != want {
			t.Fatalf("%s => %d want %d: %s", method, code, want, raw)
		}
		var out resp
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return out
	}

	got := do("GET", "", 200)
	if got.Settings["flush_interval"] != "1m" || got.Defaults["retention"] != "720h" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	got = do("PUT", `{"settings":{"retention":"48h","compaction_interval":"0","flush_max_batch":"1000"}}`, 200)
	if got.Settings["retention"] != "48h" || got.Settings["compaction_interval"] != "0" || got.Settings["flush_max_batch"] != "1000" {
		t.Fatalf("update not applied: %+v", got.Settings)
	}

	bad := do("PUT", `{"settings":{"flush_interval":"0"}}`, 400)
	if bad.Key != "flush_interval" {
		t.Fatalf("expected flush_interval validation error, got %+v", bad)
	}
	do("PUT", `{"settings":{"nope":"1"}}`, 400)
	if do("GET", "", 200).Settings["flush_interval"] != "1m" {
		t.Fatal("rejected update must not change stored settings")
	}
}
