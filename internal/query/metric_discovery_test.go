package query

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

func TestMetricDiscoveryAPISelectorsAndPagination(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	points := make([]ingest.MetricPoint, 0, 122)
	for i := 0; i < 121; i++ {
		points = append(points, ingest.MetricPoint{
			Name: fmt.Sprintf("http.metric.%03d", i), ServiceName: "orders", Type: "gauge",
			Unit: "ms", Timestamp: now.Add(time.Duration(i) * time.Second),
		})
	}
	points = append(points,
		ingest.MetricPoint{Name: "shared", ServiceName: "orders", Type: "gauge", Unit: "ms", Timestamp: now},
		ingest.MetricPoint{Name: "shared", ServiceName: "orders", Type: "gauge", Unit: "s", Timestamp: now},
		ingest.MetricPoint{Name: "shared", ServiceName: "billing", Type: "gauge", Unit: "ms", Timestamp: now},
	)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: points}); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	start, end := now.Add(-time.Second).Format(time.RFC3339), now.Add(3*time.Minute).Format(time.RFC3339)
	first := "/api/v1/metrics/discover?start=" + url.QueryEscape(start) + "&end=" + url.QueryEscape(end) + "&prefix=http.metric"
	rec := doQuery(t, api.HandleMetricDiscovery, first)
	if rec.Code != http.StatusOK {
		t.Fatalf("first page = %d: %s", rec.Code, rec.Body.String())
	}
	var page storage.MetricDiscoveryResult
	mustUnmarshal(t, rec.Body.Bytes(), &page)
	if len(page.Metrics) != 100 || page.NextCursor == "" {
		t.Fatalf("first page = %d next=%q", len(page.Metrics), page.NextCursor)
	}
	second := doQuery(t, api.HandleMetricDiscovery, first+"&cursor="+url.QueryEscape(page.NextCursor))
	page = storage.MetricDiscoveryResult{}
	mustUnmarshal(t, second.Body.Bytes(), &page)
	if second.Code != http.StatusOK || len(page.Metrics) != 21 || page.NextCursor != "" {
		t.Fatalf("second page status=%d len=%d next=%q body=%s", second.Code, len(page.Metrics), page.NextCursor, second.Body.String())
	}

	mixed := doQuery(t, api.HandleMetricDiscovery, "/api/v1/metrics/discover?start="+url.QueryEscape(start)+"&end="+url.QueryEscape(end)+"&name=shared")
	var mixedResult storage.MetricDiscoveryResult
	mustUnmarshal(t, mixed.Body.Bytes(), &mixedResult)
	if len(mixedResult.Metrics) != 2 {
		t.Fatalf("mixed units returned %d records: %+v", len(mixedResult.Metrics), mixedResult.Metrics)
	}
	if mixedResult.Metrics[0].Unit == mixedResult.Metrics[1].Unit {
		t.Fatalf("mixed units were combined: %+v", mixedResult.Metrics)
	}
}

func TestMetricDiscoveryAPINoMatchingTagsAndValidation(t *testing.T) {
	api := NewAPI(storage.NewMemoryStubEngine(), false, testRegistry(t))
	now := time.Now().UTC().Truncate(time.Second)
	rangeQuery := "start=" + url.QueryEscape(now.Add(-time.Minute).Format(time.RFC3339)) +
		"&end=" + url.QueryEscape(now.Format(time.RFC3339))
	rec := doQuery(t, api.HandleMetricDiscovery, "/api/v1/metrics/discover?"+rangeQuery+"&tag=environment:missing")
	if rec.Code != http.StatusOK {
		t.Fatalf("tag no-match = %d: %s", rec.Code, rec.Body.String())
	}
	var result storage.MetricDiscoveryResult
	mustUnmarshal(t, rec.Body.Bytes(), &result)
	if result.Metrics == nil || len(result.Metrics) != 0 {
		t.Fatalf("tag no-match result = %+v", result)
	}

	invalid := []string{
		"/api/v1/metrics/discover",
		"/api/v1/metrics/discover?start=bad&end=" + fmt.Sprint(now.Unix()),
		"/api/v1/metrics/discover?" + rangeQuery + "&metric_type=bogus",
		"/api/v1/metrics/discover?" + rangeQuery + "&metric_type=delta_counter&temporality=CUMULATIVE",
		"/api/v1/metrics/discover?" + rangeQuery + "&monotonic=1",
		"/api/v1/metrics/discover?" + rangeQuery + "&limit=101",
		"/api/v1/metrics/discover?" + rangeQuery + "&cursor=not-a-cursor",
		"/api/v1/metrics/discover?" + rangeQuery + "&name=one&prefix=o",
	}
	for _, target := range invalid {
		rec := doQuery(t, api.HandleMetricDiscovery, target)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s => %d, want 400: %s", target, rec.Code, rec.Body.String())
		}
	}
}

