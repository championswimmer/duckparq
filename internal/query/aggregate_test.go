package query

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

func postWidget(t *testing.T, api *API, spec map[string]any, status int, out any) {
	t.Helper()
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.HandleAggregate(rec, httptest.NewRequest(http.MethodPost, "/api/v1/query", bytes.NewReader(body)))
	if rec.Code != status {
		t.Fatalf("query %s: status %d, want %d: %s", body, rec.Code, status, rec.Body.String())
	}
	if out != nil {
		mustUnmarshal(t, rec.Body.Bytes(), out)
	}
}

func TestInvalidWidgetRejectedBeforeStorage(t *testing.T) {
	// Neither a registry nor a query engine is available: reaching either is a test failure.
	api := NewAPI(nil, false, nil)
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"name", "name'; --"}, {"filters", []any{map[string]string{"key": "x')", "eq": "y"}}},
		{"group_by", "bad;key"}, {"group_by", "tag:bad'axis"}, {"tags", map[string]string{"role": "bad'value"}},
		{"tags", map[string]string{"bad;axis": "api"}}, {"signal", "other"}, {"agg", "p50"}, {"agg", "median"},
		{"field", "duration_ms"}, {"step", 120}, {"range", "30d"}, {"range", map[string]int{"start": 3, "end": 2}},
		{"group_by", "tag:"}, {"filters", []any{map[string]string{"key": "http.route"}}},
		{"operation", "gauge_level"}, {"operation", "median"},
		{"service", "not-allowed-on-spans"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			spec := map[string]any{"signal": "metrics", "range": "1h", "agg": "count", "tags": map[string]string{"role": "api"}}
			if tc.key == "service" {
				spec["signal"] = "spans"
			}
			spec[tc.key] = tc.value
			postWidget(t, api, spec, 400, nil)
		})
	}
}

// The tag-resolved-to-nothing path never reaches the engine but still reports units.
func TestUnresolvedTagResultCarriesUnit(t *testing.T) {
	api := NewAPI(nil, false, testRegistry(t))
	for _, tc := range []struct {
		spec map[string]any
		want string
	}{
		{map[string]any{"signal": "metrics", "name": "requests", "operation": "throughput", "metric_type": "delta_counter", "unit": "request"}, "request/second"},
		{map[string]any{"signal": "metrics", "name": "requests", "operation": "throughput", "metric_type": "delta_counter", "unit": ""}, "per_second"},
		{map[string]any{"signal": "metrics", "name": "latency", "operation": "observation_count", "metric_type": "histogram", "aggregation_temporality": "DELTA", "unit": "ms"}, "count"},
		{map[string]any{"signal": "spans", "agg": "p95"}, "ms"},
		{map[string]any{"signal": "logs", "agg": "rate"}, "count/second"},
		{map[string]any{"signal": "metrics", "name": "requests", "agg": "sum"}, ""},
	} {
		for _, shape := range []string{"timeseries", "top", "single"} {
			spec := map[string]any{"range": "1h", "shape": shape, "tags": map[string]string{"role": "nobody"}}
			for k, v := range tc.spec {
				spec[k] = v
			}
			var out map[string]any
			postWidget(t, api, spec, 200, &out)
			unit, present := out["unit"]
			if (tc.want == "") == present || (present && unit != tc.want) {
				t.Fatalf("%v/%s: unit = %v (present %v), want %q: %v", tc.spec, shape, unit, present, tc.want, out)
			}
		}
	}
}

func TestMetricOperationValidation(t *testing.T) {
	api := NewAPI(nil, false, nil)
	emptyUnit := ""
	valid := map[string]any{
		"signal": "metrics", "name": "requests", "operation": "delta_total",
		"metric_type": "delta_counter", "unit": emptyUnit, "range": "1h",
	}
	for name, mutate := range map[string]func(map[string]any){
		"missing name": func(spec map[string]any) { delete(spec, "name") },
		"missing type": func(spec map[string]any) { delete(spec, "metric_type") },
		"missing unit": func(spec map[string]any) { delete(spec, "unit") },
		"wrong type":   func(spec map[string]any) { spec["metric_type"] = "gauge" },
		"nonmonotonic": func(spec map[string]any) { spec["monotonic"] = false },
		"agg conflict": func(spec map[string]any) { spec["agg"] = "sum" },
		"selector on spans": func(spec map[string]any) {
			spec["signal"], spec["operation"], spec["agg"] = "spans", "", "count"
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := make(map[string]any, len(valid)+1)
			for key, value := range valid {
				spec[key] = value
			}
			mutate(spec)
			postWidget(t, api, spec, 400, nil)
		})
	}
}

