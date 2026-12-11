package storage

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestHistogramOperationsMergePopulations(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	start := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	at := func(second int) time.Time { return start.Add(time.Duration(second) * time.Second) }
	one, ninety := 10.0, 600.0
	metrics := []ingest.MetricPoint{
		histogramPoint("latency.merge", "a", "histogram", "DELTA", at(1), nil, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 1, Sum: &one, Min: floatPtr(0), Max: floatPtr(100),
				ExplicitBounds: []float64{100}, BucketCounts: []uint64{1, 0}}),
		histogramPoint("latency.merge", "b", "histogram", "DELTA", at(1), nil, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 9, Sum: &ninety, Min: floatPtr(100), Max: floatPtr(200),
				ExplicitBounds: []float64{100}, BucketCounts: []uint64{0, 9}}),
	}
	if err := engine.InsertMetrics(t.Context(), metrics); err != nil {
		t.Fatal(err)
	}

	plan := histogramPlan(t, start, "latency.merge", "weighted_mean", "histogram", "DELTA", "timeseries")
	result, err := engine.Aggregate(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	series := result.(aggregate.Timeseries)
	if series.Unit != "ms" {
		t.Fatalf("weighted mean unit = %q, want ms", series.Unit)
	}
	if got := series.Series[0].Values[1]; got == nil || math.Abs(*got-61) > 1e-12 {
		t.Fatalf("weighted mean = %v, want 61", got)
	}

	plan = histogramPlan(t, start, "latency.merge", "histogram_p95", "histogram", "DELTA", "single")
	result, err = engine.Aggregate(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	single := result.(aggregate.Single)
	if single.Unit != "ms" {
		t.Fatalf("p95 unit = %q, want ms", single.Unit)
	}
	want := 100.0 + (8.5/9.0)*100.0
	if single.Value == nil || math.Abs(*single.Value-want) > 1e-12 {
		t.Fatalf("p95 = %v, want %.12f", single.Value, want)
	}
}

func TestHistogramCumulativeIntervalEquivalenceAndGaps(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	start := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	at := func(second int) time.Time { return start.Add(time.Duration(second) * time.Second) }
	sum5, sum20 := 5.0, 20.0
	zero, five := 0.0, 5.0
	two := 2.0
	metrics := []ingest.MetricPoint{
		// Deliberately insert the newest cumulative point first and duplicate
		// an older timestamp with a smaller scalar value. The larger sample
		// must win independently of arrival order.
		histogramPoint("latency.cumulative", "a", "histogram", "CUMULATIVE", at(3), &start, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 7, Sum: &sum20, Min: &zero, Max: floatPtr(10), ExplicitBounds: []float64{2, 5, 8}, BucketCounts: []uint64{1, 2, 1, 3}}),
		histogramPoint("latency.delta", "a", "histogram", "DELTA", at(1), nil, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 5, Sum: &sum5, Min: &zero, Max: &five, ExplicitBounds: []float64{5}, BucketCounts: []uint64{5, 0}}),
		histogramPoint("latency.cumulative", "a", "histogram", "CUMULATIVE", at(0), &start, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 0, Sum: &zero, ExplicitBounds: []float64{5}, BucketCounts: []uint64{0, 0}}),
		histogramPoint("latency.cumulative", "a", "histogram", "CUMULATIVE", at(1), &start, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 5, Sum: &sum5, Min: &zero, Max: &five, ExplicitBounds: []float64{5}, BucketCounts: []uint64{5, 0}}),
		histogramPoint("latency.cumulative", "a", "histogram", "CUMULATIVE", at(1), &start, ingest.HistogramKindOTLPExplicit,
			ingest.HistogramData{Count: 4, Sum: &two, Min: &zero, Max: &five, ExplicitBounds: []float64{5}, BucketCounts: []uint64{4, 0}}),
	}
	if err := engine.InsertMetrics(t.Context(), metrics); err != nil {
		t.Fatal(err)
	}

	for _, metric := range []struct {
		name, temporality string
	}{
		{"latency.delta", "DELTA"},
		{"latency.cumulative", "CUMULATIVE"},
	} {
		result, err := engine.Aggregate(t.Context(), histogramPlan(
			t, start, metric.name, "observation_count", "histogram", metric.temporality, "timeseries",
		))
		if err != nil {
			t.Fatal(err)
		}
		series := result.(aggregate.Timeseries)
		if series.Unit != "count" {
			t.Fatalf("observation_count unit = %q, want count", series.Unit)
		}
		if len(series.Timestamps) == 0 {
			t.Fatal("measured series lost its time axis")
		}
		if got := series.Series[0].Values[1]; got == nil || *got != 5 {
			t.Fatalf("%s interval count = %v, want 5", metric.name, got)
		}
		result, err = engine.Aggregate(t.Context(), histogramPlan(
			t, start, metric.name, "weighted_mean", "histogram", metric.temporality, "timeseries",
		))
		if err != nil {
			t.Fatal(err)
		}
		mean := result.(aggregate.Timeseries)
		if got := mean.Series[0].Values[1]; got == nil || *got != 1 {
			t.Fatalf("%s interval mean = %v, want 1", metric.name, got)
		}
	}

	result, err := engine.Aggregate(t.Context(), histogramPlan(
		t, start, "latency.cumulative", "observation_count", "histogram", "CUMULATIVE", "timeseries",
	))
	if err != nil {
		t.Fatal(err)
	}
	series := result.(aggregate.Timeseries)
	values := series.Series[0].Values
	if values[0] == nil || *values[0] != 0 || values[2] != nil || values[3] == nil || *values[3] != 2 {
		t.Fatalf("zero/reset/gap series = %v", values)
	}

	result, err = engine.Aggregate(t.Context(), histogramPlan(
		t, start, "latency.cumulative", "histogram_p95", "histogram", "CUMULATIVE", "timeseries",
	))
	if err != nil {
		t.Fatal(err)
	}
	series = result.(aggregate.Timeseries)
	if series.Series[0].Values[3] == nil {
		t.Fatal("layout change did not produce an estimated percentile")
	}
}

