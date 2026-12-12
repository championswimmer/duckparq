package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestWidgetQueryLimits(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:", MaxConcurrentReads: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	now := time.Now().UTC().Truncate(time.Second)
	plan, err := (aggregate.Spec{Signal: "logs", Agg: "count", Range: []byte(`"1h"`)}).Plan(now)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the production limit against real rows without allocating a
	// large Go slice or depending on wall-clock query performance.
	_, err = engine.db.ExecContext(t.Context(), `INSERT INTO lake.logs
		(timestamp, service_name, severity, body, trace_id, span_id, attributes)
		SELECT ?, 'api', 'INFO', 'hello', '', '', '{}' FROM range(?)`, now.Add(-time.Minute), maxQueryRows+1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Aggregate(t.Context(), plan); !errors.Is(err, ErrQueryRowLimit) {
		t.Fatalf("row limit: %v", err)
	}
	if _, err := engine.QuerySuggestions(t.Context(), "logs", "", false, nil, plan.Start, plan.End); !errors.Is(err, ErrQueryRowLimit) {
		t.Fatalf("suggestions row limit: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	release, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, err = engine.Aggregate(ctx, plan)
	release()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued widget deadline: %v", err)
	}
	plan.Name = "absent"
	if _, err := engine.Aggregate(t.Context(), plan); err != nil {
		t.Fatalf("next query: %v", err)
	}
}

func TestMetricExplorerOperations(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	start := time.Date(2026, 7, 8, 9, 0, 0, 0, time.UTC)
	at := func(sec float64) time.Time {
		return start.Add(time.Duration(sec * float64(time.Second)))
	}
	processStart := at(-100)
	restarted := at(4)
	zeroStart := start
	metrics := []ingest.MetricPoint{
		// Intentionally out of timestamp order. Stream boundaries, duplicate
		// timestamps and an unavailable predecessor exercise the counter rules.
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &restarted, Timestamp: at(6), Value: 7},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &processStart, Timestamp: at(-1), Value: 100},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &processStart, Timestamp: at(2), Value: 115},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &restarted, Timestamp: at(4), Value: 2},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &restarted, Timestamp: at(8), Value: 8},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "old"}, StartTime: &restarted, Timestamp: at(8), Value: 9},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "new-zero"}, StartTime: &zeroStart, Timestamp: start, Value: 0},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "new-zero"}, StartTime: &zeroStart, Timestamp: at(5), Value: 7},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "missing"}, Timestamp: at(-20), Value: 40},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "missing"}, Timestamp: at(1), Value: 50},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "CUMULATIVE", IsMonotonic: true, Attributes: map[string]string{"stream": "missing"}, Timestamp: at(3), Value: 60},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Attributes: map[string]string{"stream": "delta"}, Timestamp: at(0), Value: 10},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: true, Attributes: map[string]string{"stream": "delta"}, Timestamp: at(5), Value: 20},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "ms", AggregationTemporality: "DELTA", IsMonotonic: true, Attributes: map[string]string{"stream": "delta"}, Timestamp: at(1), Value: 999},
		{Name: "counter", ServiceName: "api", Type: "sum", Unit: "request", AggregationTemporality: "DELTA", IsMonotonic: false, Attributes: map[string]string{"stream": "up-down"}, Timestamp: at(2), Value: 1000},
		{Name: "level", ServiceName: "api", Type: "gauge", Unit: "item", Attributes: map[string]string{"stream": "queue"}, Timestamp: at(0.9), Value: 0},
		{Name: "level", ServiceName: "api", Type: "gauge", Unit: "item", Attributes: map[string]string{"stream": "queue"}, Timestamp: at(0.1), Value: 4},
		{Name: "level", ServiceName: "api", Type: "gauge", Unit: "ms", Attributes: map[string]string{"stream": "other-unit"}, Timestamp: at(0.5), Value: 99},
		{Name: "rate", ServiceName: "api", Type: "gauge", Unit: "request/s", Attributes: map[string]string{"stream": "agent", "dd.metric_type": "rate"}, Timestamp: at(0.9), Value: 6},
		{Name: "rate", ServiceName: "api", Type: "gauge", Unit: "request/s", Attributes: map[string]string{"stream": "agent", "dd.metric_type": "rate"}, Timestamp: at(0.1), Value: 4},
	}
	if err := engine.InsertMetrics(t.Context(), metrics); err != nil {
		t.Fatal(err)
	}

	plan := func(name, operation, metricType, temporality, unit, shape string) aggregate.Plan {
		spec := aggregate.Spec{
			Signal: "metrics", Name: name, Operation: operation, MetricType: metricType,
			AggregationTemporality: temporality, Unit: &unit, Shape: shape,
			Range: json.RawMessage(`{"start":"2026-07-08T09:00:00Z","end":"2026-07-08T09:00:10Z"}`),
		}
		p, err := spec.Plan(start)
		if err != nil {
			t.Fatalf("Plan(%s): %v", operation, err)
		}
		return p
	}
	requireSeriesValue := func(t *testing.T, p aggregate.Plan, wantUnit string, index int, want *float64) {
		t.Helper()
		result, err := engine.Aggregate(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		series := result.(aggregate.Timeseries)
		if len(series.Series) != 1 {
			t.Fatalf("series count = %d, want 1: %+v", len(series.Series), series)
		}
		if series.Unit != wantUnit {
			t.Fatalf("unit = %q, want %q", series.Unit, wantUnit)
		}
		got := series.Series[0].Values[index]
		if want == nil {
			if got != nil {
				t.Fatalf("value[%d] = %v, want gap", index, *got)
			}
		} else if got == nil || *got != *want {
			t.Fatalf("value[%d] = %v, want %v", index, got, *want)
		}
	}
	value := func(v float64) *float64 { return &v }

	cumulative := plan("counter", "cumulative_increase", "cumulative_counter", "", "request", "timeseries")
	result, err := engine.Aggregate(t.Context(), cumulative)
	if err != nil {
		t.Fatal(err)
	}
	series := result.(aggregate.Timeseries)
	if series.Unit != "request" {
		t.Fatalf("cumulative_increase unit = %q, want request", series.Unit)
	}
	wantValues := []*float64{value(0), value(0), value(15), value(10), value(2), value(7), value(5), nil, value(2), nil}
	if len(series.Series) != 1 || !reflect.DeepEqual(series.Series[0].Values, wantValues) {
		t.Fatalf("cumulative increases = %#v, want %#v", series.Series, wantValues)
	}

	delta := plan("counter", "delta_total", "delta_counter", "", "request", "single")
	single, err := engine.Aggregate(t.Context(), delta)
	if err != nil {
		t.Fatal(err)
	}
	if got := single.(aggregate.Single); got.Value == nil || *got.Value != 30 || got.Unit != "request" {
		t.Fatalf("delta total = %+v, want 30", got)
	}
	throughput := plan("counter", "throughput", "delta_counter", "", "request", "single")
	single, err = engine.Aggregate(t.Context(), throughput)
	if err != nil {
		t.Fatal(err)
	}
	if got := single.(aggregate.Single); got.Value == nil || *got.Value != 3 || got.Unit != "request/second" {
		t.Fatalf("counter throughput = %+v, want 3 request/second", got)
	}
	throughput = plan("counter", "throughput", "cumulative_counter", "", "request", "single")
	single, err = engine.Aggregate(t.Context(), throughput)
	if err != nil {
		t.Fatal(err)
	}
	if got := single.(aggregate.Single); got.Value == nil || *got.Value != 5.1 {
		t.Fatalf("cumulative throughput = %g, want 5.1", *got.Value)
	}

	level := plan("level", "gauge_level", "gauge", "", "item", "timeseries")
	requireSeriesValue(t, level, "item", 0, value(0))
	requireSeriesValue(t, level, "item", 1, nil)
	rate := plan("rate", "throughput", "rate", "", "request/s", "timeseries")
	requireSeriesValue(t, rate, "request/s", 0, value(5))
	requireSeriesValue(t, rate, "request/s", 1, nil)
}