func TestDistributionOperationValidation(t *testing.T) {
	api := NewAPI(nil, false, nil)
	valid := map[string]any{
		"signal": "metrics", "name": "latency", "operation": "histogram_p95",
		"metric_type": "histogram", "aggregation_temporality": "DELTA",
		"unit": "ms", "range": "1h",
	}
	for name, mutate := range map[string]func(map[string]any){
		"missing name":        func(spec map[string]any) { delete(spec, "name") },
		"missing unit":        func(spec map[string]any) { delete(spec, "unit") },
		"missing temporality": func(spec map[string]any) { delete(spec, "aggregation_temporality") },
		"wrong type":          func(spec map[string]any) { spec["metric_type"] = "gauge" },
		"agg conflict":        func(spec map[string]any) { spec["agg"] = "p95" },
		"summary temporality": func(spec map[string]any) {
			spec["metric_type"] = "summary"
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := make(map[string]any, len(valid)+1)
			for key, value := range valid {
				spec[key] = value
			}
			mutate(spec)
			postWidget(t, api, spec, 400, nil)
		})
	}
}

func TestWidgetQueries(t *testing.T) {
	t.Run("disk", func(t *testing.T) { exerciseWidgets(t, config.S3Config{}) })
	if ep := os.Getenv("DUCKPARQ_TEST_MINIO_ENDPOINT"); ep != "" {
		t.Run("minio", func(t *testing.T) {
			exerciseWidgets(t, config.S3Config{
				Endpoint: ep, Region: "us-east-1", Bucket: "duckparq-query-test", Prefix: "query-" + strconv.FormatInt(time.Now().UnixNano(), 10),
				AccessKeyID: "minioadmin", SecretAccessKey: "minioadmin", ForcePathStyle: true,
			})
		})
	}
}