func TestHistogramSummaryAndNoBinsDoNotFabricatePercentiles(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	start := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	sum := 10.0
	metrics := []ingest.MetricPoint{
		{
			Name: "latency.summary", ServiceName: "a", Type: "summary", Unit: "ms",
			Timestamp: start.Add(time.Second), Value: 5,
			Attributes: map[string]string{
				"summary.count": "2", "summary.sum": "10", "summary.quantile.0.95": "9",
			},
		},
		histogramPoint("latency.totals", "a", "histogram", "DELTA", start.Add(time.Second), nil, ingest.HistogramKindLegacyTotals,
			ingest.HistogramData{Count: 2, Sum: &sum}),
	}
	if err := engine.InsertMetrics(t.Context(), metrics); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, metricType string
		temporality      string
	}{
		{"latency.summary", "summary", ""},
		{"latency.totals", "histogram", "DELTA"},
	} {
		result, err := engine.Aggregate(t.Context(), histogramPlan(
			t, start, tc.name, "histogram_p95", tc.metricType, tc.temporality, "timeseries",
		))
		if err != nil {
			t.Fatal(err)
		}
		series := result.(aggregate.Timeseries)
		if len(series.Notices) == 0 || series.Series[0].Values[1] != nil {
			t.Fatalf("%s percentile should be unavailable with a notice: %+v", tc.name, series)
		}
	}

	withoutSum, err := aggregateHistogramFixtureMissingSum(engine, t, start)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Aggregate(t.Context(), histogramPlan(
		t, start, withoutSum, "weighted_mean", "histogram", "DELTA", "single",
	))
	if err != nil {
		t.Fatal(err)
	}
	mean := result.(aggregate.Single)
	if mean.Value != nil || len(mean.Notices) == 0 {
		t.Fatalf("missing sum should not fall back to scalar values: %+v", mean)
	}
}

