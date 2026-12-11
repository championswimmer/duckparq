package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestMetricDiscoverySeparatesShapesAndDerivesOperations(t *testing.T) {
	engine := NewMemoryStubEngine()
	now := time.Now().UTC().Truncate(time.Second)
	sum := 12.5
	points := []ingest.MetricPoint{
		{Name: "latency", ServiceName: "api", Type: "gauge", Unit: "ms", Timestamp: now, Attributes: map[string]string{"host": "b"}},
		{Name: "latency", ServiceName: "worker", Type: "gauge", Unit: "s", Timestamp: now.Add(time.Minute), Attributes: map[string]string{"host": "a"}},
		{Name: "latency", ServiceName: "api", Type: "gauge", Unit: "ms", Timestamp: now.Add(time.Minute), Attributes: map[string]string{"host": "a", "histogram.sum": "generated"}},
		{Name: "requests", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now},
		{Name: "requests", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Timestamp: now},
		{Name: "requests.rate", ServiceName: "api", Type: "gauge", Unit: "request/s", Timestamp: now, Attributes: map[string]string{"dd.metric_type": "rate"}},
		{
			Name: "duration", ServiceName: "api", Type: "histogram", Unit: "ms",
			AggregationTemporality: "DELTA", Timestamp: now,
			Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindOTLPExplicit, Count: 3, Sum: &sum,
				ExplicitBounds: []float64{10}, BucketCounts: []uint64{1, 2},
			},
		},
		{
			Name: "legacy.summary", ServiceName: "api", Type: "summary", Unit: "ms",
			Timestamp: now, Histogram: &ingest.HistogramData{
				Kind: ingest.HistogramKindOTLPSummary, Count: 3, Sum: &sum,
			},
		},
	}
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: points}); err != nil {
		t.Fatal(err)
	}

	result, err := engine.DiscoverMetrics(t.Context(), MetricDiscoveryParams{Start: now.Add(-time.Second), End: now.Add(2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	byShape := map[string]MetricMetadata{}
	for _, metric := range result.Metrics {
		key := fmt.Sprintf("%s/%s/%s/%s/%t", metric.Name, metric.Type, metric.Unit, metric.Temporality, metric.Monotonic)
		byShape[key] = metric
	}
	if len(byShape) != 7 {
		t.Fatalf("metadata shapes = %d: %+v", len(byShape), result.Metrics)
	}
	msGauge := byShape["latency/gauge/ms//false"]
	if !slices.Equal(msGauge.ValidOperations, []string{"gauge_level"}) {
		t.Fatalf("gauge operations = %q", msGauge.ValidOperations)
	}
	if !slices.Equal(msGauge.Services, []string{"api"}) ||
		!slices.Equal(msGauge.DimensionKeys, []string{"host"}) ||
		!slices.Equal(msGauge.DimensionValues["host"], []string{"a", "b"}) {
		t.Fatalf("gauge metadata = %+v", msGauge)
	}
	if _, found := msGauge.DimensionValues["histogram.sum"]; found {
		t.Fatal("generated histogram attribute was exposed as a dimension")
	}
	if got := byShape["requests/sum/request/DELTA/true"].ValidOperations; !slices.Equal(got, []string{"delta_total", "throughput"}) {
		t.Fatalf("delta operations = %q", got)
	}
	if got := byShape["requests/sum/request/CUMULATIVE/true"].ValidOperations; !slices.Equal(got, []string{"cumulative_increase", "throughput"}) {
		t.Fatalf("cumulative operations = %q", got)
	}
	if got := byShape["requests.rate/gauge/request/s//false"].ValidOperations; !slices.Equal(got, []string{"throughput"}) {
		t.Fatalf("rate operations = %q", got)
	}
	if got := byShape["duration/histogram/ms/DELTA/false"].ValidOperations; !slices.Equal(got, []string{"observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99"}) {
		t.Fatalf("histogram operations = %q", got)
	}
	if got := byShape["legacy.summary/summary/ms//false"].ValidOperations; !slices.Equal(got, []string{"observation_count", "weighted_mean"}) {
		t.Fatalf("summary operations = %q", got)
	}
}

func TestMetricDiscoveryPaginationAndHighCardinality(t *testing.T) {
	engine := NewMemoryStubEngine()
	now := time.Now().UTC().Truncate(time.Second)
	points := make([]ingest.MetricPoint, 0, 205)
	for i := 0; i < 205; i++ {
		attrs := map[string]string{}
		for value := 0; value < 50; value++ {
			attrs[fmt.Sprintf("key-%02d", value)] = fmt.Sprintf("value-%02d", value)
		}
		points = append(points, ingest.MetricPoint{
			Name: fmt.Sprintf("metric.%03d", i), ServiceName: "api", Type: "gauge",
			Timestamp: now, Attributes: attrs,
		})
	}
	// One shape with a value cardinality above the response bound.
	for value := 0; value < 50; value++ {
		points = append(points, ingest.MetricPoint{
			Name: "metric.000", ServiceName: "api", Type: "gauge", Timestamp: now,
			Attributes: map[string]string{"cardinality": fmt.Sprintf("v-%02d", value)},
		})
	}
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: points}); err != nil {
		t.Fatal(err)
	}
	params := MetricDiscoveryParams{Start: now.Add(-time.Second), End: now.Add(time.Second)}
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	for {
		params.Cursor = cursor
		result, err := engine.DiscoverMetrics(t.Context(), params)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, metric := range result.Metrics {
			if seen[metric.Name] {
				t.Fatalf("duplicate metric %q across pages", metric.Name)
			}
			seen[metric.Name] = true
			if metric.Name == "metric.000" {
				if len(metric.DimensionKeys) > maxMetricDimensionKeys ||
					len(metric.DimensionValues["cardinality"]) > maxMetricDimensionValues ||
					!metric.Truncated || !metric.DimensionsTruncated {
					t.Fatalf("cardinality was not bounded: %+v", metric)
				}
			}
		}
		cursor = result.NextCursor
		if cursor == "" {
			break
		}
	}
	if pages != 3 || len(seen) != 205 {
		t.Fatalf("pages=%d metrics=%d", pages, len(seen))
	}
}

