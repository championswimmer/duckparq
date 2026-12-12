package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/DataDog/agent-payload/v5/gogen"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/auth/authtest"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

type metricExplorerE2EPhase struct {
	srv    *httptest.Server
	client *http.Client
	engine *storage.DuckLakeEngine
	store  *auth.SQLiteStore
	buffer *ingest.Buffer
}

func openMetricExplorerE2EPhase(t *testing.T, root, ingestToken string, seedKey bool) *metricExplorerE2EPhase {
	t.Helper()
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(root, "catalog.ducklake"),
		DataPath:    filepath.Join(root, "ducklake_data"),
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	store, err := auth.NewSQLiteStore(filepath.Join(root, "auth.db"))
	if err != nil {
		_ = engine.Close()
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	authSvc := auth.NewService(store, time.Hour)
	if seedKey { // on reopen the key already persists in the auth DB
		authtest.SeedIngestKey(t, store, "e2e-metrics", ingestToken)
	}
	buffer := ingest.NewBuffer(100, time.Hour, engine)
	registry := testRegistry(t, store)
	dashboardStore, err := dashboards.NewStore(store.DB(), registry)
	if err != nil {
		_ = store.Close()
		_ = engine.Close()
		t.Fatalf("NewStore: %v", err)
	}
	api := query.NewAPI(engine, false, registry)
	api.SetIngestStats(buffer)
	handler := NewHandlerWithOptions(
		ingest.NewOTLPHandler(buffer),
		api,
		auth.NewHandler(authSvc),
		Options{
			Datadog:    ingest.NewDatadogHandler(buffer),
			Dashboards: dashboardStore,
		},
	)
	srv := httptest.NewServer(handler)
	return &metricExplorerE2EPhase{
		srv: srv, client: srv.Client(), engine: engine, store: store, buffer: buffer,
	}
}

func (p *metricExplorerE2EPhase) close() error {
	p.srv.Close()
	return errorsJoin(p.store.Close(), p.engine.Close())
}

func errorsJoin(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *metricExplorerE2EPhase) request(
	t *testing.T,
	method, path string,
	body []byte,
	headers map[string]string,
	cookies ...*http.Cookie,
) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, path, err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll %s %s: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

func setupMetricExplorerAdmin(t *testing.T, phase *metricExplorerE2EPhase, password string) []*http.Cookie {
	t.Helper()
	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, phase.srv.URL+"/api/v1/auth/setup",
		bytes.NewBufferString(fmt.Sprintf(`{"password":%q}`, password)),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := phase.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("setup = %d: %s", resp.StatusCode, body)
	}
	return resp.Cookies()
}

func loginMetricExplorerAdmin(t *testing.T, phase *metricExplorerE2EPhase, password string) []*http.Cookie {
	t.Helper()
	req, err := http.NewRequestWithContext(
		t.Context(), http.MethodPost, phase.srv.URL+"/api/v1/auth/login",
		bytes.NewBufferString(fmt.Sprintf(`{"password":%q}`, password)),
	)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := phase.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("login = %d: %s", resp.StatusCode, body)
	}
	return resp.Cookies()
}

