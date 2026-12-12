package query

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

func putTags(t *testing.T, api *API, service string, tags map[string]string, status int) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"service": service, "tags": tags})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.HandleReplaceTags(rec, httptest.NewRequest(http.MethodPut, "/api/v1/service-tags", bytes.NewReader(body)))
	if rec.Code != status {
		t.Fatalf("PUT %s => %d, want %d: %s", body, rec.Code, status, rec.Body.String())
	}
}

func TestServiceTagQueries(t *testing.T) {
	dir := t.TempDir()
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(dir, "catalog.ducklake"), DataPath: filepath.Join(dir, "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	api := NewAPI(engine, false, testRegistry(t))
	odd := " API's /east.test "
	now := time.Now().UTC().Truncate(time.Second)
	var batch ingest.Batch
	for _, name := range []string{odd, "unknown", "Unknown"} {
		batch.Spans = append(batch.Spans, ingest.Span{ServiceName: name, StartTime: now, EndTime: now})
		batch.Metrics = append(batch.Metrics, ingest.MetricPoint{ServiceName: name, Timestamp: now.Add(time.Minute)})
		batch.Logs = append(batch.Logs, ingest.LogRecord{ServiceName: name, Timestamp: now.Add(2 * time.Minute)})
	}
	if err := engine.FlushBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}

	// Exercise the same filters on every GET with actual DuckLake rows already on disk.
	assertRows := func(query string, want ...string) {
		t.Helper()
		for _, endpoint := range []struct {
			path, field string
			handle      http.HandlerFunc
		}{
			{"services", "services", api.HandleServices},
			{"traces", "spans", api.HandleTraces},
			{"metrics", "metrics", api.HandleMetrics},
			{"logs", "logs", api.HandleLogs},
		} {
			rec := doQuery(t, endpoint.handle, "/api/v1/"+endpoint.path+"?"+query)
			if rec.Code != 200 {
				t.Fatalf("%s?%s => %d: %s", endpoint.path, query, rec.Code, rec.Body.String())
			}
			var body map[string]json.RawMessage
			mustUnmarshal(t, rec.Body.Bytes(), &body)
			raw := body[endpoint.field]
			if len(raw) == 0 || string(raw) == "null" {
				t.Fatalf("%s returned no array: %s", endpoint.path, body)
			}
			var names []string
			if endpoint.path == "services" {
				mustUnmarshal(t, raw, &names)
			} else {
				var rows []struct {
					Service string `json:"service_name"`
				}
				mustUnmarshal(t, raw, &rows)
				for _, row := range rows {
					names = append(names, row.Service)
				}
			}
			slices.Sort(names)
			if !slices.Equal(names, want) {
				t.Fatalf("%s?%s names = %q, want %q", endpoint.path, query, names, want)
			}
		}
	}
	putTags(t, api, odd, map[string]string{" Project ": " ONE ", "lang": "go"}, 204)
	putTags(t, api, "unknown", map[string]string{"project": "one", "lang": "rust"}, 204)
	assertRows("tag=", odd, "Unknown", "unknown")
	assertRows("tag=project:one", odd, "unknown")
	assertRows("tag=project:one&tag=lang:go", odd)
	assertRows("tag=project:one&service="+url.QueryEscape(odd), odd)
	assertRows("tag=project:one&service=Unknown")
	assertRows("tag=missing:one")
	assertRows("tag=project:on")
	putTags(t, api, odd, map[string]string{"lang": "rust"}, 204)
	assertRows("tag=lang:go")
	assertRows("tag=project:one", "unknown")
	assertRows("tag=lang:rust", odd, "unknown")
	putTags(t, api, "unknown", map[string]string{}, 204)
	assertRows("tag=project:one")

	putTags(t, api, "future", map[string]string{"lang": "rust"}, 204)
	rec := doQuery(t, api.HandleServices, "/api/v1/services?tag=lang:rust")
	var out struct {
		Services       []string
		ServiceDetails []serviceDetail
	}
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if !slices.Equal(out.Services, []string{odd, "future"}) || len(out.ServiceDetails) != 2 {
		t.Fatalf("service list: %+v", out)
	}
	first, future := out.ServiceDetails[0], out.ServiceDetails[1]
	if first.Name != odd || first.LastSeen == nil || !first.LastSeen.Equal(batch.Logs[0].Timestamp) || first.Tags["lang"] != "rust" || future.Name != "future" || future.LastSeen != nil || future.Tags["lang"] != "rust" {
		t.Fatalf("service details: %+v", out)
	}
	assertRows("tag=lang:rust&start="+now.Format(time.RFC3339), odd)
	putTags(t, api, "future", map[string]string{}, 204)
	assertRows("tag=lang:rust", odd)
}