func TestMetricDiscoveryCancellationAndRowLimit(t *testing.T) {
	engine := NewMemoryStubEngine()
	now := time.Now().UTC()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := engine.DiscoverMetrics(ctx, MetricDiscoveryParams{Start: now.Add(-time.Second), End: now.Add(time.Second)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled discovery error = %v", err)
	}

	points := make([]ingest.MetricPoint, maxQueryRows+1)
	for i := range points {
		points[i] = ingest.MetricPoint{Name: "large", ServiceName: "api", Type: "gauge", Timestamp: now}
	}
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: points}); err != nil {
		t.Fatal(err)
	}
	_, err = engine.DiscoverMetrics(t.Context(), MetricDiscoveryParams{Start: now.Add(-time.Second), End: now.Add(time.Second)})
	if !errors.Is(err, ErrQueryRowLimit) {
		t.Fatalf("row-limited discovery error = %v", err)
	}
}

func TestDuckLakeMetricDiscoveryAppliesBoundedSelectors(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(dir, "catalog.ducklake"),
		DataPath:    filepath.Join(dir, "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	points := []ingest.MetricPoint{
		{Name: "http.requests", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now},
		{Name: "http.requests", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Timestamp: now},
		{Name: "http.requests.bytes", ServiceName: "api", Type: "sum", Unit: "byte", AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now.Add(time.Minute)},
		{Name: "http.requests", ServiceName: "worker", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now},
		{Name: "http.requests", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Timestamp: now.Add(2 * time.Hour)},
	}
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Metrics: points}); err != nil {
		t.Fatal(err)
	}
	unit := "request"
	monotonic := true
	result, err := engine.DiscoverMetrics(t.Context(), MetricDiscoveryParams{
		Prefix:                 "http.requests",
		Service:                "api",
		MetricType:             "delta_counter",
		Unit:                   &unit,
		AggregationTemporality: "DELTA",
		Monotonic:              &monotonic,
		Start:                  now.Add(-time.Second),
		End:                    now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Metrics) != 1 || result.Metrics[0].Name != "http.requests" ||
		!slices.Equal(result.Metrics[0].Services, []string{"api"}) {
		t.Fatalf("DuckLake discovery = %+v", result)
	}
}
