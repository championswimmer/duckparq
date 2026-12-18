package aggregate

import (
	"encoding/json"
	"maps"
	"reflect"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestParseAndFormatQueryRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  Spec
		canon string
	}{
		{
			name:  "simple metric default agg",
			input: "system.cpu.utilization",
			want:  Spec{Signal: "metrics", Name: "system.cpu.utilization", Agg: "avg"},
			canon: "system.cpu.utilization | avg",
		},
		{
			name:  "metric with tag filter and split by tag",
			input: `http.requests{tag:env=prod, service=checkout, http.method="POST"} | rate by tag:region`,
			want: Spec{
				Signal:  "metrics",
				Name:    "http.requests",
				Service: "checkout",
				Tags:    map[string]string{"env": "prod"},
				Filters: []Filter{{Key: "http.method", Eq: strPtr("POST")}},
				Agg:     "rate",
				GroupBy: "tag:region",
			},
			canon: "http.requests{service=checkout, tag:env=prod, http.method=POST} | rate by tag:region",
		},
		{
			name:  "structured throughput on cumulative counter",
			input: `metric http.requests{type=cumulative_counter, unit="request", tag:env=prod} | throughput by service`,
			want: Spec{
				Signal:     "metrics",
				Name:       "http.requests",
				MetricType: "cumulative_counter",
				Unit:       strPtr("request"),
				Tags:       map[string]string{"env": "prod"},
				Operation:  "throughput",
				GroupBy:    "service_name",
			},
			canon: "http.requests{tag:env=prod, type=cumulative_counter, unit=request} | throughput by service",
		},
		{
			name:  "structured histogram p95 with empty unit and temporality",
			input: `http.server.duration{type=histogram, temporality=DELTA, unit="", monotonic=false} | histogram_p95 by http.route`,
			want: Spec{
				Signal:                 "metrics",
				Name:                   "http.server.duration",
				MetricType:             "histogram",
				AggregationTemporality: "DELTA",
				Unit:                   strPtr(""),
				Monotonic:              boolPtr(false),
				Operation:              "histogram_p95",
				GroupBy:                "http.route",
			},
			canon: `http.server.duration{type=histogram, temporality=DELTA, unit="", monotonic=false} | histogram_p95 by http.route`,
		},
		{
			name:  "metric p95 shorthand maps to histogram_p95",
			input: `http.server.duration{type=histogram, temporality=CUMULATIVE, unit=ms} | p95`,
			want: Spec{
				Signal:                 "metrics",
				Name:                   "http.server.duration",
				MetricType:             "histogram",
				AggregationTemporality: "CUMULATIVE",
				Unit:                   strPtr("ms"),
				Operation:              "histogram_p95",
			},
			canon: "http.server.duration{type=histogram, temporality=CUMULATIVE, unit=ms} | histogram_p95",
		},
		{
			name:  "spans with quoted name and p99",
			input: `spans "POST /checkout"{tag:env=prod, http.status_code=500} | p99 by service`,
			want: Spec{
				Signal:  "spans",
				Name:    "POST /checkout",
				Tags:    map[string]string{"env": "prod"},
				Filters: []Filter{{Key: "http.status_code", Eq: strPtr("500")}},
				Agg:     "p99",
				GroupBy: "service_name",
			},
			canon: `spans "POST /checkout"{tag:env=prod, http.status_code=500} | p99 by service`,
		},
		{
			name:  "logs default count",
			input: `logs timeout{tag:env=prod}`,
			want: Spec{
				Signal: "logs",
				Name:   "timeout",
				Tags:   map[string]string{"env": "prod"},
				Agg:    "count",
			},
			canon: "logs timeout{tag:env=prod} | count",
		},
		{
			name:  "attr escape hatch and whitespace-separated filters and paren group",
			input: `http.requests{attr:service=custom attr:type="my type", tag:env=prod,} | sum by (tag:env)`,
			want: Spec{
				Signal: "metrics",
				Name:   "http.requests",
				Tags:   map[string]string{"env": "prod"},
				Filters: []Filter{
					{Key: "service", Eq: strPtr("custom")},
					{Key: "type", Eq: strPtr("my type")},
				},
				Agg:     "sum",
				GroupBy: "tag:env",
			},
			canon: `http.requests{tag:env=prod, attr:service=custom, attr:type="my type"} | sum by tag:env`,
		},
		{
			name:  "metric named metrics",
			input: `metric metrics | count`,
			want: Spec{
				Signal: "metrics",
				Name:   "metrics",
				Agg:    "count",
			},
			canon: "metric metrics | count",
		},
		{
			name:  "quoted metric named metrics without prefix",
			input: `"metrics" | count`,
			want: Spec{
				Signal: "metrics",
				Name:   "metrics",
				Agg:    "count",
			},
			canon: "metric metrics | count",
		},
		{
			name:  "quoted escapes in name and filter value",
			input: `spans "a \"b\" \\ c"{msg="line1\nline2"} | count`,
			want: Spec{
				Signal:  "spans",
				Name:    `a "b" \ c`,
				Filters: []Filter{{Key: "msg", Eq: strPtr("line1\nline2")}},
				Agg:     "count",
			},
			canon: `spans "a \"b\" \\ c"{msg="line1\nline2"} | count`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseQuery(tc.input)
			if err != nil {
				t.Fatalf("ParseQuery(%q) error = %v", tc.input, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseQuery(%q) = %#v, want %#v", tc.input, got, tc.want)
			}
			formatted := FormatQuery(got)
			if formatted != tc.canon {
				t.Fatalf("FormatQuery() = %q, want %q", formatted, tc.canon)
			}
			reparsed, err := ParseQuery(formatted)
			if err != nil {
				t.Fatalf("reparse %q error = %v", formatted, err)
			}
			if !reflect.DeepEqual(reparsed, tc.want) {
				t.Fatalf("reparse %q = %#v, want %#v", formatted, reparsed, tc.want)
			}
		})
	}
}