func exerciseWidgets(t *testing.T, s3 config.S3Config) {
	dir := t.TempDir()
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{CatalogPath: filepath.Join(dir, "catalog.ducklake"), DataPath: filepath.Join(dir, "data"), S3: s3})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	if engine.S3Ready() != (s3.Bucket != "") {
		t.Fatal("unexpected data backend")
	}
	api := NewAPI(engine, engine.S3Ready(), testRegistry(t))
	start := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	window := map[string]any{"start": start.Unix(), "end": at(100).Format(time.RFC3339)}
	req := func(signal, agg, name, shape string) map[string]any {
		return map[string]any{"signal": signal, "agg": agg, "name": name, "shape": shape, "range": window}
	}
	var b ingest.Batch
	for i, v := range []float64{2, 4, 6, 8} {
		b.Spans = append(b.Spans, ingest.Span{ServiceName: "api", Name: "GET /{code}", StartTime: at(1 + i), EndTime: at(2 + i), DurationMs: v, Attributes: map[string]string{"http.route": "/{code}"}})
	}
	b.Spans = append(b.Spans, ingest.Span{ServiceName: "api", Name: "GET /{code}", StartTime: at(-5), EndTime: at(-4), DurationMs: 3})
	metric := func(service, stream, typ, temp string, tick int, v float64) {
		b.Metrics = append(b.Metrics, ingest.MetricPoint{Name: "requests", ServiceName: service, Attributes: map[string]string{"stream.id": stream}, Type: typ, IsMonotonic: typ == "sum", AggregationTemporality: temp, Timestamp: at(tick), Value: v})
	}
	// Two independent cumulative streams share a displayed group. Range-start
	// predecessors, a reset, a gauge and a delta sum all contribute differently.
	for _, sample := range []struct {
		t int
		v float64
	}{{-1, 100}, {0, 106}, {10, 110}, {20, 2}, {30, 9}, {100, 900}} {
		metric("api", "a", "sum", "CUMULATIVE", sample.t, sample.v)
	}
	metric("api", "b", "sum", "CUMULATIVE", 0, 500)
	metric("api", "b", "sum", "CUMULATIVE", 10, 512)
	metric("other", "a", "sum", "DELTA", 1, 5)
	metric("other", "a", "gauge", "", 2, 3)
	for i := 0; i < 12; i++ {
		service := "svc-" + strconv.Itoa(i)
		if i < 11 {
			putTags(t, api, service, map[string]string{"project": "p" + strconv.Itoa(i)}, 204)
		}
		for j := 0; j <= i; j++ {
			b.Logs = append(b.Logs, ingest.LogRecord{ServiceName: service, Timestamp: at(j), Body: "request complete", Severity: "INFO", Attributes: map[string]string{"http.route": "/foo"}})
		}
	}
	if err := engine.FlushBatch(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	putTags(t, api, "api", map[string]string{"lang": "go", "role": "api"}, 204)
	putTags(t, api, "other", map[string]string{"lang": "go"}, 204)

	for _, tc := range []struct {
		agg  string
		want float64
	}{{"count", 4}, {"sum", 20}, {"avg", 5}, {"min", 2}, {"max", 8}, {"p50", 5}, {"p95", 7.7}, {"p99", 7.94}, {"rate", 0.04}} {
		t.Run(tc.agg, func(t *testing.T) {
			var out aggregate.Single
			postWidget(t, api, req("spans", tc.agg, "GET /{code}", "single"), 200, &out)
			previous := 3.0
			switch tc.agg {
			case "count":
				previous = 1
			case "rate":
				previous = 0.01
			}
			wantUnit := map[string]string{"count": "count", "rate": "count/second"}[tc.agg]
			if wantUnit == "" {
				wantUnit = "ms"
			}
			if out.Unit != wantUnit {
				t.Fatalf("%s: unit = %q, want %q", tc.agg, out.Unit, wantUnit)
			}
			if out.Value == nil || math.Abs(*out.Value-tc.want) > 1e-9 || out.Previous == nil || *out.Previous != previous || out.Delta == nil || math.Abs(*out.Delta-(tc.want-previous)) > 1e-9 {
				t.Fatalf("%s: %+v", tc.agg, out)
			}
		})
	}
	for _, tc := range []struct {
		agg  string
		want float64
	}{{"sum", 37}, {"rate", 0.37}} {
		var out aggregate.Single
		postWidget(t, api, req("metrics", tc.agg, "requests", "single"), 200, &out)
		if out.Unit != "" {
			t.Fatalf("legacy metric %s without a selected unit reported %q", tc.agg, out.Unit)
		}
		if out.Value == nil || math.Abs(*out.Value-tc.want) > 1e-9 {
			t.Fatalf("cumulative %s: got %v, want %v", tc.agg, out.Value, tc.want)
		}
	}
	spec := req("metrics", "sum", "requests", "timeseries")
	spec["service"] = "other"
	spec["group_by"] = "stream.id"
	var scoped aggregate.Timeseries
	postWidget(t, api, spec, 200, &scoped)
	if len(scoped.Series) != 1 || scoped.Series[0].Name != "a" ||
		scoped.Series[0].Values[1] == nil || *scoped.Series[0].Values[1] != 5 ||
		scoped.Series[0].Values[2] == nil || *scoped.Series[0].Values[2] != 3 {
		t.Fatalf("service-scoped metric query: %+v", scoped.Series)
	}
	spec = req("metrics", "sum", "requests", "timeseries")
	spec["tags"] = map[string]string{"lang": "go", "role": "api"}
	spec["group_by"] = "tag:role"
	var line aggregate.Timeseries
	postWidget(t, api, spec, 200, &line)
	if len(line.Timestamps) != 100 || line.Timestamps[0] != float64(start.Unix()) || len(line.Series) != 1 || line.Series[0].Name != "api" {
		t.Fatalf("line shape: %+v", line)
	}
	values := line.Series[0].Values
	if len(values) != 100 || *values[0] != 6 || values[1] != nil || *values[10] != 16 || *values[20] != 0 || *values[30] != 7 {
		t.Fatalf("unaligned cumulative series: %v", values)
	}
	putTags(t, api, "api", map[string]string{"role": "worker"}, 204)
	postWidget(t, api, spec, 200, &line)
	if len(line.Series) != 0 || len(line.Timestamps) != 0 {
		t.Fatal("retagging broadened the query")
	}
	spec["tags"] = map[string]string{"unknown": "value"}
	postWidget(t, api, spec, 200, &line)
	if len(line.Series) != 0 {
		t.Fatal("unknown tag matched services")
	}
	delete(spec, "tags")
	postWidget(t, api, spec, 200, &line)
	if len(line.Series) != 2 || line.Series[0].Name != "worker" || line.Series[1].Name != "(untagged)" {
		t.Fatalf("retagged groups: %+v", line.Series)
	}
	spec["group_by"] = "tag:absent"
	postWidget(t, api, spec, 400, nil)

	spec = req("logs", "count", "complete", "top")
	spec["group_by"] = "tag:project"
	var top aggregate.Top
	postWidget(t, api, spec, 200, &top)
	if !top.Truncated || len(top.Rows) != 10 || top.Rows[0] != (aggregate.Row{Name: "(untagged)", Value: 12}) || top.Rows[9].Value != 3 {
		t.Fatalf("top: %+v", top)
	}
	spec["shape"] = "timeseries"
	postWidget(t, api, spec, 200, &line)
	if !line.Truncated || len(line.Series) != 10 || line.Series[0].Name != "(untagged)" {
		t.Fatal("unexpected top-10 time series")
	}
	spec["shape"] = "top"
	spec["group_by"] = "http.route"
	spec["filters"] = []map[string]string{{"key": "http.route", "eq": "/foo"}}
	postWidget(t, api, spec, 200, &top)
	if len(top.Rows) != 1 || top.Rows[0] != (aggregate.Row{Name: "/foo", Value: 78}) {
		t.Fatalf("dotted key: %+v", top)
	}
	spec["filters"] = []map[string]string{{"key": "http.route", "eq": "/foo"}, {"key": "missing", "eq": ""}}
	postWidget(t, api, spec, 200, &top)
	if len(top.Rows) != 0 {
		t.Fatalf("AND filters: %+v", top)
	}

	for _, tc := range []struct {
		path string
		h    http.HandlerFunc
		key  string
		want []string
	}{
		{"/names?signal=metrics&tag=role:worker", api.HandleQueryNames, "names", []string{"requests"}},
		{"/names?signal=metrics&tag=role:worker&tag=lang:go", api.HandleQueryNames, "names", nil},
		{"/attributes?name=requests&tag=role:worker", api.HandleQueryAttributes, "attributes", []string{"stream.id"}},
		{"/attributes?signal=logs&name=complete", api.HandleQueryAttributes, "attributes", []string{"http.route"}},
	} {
		rec := doQuery(t, tc.h, "/api/v1/query"+tc.path)
		var got map[string][]string
		mustUnmarshal(t, rec.Body.Bytes(), &got)
		if rec.Code != 200 || got[tc.key] == nil || !slices.Equal(got[tc.key], tc.want) {
			t.Fatalf("%s => %s", tc.path, rec.Body.String())
		}
	}

	// Text query language execution via POST /api/v1/query.
	var qlTop aggregate.Top
	postWidget(t, api, map[string]any{
		"query": `requests{tag:role=worker, stream.id="a"} | sum by tag:role`,
		"range": window,
		"shape": "top",
	}, 200, &qlTop)
	if len(qlTop.Rows) != 1 || qlTop.Rows[0].Name != "worker" || math.Abs(qlTop.Rows[0].Value-17) > 1e-9 {
		t.Fatalf("QL top query = %+v", qlTop)
	}

	var qlStruct aggregate.Single
	postWidget(t, api, map[string]any{
		"query": `requests{service=api, type=cumulative_counter, unit=""} | cumulative_increase`,
		"range": window,
		"shape": "single",
	}, 200, &qlStruct)
	if qlStruct.Value == nil || math.Abs(*qlStruct.Value-31) > 1e-9 || qlStruct.Unit != "" {
		t.Fatalf("QL structured single = %+v (val=%v)", qlStruct, qlStruct.Value)
	}
}