func TestE2EMetricExplorerOTLPDatadogDiscoveryChartsAndReopen(t *testing.T) {
	root := t.TempDir()
	const ingestToken = "metric-explorer-e2e-token"
	const adminPassword = "metric-explorer-e2e-password"
	start := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	end := start.Add(40 * time.Second)

	phase := openMetricExplorerE2EPhase(t, root, ingestToken, true)
	defer func() {
		if phase != nil {
			_ = phase.close()
		}
	}()
	adminCookies := setupMetricExplorerAdmin(t, phase, adminPassword)

	otlpPayload := &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
				kvStr("service.name", "explorer-otlp"),
			}},
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Scope: &commonpb.InstrumentationScope{Name: "metric-e2e"},
				Metrics: []*metricspb.Metric{
					{
						Name: "explorer.otlp.level", Unit: "item",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: uint64(start.UnixNano()),
								Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 37},
							}},
						}},
					},
					{
						Name: "http.server.request", Unit: "item",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: uint64(start.UnixNano()),
								Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 1},
							}},
						}},
					},
					{
						Name: "http.client.request.duration", Unit: "item",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: uint64(start.UnixNano()),
								Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 1},
							}},
						}},
					},
					{
						Name: "rpc.server.duration", Unit: "item",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: uint64(start.UnixNano()),
								Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 1},
							}},
						}},
					},
					{
						Name: "explorer.otlp.requests", Unit: "request",
						Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
							IsMonotonic:            true,
							DataPoints: []*metricspb.NumberDataPoint{
								{
									StartTimeUnixNano: uint64(start.UnixNano()),
									TimeUnixNano:      uint64(start.UnixNano()),
									Value:             &metricspb.NumberDataPoint_AsDouble{AsDouble: 10},
								},
								{
									StartTimeUnixNano: uint64(start.UnixNano()),
									TimeUnixNano:      uint64(start.Add(10 * time.Second).UnixNano()),
									Value:             &metricspb.NumberDataPoint_AsDouble{AsDouble: 30},
								},
							},
						}},
					},
					{
						Name: "explorer.otlp.latency", Unit: "ms",
						Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
							DataPoints: []*metricspb.HistogramDataPoint{
								{
									Attributes:     []*commonpb.KeyValue{kvStr("http.route", "/fast")},
									TimeUnixNano:   uint64(start.Add(2 * time.Second).UnixNano()),
									Count:          20,
									Sum:            metricFloat64(600),
									Min:            metricFloat64(10),
									Max:            metricFloat64(50),
									ExplicitBounds: []float64{10, 50},
									BucketCounts:   []uint64{0, 20, 0},
								},
								{
									Attributes:     []*commonpb.KeyValue{kvStr("http.route", "/slow")},
									TimeUnixNano:   uint64(start.Add(12 * time.Second).UnixNano()),
									Count:          20,
									Sum:            metricFloat64(3000),
									Min:            metricFloat64(100),
									Max:            metricFloat64(200),
									ExplicitBounds: []float64{10, 50},
									BucketCounts:   []uint64{0, 0, 20},
								},
							},
						}},
					},
				},
			}},
		}},
	}
	otlpBody, err := proto.Marshal(otlpPayload)
	if err != nil {
		t.Fatal(err)
	}
	status, body := phase.request(t, http.MethodPost, "/v1/metrics", gzipBytes(t, otlpBody), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "gzip",
		"Authorization":    "Bearer " + ingestToken,
	})
	if status != http.StatusOK {
		t.Fatalf("OTLP ingest = %d: %s", status, body)
	}

	ddSeries := &gogen.MetricPayload{Series: []*gogen.MetricPayload_MetricSeries{{
		Metric: "explorer.dd.requests",
		Type:   gogen.MetricPayload_COUNT,
		Unit:   "request",
		Tags:   []string{"service:explorer-dd"},
		Points: []*gogen.MetricPayload_MetricPoint{
			{Timestamp: start.Unix(), Value: 4},
			{Timestamp: start.Add(10 * time.Second).Unix(), Value: 6},
		},
	}}}
	ddSeriesBody, err := ddSeries.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	status, body = phase.request(t, http.MethodPost, "/api/v2/series", gzipBytes(t, ddSeriesBody), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "gzip",
		"DD-API-KEY":       ingestToken,
	})
	if status != http.StatusAccepted {
		t.Fatalf("Datadog series ingest = %d: %s", status, body)
	}

	ddSketch := &gogen.SketchPayload{Sketches: []gogen.SketchPayload_Sketch{{
		Metric: "explorer.dd.latency",
		Tags:   []string{"service:explorer-dd", "http.route:/checkout"},
		Dogsketches: []gogen.SketchPayload_Sketch_Dogsketch{{
			Ts:  start.Add(6 * time.Second).Unix(),
			Cnt: 6,
			Min: 40,
			Max: 80,
			Avg: 55,
			Sum: 330,
			K:   []int32{184, 185},
			N:   []uint32{3, 3},
		}},
	}}}
	ddSketchBody, err := ddSketch.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	status, body = phase.request(t, http.MethodPost, "/api/v1/sketches", zstdBytes(t, ddSketchBody), map[string]string{
		"Content-Type":     "application/x-protobuf",
		"Content-Encoding": "zstd",
		"DD-API-KEY":       ingestToken,
	})
	if status != http.StatusAccepted {
		t.Fatalf("Datadog sketch ingest = %d: %s", status, body)
	}

	if err := phase.buffer.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	assertMetricExplorerAPI(t, phase, adminCookies, start, end)
	if err := phase.close(); err != nil {
		t.Fatalf("close first phase: %v", err)
	}
	phase = nil

	phase = openMetricExplorerE2EPhase(t, root, ingestToken, false)
	adminCookies = loginMetricExplorerAdmin(t, phase, adminPassword)
	assertMetricExplorerAPI(t, phase, adminCookies, start, end)
	if err := phase.close(); err != nil {
		t.Fatalf("close reopened phase: %v", err)
	}
	phase = nil
}