func TestMetricDiscoveryAcceptsQuerySelectorAliases(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	now := time.Now().UTC().Truncate(time.Second)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: []ingest.MetricPoint{{
		Name: "requests", ServiceName: "api", Type: "sum", Unit: "",
		AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now,
	}}}); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	query := fmt.Sprintf(
		"/api/v1/metrics/discover?start=%d&end=%d&type=delta_counter&metric_unit=&monotonic=true",
		now.Add(-time.Second).Unix(), now.Add(time.Second).Unix(),
	)
	rec := doQuery(t, api.HandleMetricDiscovery, query)
	if rec.Code != http.StatusOK {
		t.Fatalf("alias request = %d: %s", rec.Code, rec.Body.String())
	}
	var result storage.MetricDiscoveryResult
	mustUnmarshal(t, rec.Body.Bytes(), &result)
	if len(result.Metrics) != 1 || !slices.Equal(result.Metrics[0].ValidOperations, []string{"delta_total", "throughput"}) {
		t.Fatalf("alias result = %+v", result)
	}
}

type metricDiscoveryErrorEngine struct {
	storage.Engine
	err error
}

func (e metricDiscoveryErrorEngine) DiscoverMetrics(context.Context, storage.MetricDiscoveryParams) (storage.MetricDiscoveryResult, error) {
	return storage.MetricDiscoveryResult{}, e.err
}

func TestMetricDiscoveryAPIMapsCancellationAndRowLimit(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	target := fmt.Sprintf("/api/v1/metrics/discover?start=%d&end=%d", now.Add(-time.Minute).Unix(), now.Unix())
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{"deadline", context.DeadlineExceeded, http.StatusGatewayTimeout},
		{"row limit", storage.ErrQueryRowLimit, http.StatusUnprocessableEntity},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			api := NewAPI(metricDiscoveryErrorEngine{
				Engine: storage.NewMemoryStubEngine(),
				err:    test.err,
			}, false, testRegistry(t))
			rec := doQuery(t, api.HandleMetricDiscovery, target)
			if rec.Code != test.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, test.status, rec.Body.String())
			}
		})
	}
}

func TestParseMetricDiscoveryParamsSearch(t *testing.T) {
	window := "start=2026-12-11T05:00:00Z&end=2026-12-11T06:00:00Z"
	parse := func(extra string) (storage.MetricDiscoveryParams, error) {
		values, err := url.ParseQuery(window + extra)
		if err != nil {
			t.Fatal(err)
		}
		return parseMetricDiscoveryParams(values)
	}
	for _, tc := range []struct {
		name    string
		extra   string
		want    []string
		wantErr string
	}{
		{name: "absent"},
		{name: "empty", extra: "&q="},
		{name: "whitespace only", extra: "&q=%20%20"},
		{name: "q", extra: "&q=HTTP%20%20Request%20http", want: []string{"http", "request"}},
		{name: "plus encoded", extra: "&q=http+request", want: []string{"http", "request"}},
		{name: "search alias", extra: "&search=http%20request", want: []string{"http", "request"}},
		{name: "agree", extra: "&q=http&search=http", want: []string{"http"}},
		{name: "q empty alias set", extra: "&q=&search=http", wantErr: "q and search disagree"},
		{name: "disagree", extra: "&q=http&search=rpc", wantErr: "q and search disagree"},
		{name: "invalid token", extra: "&q=http%20bad%24", wantErr: "invalid search"},
		{name: "too many", extra: "&q=a+b+c+d+e+f+g+h+i", wantErr: "too many search words"},
		{name: "too long", extra: "&q=" + strings.Repeat("a", 513), wantErr: "search too long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, err := parse(tc.extra)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(params.Search, tc.want) {
				t.Fatalf("Search = %q, want %q", params.Search, tc.want)
			}
		})
	}
	params, err := parse("&q=request&prefix=http.")
	if err != nil || params.Prefix != "http." || !slices.Equal(params.Search, []string{"request"}) {
		t.Fatalf("q must compose with prefix: %+v, %v", params, err)
	}
	if _, err := parse("&q=request&name=http.server.request"); err != nil {
		t.Fatalf("q must compose with name: %v", err)
	}
	if _, err := parse("&q=request&name=a&prefix=b"); err == nil {
		t.Fatal("name and prefix must stay mutually exclusive")
	}
}

func TestMetricDiscoveryAPISearchEndpoint(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: []ingest.MetricPoint{
		{Name: "http.server.request", ServiceName: "api", Type: "gauge", Timestamp: now},
		{Name: "rpc.server.duration", ServiceName: "api", Type: "gauge", Timestamp: now},
	}}); err != nil {
		t.Fatal(err)
	}
	api := NewAPI(engine, false, testRegistry(t))
	base := "/api/v1/metrics/discover?start=" + url.QueryEscape(now.Add(-time.Second).Format(time.RFC3339)) +
		"&end=" + url.QueryEscape(now.Add(time.Minute).Format(time.RFC3339))
	rec := doQuery(t, api.HandleMetricDiscovery, base+"&q=SERVER%20http")
	var result storage.MetricDiscoveryResult
	mustUnmarshal(t, rec.Body.Bytes(), &result)
	if rec.Code != http.StatusOK || len(result.Metrics) != 1 || result.Metrics[0].Name != "http.server.request" {
		t.Fatalf("search = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doQuery(t, api.HandleMetricDiscovery, base+"&q=bad%24"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid search = %d", rec.Code)
	}
}