func TestHistogramRepresentationFixtures(t *testing.T) {
	tests := []struct {
		name string
		hist ingest.HistogramData
		want float64
	}{
		{
			"explicit",
			ingest.HistogramData{Kind: ingest.HistogramKindOTLPExplicit, Count: 20, Min: floatPtr(0), Max: floatPtr(100),
				ExplicitBounds: []float64{90}, BucketCounts: []uint64{10, 10}},
			99,
		},
		{
			"exponential",
			ingest.HistogramData{Kind: ingest.HistogramKindOTLPExponential, Count: 1, Scale: 0,
				Min: floatPtr(1), Max: floatPtr(2), Positive: &ingest.ExponentialBuckets{BucketCounts: []uint64{1}}},
			math.Sqrt2,
		},
		{
			"raw",
			ingest.HistogramData{Kind: ingest.HistogramKindRawBounded, Count: 1,
				BucketKeys: []int32{256}, BucketCounts: []uint64{1}, BucketMapping: "duckparq.signed-log1.02-clamped-v1"},
			math.Sqrt(1.02),
		},
		{
			"ddsketch",
			ingest.HistogramData{Kind: ingest.HistogramKindDatadogDDSketch, Count: 1,
				Min: floatPtr(1), Max: floatPtr(2), BucketKeys: []int32{0}, BucketCounts: []uint64{1}, BucketMapping: "datadog.ddsketch"},
			math.Sqrt(math.Exp(ddSketchLogGamma)),
		},
		{
			"gk",
			ingest.HistogramData{Kind: ingest.HistogramKindDatadogGKArray, Count: 3,
				BucketValues: []float64{7}, BucketCounts: []uint64{3}, BucketDeltas: []uint32{0}, BucketMapping: "datadog.gkarray"},
			7,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			population := populationFromHistogram(&tc.hist)
			got, ok := estimateHistogramQuantile(population.bins, 0.95)
			if !ok || math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("p95 = %g, %v; want %g (%+v)", got, ok, tc.want, population.bins)
			}
		})
	}
}

func histogramPoint(name, service, metricType, temporality string, timestamp time.Time, start *time.Time, kind ingest.HistogramKind, hist ingest.HistogramData) ingest.MetricPoint {
	hist.Kind = kind
	value := 0.0
	if hist.Sum != nil && hist.Count > 0 {
		value = *hist.Sum / float64(hist.Count)
	}
	return ingest.MetricPoint{
		Name: name, ServiceName: service, Type: metricType, Unit: "ms",
		Timestamp: timestamp, StartTime: start, AggregationTemporality: temporality,
		Value: value, Histogram: &hist,
	}
}

func histogramPlan(t *testing.T, start time.Time, name, operation, metricType, temporality, shape string) aggregate.Plan {
	t.Helper()
	spec := aggregate.Spec{
		Signal: "metrics", Name: name, Operation: operation, MetricType: metricType,
		AggregationTemporality: temporality, Unit: stringPtr("ms"), Shape: shape,
		Range: json.RawMessage(`{"start":"` + start.Format(time.RFC3339) + `","end":"` + start.Add(10*time.Second).Format(time.RFC3339) + `"}`),
	}
	plan, err := spec.Plan(start)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func floatPtr(value float64) *float64 { return &value }
func stringPtr(value string) *string  { return &value }

func aggregateHistogramFixtureMissingSum(engine *DuckLakeEngine, t *testing.T, start time.Time) (string, error) {
	t.Helper()
	name := "latency.missing-sum"
	hist := ingest.HistogramData{Kind: ingest.HistogramKindOTLPExplicit, Count: 2,
		Min: floatPtr(4), Max: floatPtr(8), ExplicitBounds: []float64{6}, BucketCounts: []uint64{1, 1}}
	point := histogramPoint(name, "a", "histogram", "DELTA", start.Add(time.Second), nil, ingest.HistogramKindOTLPExplicit, hist)
	point.Value = 999
	return name, engine.InsertMetrics(t.Context(), []ingest.MetricPoint{point})
}