func assertMetricExplorerAPI(
	t *testing.T,
	phase *metricExplorerE2EPhase,
	cookies []*http.Cookie,
	start, end time.Time,
) {
	t.Helper()
	path := fmt.Sprintf(
		"/api/v1/metrics/discover?start=%s&end=%s&prefix=explorer.",
		start.Add(-time.Second).Format(time.RFC3339),
		end.Format(time.RFC3339),
	)
	status, raw := phase.request(t, http.MethodGet, path, nil, nil, cookies...)
	if status != http.StatusOK {
		t.Fatalf("discovery = %d: %s", status, raw)
	}
	var discovery storage.MetricDiscoveryResult
	if err := json.Unmarshal(raw, &discovery); err != nil {
		t.Fatal(err)
	}
	if len(discovery.Metrics) != 5 {
		t.Fatalf("discovery count = %d: %+v", len(discovery.Metrics), discovery.Metrics)
	}
	byName := make(map[string]storage.MetricMetadata, len(discovery.Metrics))
	for _, metric := range discovery.Metrics {
		byName[metric.Name] = metric
	}
	assertMetricShape := func(name, kind, unit string, operations []string) {
		t.Helper()
		metric, ok := byName[name]
		if !ok || metric.Kind != kind || metric.Unit != unit {
			t.Fatalf("%s shape = (%v, %v), want kind=%s unit=%s", name, ok, metric, kind, unit)
		}
		if !slices.Equal(metric.ValidOperations, operations) {
			t.Fatalf("%s operations = %v, want %v", name, metric.ValidOperations, operations)
		}
	}
	assertMetricShape("explorer.dd.latency", "histogram", "", []string{
		"observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99",
	})
	assertMetricShape("explorer.dd.requests", "delta_counter", "request", []string{
		"delta_total", "throughput",
	})
	assertMetricShape("explorer.otlp.latency", "histogram", "ms", []string{
		"observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99",
	})
	assertMetricShape("explorer.otlp.level", "gauge", "item", []string{"gauge_level"})
	assertMetricShape("explorer.otlp.requests", "cumulative_counter", "request", []string{
		"cumulative_increase", "throughput",
	})
	latency := byName["explorer.otlp.latency"]
	if !slices.Equal(latency.DimensionValues["http.route"], []string{"/fast", "/slow"}) {
		t.Fatalf("latency routes = %v", latency.DimensionValues["http.route"])
	}

	discoveredNames := func(query string) []string {
		t.Helper()
		status, raw := phase.request(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/metrics/discover?start=%s&end=%s&%s",
			start.Add(-time.Second).Format(time.RFC3339), end.Format(time.RFC3339), query,
		), nil, nil, cookies...)
		if status != http.StatusOK {
			t.Fatalf("discovery %q = %d: %s", query, status, raw)
		}
		var found storage.MetricDiscoveryResult
		if err := json.Unmarshal(raw, &found); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(found.Metrics))
		for _, metric := range found.Metrics {
			names = append(names, metric.Name)
		}
		return names
	}
	httpRequest := []string{"http.client.request.duration", "http.server.request"}
	for _, query := range []string{"q=http%20request", "q=request%20http", "search=HTTP+Req", "q=HTTP%20request&prefix=http."} {
		if got := discoveredNames(query); !slices.Equal(got, httpRequest) {
			t.Fatalf("%s names = %v, want %v", query, got, httpRequest)
		}
	}
	if got := discoveredNames("q=HTTP"); !slices.Equal(got, httpRequest) {
		t.Fatalf("q=HTTP names = %v, want %v", got, httpRequest)
	}
	if got := discoveredNames("q=server%20duration"); !slices.Equal(got, []string{"rpc.server.duration"}) {
		t.Fatalf("q=server duration names = %v", got)
	}
	if got := discoveredNames("q=http.request"); len(got) != 0 {
		t.Fatalf("q=http.request names = %v, want none (literal substring)", got)
	}
	if status, _ := phase.request(t, http.MethodGet, fmt.Sprintf(
		"/api/v1/metrics/discover?start=%s&end=%s&q=100%%25",
		start.Add(-time.Second).Format(time.RFC3339), end.Format(time.RFC3339),
	), nil, nil, cookies...); status != http.StatusBadRequest {
		t.Fatalf("invalid search status = %d, want 400", status)
	}

	gauge := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.otlp.level", Operation: "gauge_level",
		MetricType: "gauge", Unit: metricString("item"), Shape: "timeseries",
		Range: explicitMetricRange(t, start, end),
	})
	assertMetricValue(t, gauge, "explorer.otlp.level", 0, 37)
	assertMetricMissing(t, gauge, "explorer.otlp.level", 1)

	counter := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.otlp.requests", Operation: "throughput",
		MetricType: "cumulative_counter", Unit: metricString("request"),
		AggregationTemporality: "CUMULATIVE", Monotonic: metricBool(true), Shape: "timeseries",
		Range: explicitMetricRange(t, start, end),
	})
	assertMetricValue(t, counter, "explorer.otlp.requests", 0, 10)
	assertMetricValue(t, counter, "explorer.otlp.requests", 10, 20)

	ddCounter := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.dd.requests", Operation: "throughput",
		MetricType: "delta_counter", Unit: metricString("request"),
		AggregationTemporality: "DELTA", Monotonic: metricBool(true), Shape: "timeseries",
		Range: explicitMetricRange(t, start, end),
	})
	assertMetricValue(t, ddCounter, "explorer.dd.requests", 0, 4)
	assertMetricValue(t, ddCounter, "explorer.dd.requests", 10, 6)

	counts := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.otlp.latency", Operation: "observation_count",
		MetricType: "histogram", Unit: metricString("ms"),
		AggregationTemporality: "DELTA", GroupBy: "http.route", Shape: "timeseries",
		Range: explicitMetricRange(t, start, end),
	})
	assertMetricValue(t, counts, "/fast", 2, 20)
	assertMetricValue(t, counts, "/slow", 12, 20)
	assertMetricMissing(t, counts, "/fast", 3)
	assertMetricMissing(t, counts, "/slow", 3)

	p95 := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.otlp.latency", Operation: "histogram_p95",
		MetricType: "histogram", Unit: metricString("ms"),
		AggregationTemporality: "DELTA", GroupBy: "http.route", Shape: "timeseries",
		Range: explicitMetricRange(t, start, end),
	})
	assertMetricValueNear(t, p95, "/fast", 2, 48, 0.01)
	assertMetricValueNear(t, p95, "/slow", 12, 192.5, 0.01)
	assertMetricMissing(t, p95, "/fast", 13)

	ddCount := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.dd.latency", Operation: "observation_count",
		MetricType: "histogram", Unit: metricString(""), AggregationTemporality: "DELTA",
		GroupBy: "http.route", Shape: "timeseries", Range: explicitMetricRange(t, start, end),
	})
	assertMetricValue(t, ddCount, "/checkout", 6, 6)

	unmatched := queryMetricTimeseries(t, phase, cookies, aggregate.Spec{
		Signal: "metrics", Name: "explorer.otlp.level", Operation: "gauge_level",
		MetricType: "gauge", Unit: metricString("item"), Service: "no-such-service",
		Shape: "timeseries", Range: explicitMetricRange(t, start, end),
	})
	if len(unmatched.Series) != 0 || len(unmatched.Timestamps) != 0 {
		t.Fatalf("unmatched service = %+v, want empty series and timestamps", unmatched)
	}
}