type stubSuggestionEngine struct {
	storage.Engine
	windows []time.Duration
}

func (s *stubSuggestionEngine) Aggregate(context.Context, aggregate.Plan) (any, error) {
	return nil, nil
}

func (s *stubSuggestionEngine) QuerySuggestions(_ context.Context, _ string, _ string, _ bool, _ []string, start, end time.Time) ([]string, error) {
	dur := end.Sub(start).Round(time.Minute)
	s.windows = append(s.windows, dur)
	if dur > time.Hour {
		return nil, storage.ErrQueryRowLimit
	}
	return []string{"http.requests", "system.cpu"}, nil
}

func TestQuerySuggestionsFallsBackToNarrowerWindowOnRowLimit(t *testing.T) {
	stub := &stubSuggestionEngine{}
	api := NewAPI(stub, false, testRegistry(t))
	rec := doQuery(t, api.HandleQueryNames, "/api/v1/query/names?signal=metrics")
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Names []string `json:"names"`
	}
	mustUnmarshal(t, rec.Body.Bytes(), &got)
	if !slices.Equal(got.Names, []string{"http.requests", "system.cpu"}) {
		t.Fatalf("names = %v", got.Names)
	}
	wantWindows := []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, 6 * time.Hour, time.Hour}
	if !slices.Equal(stub.windows, wantWindows) {
		t.Fatalf("attempted windows = %v, want %v", stub.windows, wantWindows)
	}
}