func TestTagValidationAndCaps(t *testing.T) {
	api := NewAPI(storage.NewMemoryStubEngine(), false, testRegistry(t))
	putTags(t, api, "a", map[string]string{"keep": "yes"}, 204)
	for _, invalid := range []map[string]string{nil, {"": "x"}, {"x": ""}, {"a": "b_c"}, {"x.y": "z"},
		{strings.Repeat("a", 25): "v"}, {"a": strings.Repeat("v", 33)}, {" X ": "v", "x": "v2"}} {
		putTags(t, api, "a", invalid, 400)
	}

	putTags(t, api, "other", map[string]string{"two": "v", "three": "v", "four": "v", "five": "v"}, 204)
	putTags(t, api, "other", map[string]string{"two": "v", "three": "v", "four": "v", "five": "v", "six": "v"}, 400)
	for i := 0; i < 19; i++ {
		putTags(t, api, fmt.Sprint(i), map[string]string{"keep": fmt.Sprint(i)}, 204)
	}
	putTags(t, api, "overflow", map[string]string{"keep": "extra"}, 400)
	rec := doQuery(t, api.HandleTags, "/api/v1/tags")
	var result struct{ Axes map[string][]string }
	mustUnmarshal(t, rec.Body.Bytes(), &result)
	if len(result.Axes) != 5 || len(result.Axes["keep"]) != 20 || !slices.Contains(result.Axes["keep"], "yes") || !slices.IsSorted(result.Axes["keep"]) {
		t.Fatalf("unexpected axes after rejected writes: %v", result.Axes)
	}
	putTags(t, api, "a", map[string]string{"keep": "replacement"}, 204)
	for _, q := range []string{"tag=incomplete", "tag=x:a_b", "tag=lang:go&tag=lang:rust", "tag=x:%zz"} {
		if rec := doQuery(t, api.HandleLogs, "/api/v1/logs?"+q); rec.Code != 400 {
			t.Fatalf("%s => %d", q, rec.Code)
		}
	}
}

func TestAtomicServiceTagEdit(t *testing.T) {
	api := NewAPI(storage.NewMemoryStubEngine(), false, testRegistry(t))
	putTags(t, api, "future", map[string]string{"project": "one", "role": "old"}, 204)
	value := "worker"
	body, err := json.Marshal(map[string]any{"service": "future", "axis": "role", "value": value})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.HandleReplaceTags(rec, httptest.NewRequest(http.MethodPut, "/api/v1/service-tags", bytes.NewReader(body)))
	if rec.Code != 204 {
		t.Fatalf("atomic update => %d: %s", rec.Code, rec.Body.String())
	}
	removeBody := []byte(`{"service":"future","axis":"role","value":null}`)
	rec = httptest.NewRecorder()
	api.HandleReplaceTags(rec, httptest.NewRequest(http.MethodPut, "/api/v1/service-tags", bytes.NewReader(removeBody)))
	if rec.Code != 204 {
		t.Fatalf("atomic remove => %d: %s", rec.Code, rec.Body.String())
	}
	snapshot, err := api.registry.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot["future"]["project"] != "one" || len(snapshot["future"]) != 1 {
		t.Fatalf("atomic edit did not preserve other axes: %v", snapshot)
	}

	rec = httptest.NewRecorder()
	api.HandleReplaceTags(
		rec,
		httptest.NewRequest(http.MethodPut, "/api/v1/service-tags", strings.NewReader(`{"service":"future","axis":"role"}`)),
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("omitted atomic value => %d, want 400: %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	api.HandleReplaceTags(
		rec,
		httptest.NewRequest(http.MethodPut, "/api/v1/service-tags", strings.NewReader(`{"service":"future","axis":"role","value":12}`)),
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-string atomic value => %d, want 400: %s", rec.Code, rec.Body.String())
	}
}