func queryMetricTimeseries(
	t *testing.T,
	phase *metricExplorerE2EPhase,
	cookies []*http.Cookie,
	spec aggregate.Spec,
) aggregate.Timeseries {
	t.Helper()
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := phase.request(t, http.MethodPost, "/api/v1/query", body, map[string]string{
		"Content-Type": "application/json",
	}, cookies...)
	if status != http.StatusOK {
		t.Fatalf("metric query %s = %d: %s", spec.Name, status, raw)
	}
	var result aggregate.Timeseries
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func assertMetricValue(t *testing.T, result aggregate.Timeseries, series string, index int, want float64) {
	t.Helper()
	assertMetricValueNear(t, result, series, index, want, 1e-9)
}

func assertMetricValueNear(
	t *testing.T,
	result aggregate.Timeseries,
	series string,
	index int,
	want, tolerance float64,
) {
	t.Helper()
	for _, item := range result.Series {
		if item.Name != series {
			continue
		}
		if index >= len(item.Values) || item.Values[index] == nil {
			t.Fatalf("%s[%d] missing in %+v", series, index, result)
		}
		if got := *item.Values[index]; math.Abs(got-want) > tolerance {
			t.Fatalf("%s[%d] = %g, want %g ± %g", series, index, got, want, tolerance)
		}
		return
	}
	t.Fatalf("series %q missing in %+v", series, result)
}

func assertMetricMissing(t *testing.T, result aggregate.Timeseries, series string, index int) {
	t.Helper()
	for _, item := range result.Series {
		if item.Name == series {
			if index >= len(item.Values) {
				t.Fatalf("%s[%d] is outside series length %d, want null", series, index, len(item.Values))
			}
			if item.Values[index] != nil {
				t.Fatalf("%s[%d] = %v, want null", series, index, *item.Values[index])
			}
			return
		}
	}
	t.Fatalf("series %q missing in %+v", series, result)
}

func metricFloat64(value float64) *float64 { return &value }
func metricString(value string) *string    { return &value }
func metricBool(value bool) *bool          { return &value }

func explicitMetricRange(t *testing.T, start, end time.Time) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"start": start.Format(time.RFC3339),
		"end":   end.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
