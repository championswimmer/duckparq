package aggregate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestResultUnit(t *testing.T) {
	str := func(s string) *string { return &s }
	now := time.Date(2026, 7, 8, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		spec Spec
		want string
	}{
		{"gauge_level", Spec{Signal: "metrics", Name: "m", Operation: "gauge_level", MetricType: "gauge", Unit: str("By")}, "By"},
		{"delta_total", Spec{Signal: "metrics", Name: "m", Operation: "delta_total", MetricType: "delta_counter", Unit: str("request")}, "request"},
		{"cumulative_increase", Spec{Signal: "metrics", Name: "m", Operation: "cumulative_increase", MetricType: "cumulative_counter", Unit: str("request")}, "request"},
		{"throughput delta counter", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "delta_counter", Unit: str("request")}, "request/second"},
		{"throughput cumulative counter", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "cumulative_counter", Unit: str("By")}, "By/second"},
		{"throughput raw sum", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "sum", Temporality: "DELTA", Unit: str("By")}, "By/second"},
		{"throughput empty unit", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "delta_counter", Unit: str("")}, "per_second"},
		{"throughput datadog rate retains unit", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "rate", Unit: str("request/s")}, "request/s"},
		{"throughput datadog rate empty unit", Spec{Signal: "metrics", Name: "m", Operation: "throughput", MetricType: "rate", Unit: str("")}, ""},
		{"throughput alias agg", Spec{Signal: "metrics", Name: "m", Agg: "throughput", MetricType: "delta_counter", Unit: str("request")}, "request/second"},
		{"observation_count", Spec{Signal: "metrics", Name: "m", Operation: "observation_count", MetricType: "histogram", Temporality: "DELTA", Unit: str("ms")}, "count"},
		{"weighted_mean", Spec{Signal: "metrics", Name: "m", Operation: "weighted_mean", MetricType: "histogram", Temporality: "DELTA", Unit: str("ms")}, "ms"},
		{"histogram_p95", Spec{Signal: "metrics", Name: "m", Operation: "histogram_p95", MetricType: "histogram", Temporality: "DELTA", Unit: str("ms")}, "ms"},
		{"summary p-less empty unit", Spec{Signal: "metrics", Name: "m", Operation: "weighted_mean", MetricType: "summary", Unit: str("")}, ""},
		{"legacy count spans", Spec{Signal: "spans", Agg: "count"}, "count"},
		{"legacy count logs", Spec{Signal: "logs", Agg: "count"}, "count"},
		{"legacy count metrics", Spec{Signal: "metrics", Name: "m", Agg: "count", Unit: str("By")}, "count"},
		{"legacy rate spans", Spec{Signal: "spans", Agg: "rate"}, "count/second"},
		{"legacy rate logs", Spec{Signal: "logs", Agg: "rate"}, "count/second"},
		{"legacy rate metrics with unit", Spec{Signal: "metrics", Name: "m", Agg: "rate", Unit: str("By")}, "By/second"},
		{"legacy rate metrics without unit", Spec{Signal: "metrics", Name: "m", Agg: "rate"}, ""},
		{"legacy rate datadog rate", Spec{Signal: "metrics", Name: "m", Agg: "rate", MetricType: "rate", Unit: str("request/s")}, "request/s"},
		{"spans sum", Spec{Signal: "spans", Agg: "sum", Field: "duration_ms"}, "ms"},
		{"spans avg default field", Spec{Signal: "spans", Agg: "avg"}, "ms"},
		{"spans min", Spec{Signal: "spans", Agg: "min"}, "ms"},
		{"spans max", Spec{Signal: "spans", Agg: "max"}, "ms"},
		{"spans p50", Spec{Signal: "spans", Agg: "p50"}, "ms"},
		{"spans p95", Spec{Signal: "spans", Agg: "p95"}, "ms"},
		{"spans p99", Spec{Signal: "spans", Agg: "p99"}, "ms"},
		{"legacy metric sum with unit", Spec{Signal: "metrics", Name: "m", Agg: "sum", Unit: str("By")}, "By"},
		{"legacy metric avg with metric_unit", Spec{Signal: "metrics", Name: "m", Agg: "avg", MetricUnit: str("s")}, "s"},
		{"legacy metric max without unit", Spec{Signal: "metrics", Name: "m", Agg: "max"}, ""},
		{"legacy metric min empty unit", Spec{Signal: "metrics", Name: "m", Agg: "min", Unit: str("")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.spec.Range = json.RawMessage(`"1h"`)
			p, err := tc.spec.Plan(now)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.ResultUnit(); got != tc.want {
				t.Fatalf("ResultUnit() = %q, want %q", got, tc.want)
			}
			// Every result shape, including an empty one, carries the unit.
			for _, shape := range []string{"timeseries", "top", "single"} {
				p.Shape = shape
				for name, buckets := range map[string][]Bucket{"empty": nil, "populated": {{Name: "g", Index: 0, Value: 1}}} {
					raw, err := json.Marshal(p.Result(buckets, false))
					if err != nil {
						t.Fatal(err)
					}
					var out map[string]any
					if err := json.Unmarshal(raw, &out); err != nil {
						t.Fatal(err)
					}
					unit, present := out["unit"]
					if tc.want == "" && present {
						t.Fatalf("%s/%s: unit %v present, want omitted: %s", shape, name, unit, raw)
					}
					if tc.want != "" && unit != tc.want {
						t.Fatalf("%s/%s: unit = %v, want %q: %s", shape, name, unit, tc.want, raw)
					}
				}
			}
		})
	}
}

func TestResultUnitSurvivesNotices(t *testing.T) {
	unit := "ms"
	p := Plan{Spec: Spec{Signal: "metrics", Operation: "histogram_p95", Unit: &unit, Shape: "single"}}
	raw, err := json.Marshal(WithNotices(p.Result(nil, false), []string{"n"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"unit":"ms"`) || !strings.Contains(string(raw), `"notices":["n"]`) {
		t.Fatalf("unit lost: %s", raw)
	}
}