func TestParseQueryAllStructuredVerbs(t *testing.T) {
	verbs := []string{
		"gauge_level",
		"delta_total",
		"cumulative_increase",
		"throughput",
		"observation_count",
		"weighted_mean",
		"histogram_p50",
		"histogram_p95",
		"histogram_p99",
	}
	for _, verb := range verbs {
		spec, err := ParseQuery("my.metric | " + verb)
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		if spec.Operation != verb || spec.Agg != "" {
			t.Fatalf("%s: got operation=%q agg=%q", verb, spec.Operation, spec.Agg)
		}
	}
}

func TestParseQueryErrors(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		`unterminated "quote`,
		`http.requests{tag:env=prod`,
		`http.requests{tag:=prod}`,
		`http.requests{tag:env=prod, tag:env=stage}`,
		`http.requests{service=a, service_name=b}`,
		`http.requests{type=gauge, metric_type=sum}`,
		`http.requests{unit=ms, metric_unit=s}`,
		`http.requests{temporality=DELTA, aggregation_temporality=CUMULATIVE}`,
		`http.requests{monotonic=yes}`,
		`http.requests{monotonic=true, monotonic=false}`,
		`http.requests{env}`,
		`http.requests{env=}`,
		`http.requests{,}`,
		`http.requests{a=1,,b=2}`,
		`http.requests |`,
		`http.requests | median`,
		`http.requests | avg by`,
		`http.requests | avg by tag:`,
		`http.requests | avg by (tag:env`,
		`http.requests | avg extra`,
	}
	for _, input := range invalid {
		if _, err := ParseQuery(input); err == nil {
			t.Fatalf("ParseQuery(%q) succeeded, expected error", input)
		}
	}
}

func TestSpecPlanQueryAndIdempotency(t *testing.T) {
	now := time.Unix(1797000000, 0).UTC()

	// Structured metric specs must re-plan cleanly after SaveWidget stores plan.Spec.
	structured := []Spec{
		{
			Signal: "metrics", Name: "dd.rate", Operation: "throughput",
			MetricType: "rate", Unit: strPtr("req/s"), Range: json.RawMessage(`"1h"`),
		},
		{
			Signal: "metrics", Name: "http.requests", Operation: "throughput",
			MetricType: "cumulative_counter", Unit: strPtr("request"), Range: json.RawMessage(`"1h"`),
		},
		{
			Signal: "metrics", Name: "cpu.usage", Operation: "gauge_level",
			MetricType: "gauge", Unit: strPtr("%"), Range: json.RawMessage(`"1h"`),
		},
		{
			Signal: "metrics", Name: "http.duration", Operation: "histogram_p95",
			MetricType: "histogram", AggregationTemporality: "DELTA", Unit: strPtr("ms"), Range: json.RawMessage(`"1h"`),
		},
	}
	for _, spec := range structured {
		p1, err := spec.Plan(now)
		if err != nil {
			t.Fatalf("first Plan(%+v): %v", spec, err)
		}
		if p1.Spec.Agg != "" {
			t.Fatalf("expected p1.Spec.Agg to stay empty for operation %q, got %q", spec.Operation, p1.Spec.Agg)
		}
		p2, err := p1.Spec.Plan(now)
		if err != nil {
			t.Fatalf("second Plan(%+v): %v", p1.Spec, err)
		}
		if p2.MetricKind != p1.MetricKind || p2.Operation != p1.Operation || p2.ResultUnit() != p1.ResultUnit() {
			t.Fatalf("re-plan mismatch: p1=%+v p2=%+v", p1, p2)
		}
	}

	// Query string with tag merging: query tag pins override external tags.
	qSpec := Spec{
		Query: `http.requests{tag:env=prod, type=cumulative_counter, unit="request"} | throughput by tag:region`,
		Tags:  map[string]string{"env": "staging", "project": "core"},
		Range: json.RawMessage(`"1h"`),
		Shape: "timeseries",
	}
	plan, err := qSpec.Plan(now)
	if err != nil {
		t.Fatalf("query Plan: %v", err)
	}
	if plan.Spec.Query != "" {
		t.Fatalf("expected planned Spec.Query to be cleared, got %q", plan.Spec.Query)
	}
	if !maps.Equal(plan.Spec.Tags, map[string]string{"env": "prod", "project": "core"}) {
		t.Fatalf("merged tags = %v", plan.Spec.Tags)
	}
	if plan.Operation != "throughput" || plan.MetricKind != "cumulative_counter" || plan.GroupBy != "tag:region" {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	// Reject combining query with explicit structural fields.
	conflict := Spec{
		Query:  "http.requests | sum",
		Signal: "metrics",
		Range:  json.RawMessage(`"1h"`),
	}
	if _, err := conflict.Plan(now); err == nil {
		t.Fatal("expected conflict between query and explicit signal")
	}
}
