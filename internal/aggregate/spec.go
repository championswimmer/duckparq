// Package aggregate defines the structured widget query supported by DuckLake.
package aggregate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/tags"
)

// MaxRequestBytes also bounds the executable query of a saved widget.
const MaxRequestBytes = 32 << 10

type Filter struct {
	Key string  `json:"key"`
	Eq  *string `json:"eq"`
}

type Spec struct {
	Query                  string            `json:"query,omitempty"`
	Signal                 string            `json:"signal"`
	Name                   string            `json:"name,omitempty"`
	Service                string            `json:"service,omitempty"`
	Filters                []Filter          `json:"filters,omitempty"`
	Agg                    string            `json:"agg,omitempty"`
	Operation              string            `json:"operation,omitempty"`
	MetricType             string            `json:"metric_type,omitempty"`
	Type                   string            `json:"type,omitempty"`
	Unit                   *string           `json:"unit,omitempty"`
	MetricUnit             *string           `json:"metric_unit,omitempty"`
	AggregationTemporality string            `json:"aggregation_temporality,omitempty"`
	Temporality            string            `json:"temporality,omitempty"`
	Monotonic              *bool             `json:"monotonic,omitempty"`
	Field                  string            `json:"field,omitempty"`
	GroupBy                string            `json:"group_by,omitempty"`
	Tags                   map[string]string `json:"tags,omitempty"`
	Range                  json.RawMessage   `json:"range"`
	Shape                  string            `json:"shape,omitempty"`
}

type Plan struct {
	Spec
	Start, End  time.Time
	Step        time.Duration
	Services    []string          // nil means unrestricted
	GroupValues map[string]string // exact service -> tag value
	MetricKind  string            // canonical selector: gauge, rate, delta_counter, cumulative_counter
}

// niceBucketSteps are human- and scrape-cadence-aligned bucket widths.
// Snapping to this ladder instead of raw ceil(duration/100) avoids odd widths
// like 36s (for 1h) or 216s (for 6h) that beat against standard 10s/15s/30s/60s
// telemetry intervals and produce artificial gaps or sawtooth aliasing.
var niceBucketSteps = []time.Duration{
	time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
	15 * time.Second,
	30 * time.Second,
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	2 * time.Hour,
	3 * time.Hour,
	6 * time.Hour,
	12 * time.Hour,
	24 * time.Hour,
}

func bucketStep(duration time.Duration) time.Duration {
	// Whole-second lower bound guaranteeing at most 100 buckets.
	minStep := ((duration-1)/(100*time.Second) + 1) * time.Second
	for _, candidate := range niceBucketSteps {
		if candidate >= minStep {
			return candidate
		}
	}
	// Beyond 100 days, round up to whole days.
	return ((minStep-1)/(24*time.Hour) + 1) * 24 * time.Hour
}

var (
	attributeKey  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:/-]{0,254}$`)
	telemetryName = regexp.MustCompile(`^[a-zA-Z0-9_./:{} @+*=,?-]{1,512}$`)
)

func ValidateSource(signal, name string) error {
	switch signal {
	case "metrics", "spans", "logs":
	default:
		return errors.New("signal must be metrics, spans or logs")
	}
	if name != "" && !ValidName(name) {
		return errors.New("invalid telemetry name")
	}
	return nil
}

func (s Spec) Plan(now time.Time) (Plan, error) {
	var p Plan
	if s.Query != "" {
		if s.Signal != "" || s.Name != "" || s.Service != "" || s.Agg != "" || s.Operation != "" ||
			s.MetricType != "" || s.Type != "" || s.Unit != nil || s.MetricUnit != nil ||
			s.AggregationTemporality != "" || s.Temporality != "" || s.Monotonic != nil ||
			s.Field != "" || s.GroupBy != "" || len(s.Filters) > 0 {
			return p, errors.New("query cannot be combined with explicit query fields")
		}
		parsed, err := ParseQuery(s.Query)
		if err != nil {
			return p, err
		}
		if len(s.Tags) > 0 || len(parsed.Tags) > 0 {
			merged := make(map[string]string, len(s.Tags)+len(parsed.Tags))
			maps.Copy(merged, s.Tags)
			maps.Copy(merged, parsed.Tags)
			parsed.Tags = merged
		}
		parsed.Range = s.Range
		parsed.Shape = s.Shape
		s = parsed
	}
	if err := ValidateSource(s.Signal, s.Name); err != nil {
		return p, err
	}
	switch s.Agg {
	case "gauge_level", "delta_total", "cumulative_increase", "throughput":
		if s.Operation != "" {
			return p, errors.New("operation and agg are mutually exclusive")
		}
		s.Operation, s.Agg = s.Agg, ""
	}
	metricType, err := CanonicalMetricType(s.MetricType, s.Type)
	if err != nil {
		return p, err
	}
	temporality, err := CanonicalTemporality(s.AggregationTemporality, s.Temporality)
	if err != nil {
		return p, err
	}
	unit, err := CanonicalUnit(s.Unit, s.MetricUnit)
	if err != nil {
		return p, err
	}
	switch s.Operation {
	case "":
		switch s.Agg {
		case "count", "rate":
		case "sum", "avg", "min", "max":
			if s.Signal == "logs" {
				return p, errors.New("logs support count and rate")
			}
		case "p50", "p95", "p99":
			if s.Signal != "spans" {
				return p, errors.New("percentiles require spans")
			}
		default:
			return p, errors.New("invalid aggregation")
		}
	case "gauge_level", "delta_total", "cumulative_increase", "throughput":
		if s.Signal != "metrics" {
			return p, errors.New("metric operations require the metrics signal")
		}
		if s.Agg != "" {
			return p, errors.New("operation and agg are mutually exclusive")
		}
		if s.Name == "" || metricType == "" || unit == nil {
			return p, errors.New("metric operations require name, metric_type and unit")
		}
		if s.Field != "" {
			return p, errors.New("metric operations infer their field")
		}
		switch s.Operation {
		case "gauge_level":
			if metricType != "gauge" {
				return p, errors.New("gauge_level requires metric_type gauge")
			}
		case "delta_total":
			metricType, temporality, err = normalizeCounterSelector(metricType, temporality, s.Monotonic, "delta_counter", "DELTA")
			if err != nil {
				return p, err
			}
		case "cumulative_increase":
			metricType, temporality, err = normalizeCounterSelector(metricType, temporality, s.Monotonic, "cumulative_counter", "CUMULATIVE")
			if err != nil {
				return p, err
			}
		case "throughput":
			if metricType != "rate" {
				metricType, temporality, err = normalizeCounterSelector(metricType, temporality, s.Monotonic, "", "")
				if err != nil {
					return p, err
				}
			}
		}
	case "observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99":
		if s.Signal != "metrics" {
			return p, errors.New("metric operations require the metrics signal")
		}
		if s.Agg != "" {
			return p, errors.New("operation and agg are mutually exclusive")
		}
		if s.Name == "" || metricType == "" || unit == nil {
			return p, errors.New("metric operations require name, metric_type and unit")
		}
		if s.Field != "" {
			return p, errors.New("metric operations infer their field")
		}
		switch metricType {
		case "histogram", "exponential_histogram":
			if temporality != "DELTA" && temporality != "CUMULATIVE" {
				return p, errors.New("distribution operations require DELTA or CUMULATIVE temporality")
			}
		case "summary":
			if temporality != "" {
				return p, errors.New("summary operations do not accept temporality")
			}
		default:
			return p, errors.New("distribution operation requires histogram, exponential_histogram or summary")
		}
	default:
		return p, errors.New("invalid metric operation")
	}
	if s.Signal != "metrics" && (metricType != "" || unit != nil || temporality != "" || s.Monotonic != nil) {
		return p, errors.New("metric selectors require the metrics signal")
	}
	if s.Signal != "metrics" && s.Service != "" {
		return p, errors.New("service selector requires the metrics signal")
	}
	if s.Field != "" && !(s.Signal == "metrics" && s.Field == "value" || s.Signal == "spans" && s.Field == "duration_ms") {
		return p, errors.New("invalid field for signal")
	}
	if s.Shape == "" {
		s.Shape = "timeseries"
	}
	switch s.Shape {
	case "timeseries", "top":
	case "single":
		if s.GroupBy != "" {
			return p, errors.New("single does not support group_by")
		}
	default:
		return p, errors.New("shape must be timeseries, top or single")
	}

	if axis, ok := strings.CutPrefix(s.GroupBy, "tag:"); ok {
		a, _, err := tags.Normalize(axis, "x")
		if err != nil {
			return p, err
		}
		s.GroupBy = "tag:" + a
	} else if s.GroupBy != "" && !ValidAttributeKey(s.GroupBy) {
		return p, errors.New("invalid group_by")
	}
	if len(s.Filters) > 3 {
		return p, errors.New("at most three attribute filters are supported")
	}
	for _, f := range s.Filters {
		if !ValidAttributeKey(f.Key) || f.Eq == nil || len(*f.Eq) > 1024 {
			return p, errors.New("invalid attribute key or equality value")
		}
	}
	normalized, err := tags.NormalizeFilter(s.Tags)
	if err != nil {
		return p, err
	}
	s.Tags = normalized
	start, end, err := bounds(s.Range, now)
	if err != nil {
		return p, err
	}
	// Use cadence-aligned whole-second steps with at most 100 buckets, anchored at start.
	step := bucketStep(end.Sub(start))
	s.MetricType = metricType
	s.Type = ""
	s.Unit = unit
	s.MetricUnit = nil
	s.AggregationTemporality = temporality
	s.Temporality = ""
	return Plan{Spec: s, Start: start, End: end, Step: step, MetricKind: metricKind(metricType, temporality, s.Operation)}, nil
}

func CanonicalMetricType(metricType, typeAlias string) (string, error) {
	if metricType != "" && typeAlias != "" && !strings.EqualFold(metricType, typeAlias) {
		return "", errors.New("metric_type and type disagree")
	}
	if metricType == "" {
		metricType = typeAlias
	}
	switch strings.ToLower(metricType) {
	case "", "gauge", "sum", "histogram", "exponential_histogram", "summary", "rate", "delta_counter", "cumulative_counter":
		return strings.ToLower(metricType), nil
	default:
		return "", errors.New("invalid metric_type")
	}
}

func CanonicalTemporality(primary, alias string) (string, error) {
	if primary != "" && alias != "" && !strings.EqualFold(primary, alias) {
		return "", errors.New("aggregation_temporality and temporality disagree")
	}
	value := primary
	if value == "" {
		value = alias
	}
	switch strings.ToUpper(value) {
	case "":
		return "", nil
	case "DELTA", "CUMULATIVE":
		return strings.ToUpper(value), nil
	default:
		return "", errors.New("temporality must be DELTA or CUMULATIVE")
	}
}

func CanonicalUnit(primary, alias *string) (*string, error) {
	if primary != nil && alias != nil && *primary != *alias {
		return nil, errors.New("unit and metric_unit disagree")
	}
	if primary != nil {
		return primary, nil
	}
	return alias, nil
}

func normalizeCounterSelector(metricType, temporality string, monotonic *bool, requiredKind, requiredTemporality string) (string, string, error) {
	switch metricType {
	case "delta_counter":
		if temporality != "" && temporality != "DELTA" {
			return "", "", errors.New("delta_counter requires DELTA temporality")
		}
		metricType, temporality = "sum", "DELTA"
	case "cumulative_counter":
		if temporality != "" && temporality != "CUMULATIVE" {
			return "", "", errors.New("cumulative_counter requires CUMULATIVE temporality")
		}
		metricType, temporality = "sum", "CUMULATIVE"
	case "sum":
	default:
		return "", "", errors.New("counter operation requires a sum metric")
	}
	if monotonic != nil && !*monotonic {
		return "", "", errors.New("counter operation requires monotonic events")
	}
	if requiredKind == "delta_counter" && temporality == "" {
		temporality = "DELTA"
	}
	if requiredKind == "cumulative_counter" && temporality == "" {
		temporality = "CUMULATIVE"
	}
	if requiredKind != "" && metricType == "sum" && temporality == "" {
		return "", "", errors.New("counter operation requires " + requiredKind)
	}
	if requiredTemporality != "" && temporality != requiredTemporality {
		return "", "", errors.New("counter operation requires " + requiredTemporality + " temporality")
	}
	// Throughput of a raw sum must still be a selector for exactly one temporal kind.
	if requiredKind == "" && temporality == "" {
		return "", "", errors.New("throughput sum requires aggregation_temporality")
	}
	return metricType, temporality, nil
}

func metricKind(metricType, temporality, operation string) string {
	switch {
	case metricType == "rate":
		return "rate"
	case metricType == "sum" && temporality == "DELTA":
		return "delta_counter"
	case metricType == "sum" && temporality == "CUMULATIVE":
		return "cumulative_counter"
	default:
		return metricType
	}
}

// ValidName and ValidAttributeKey also restrict dropdowns to usable choices.
func ValidName(name string) bool {
	return telemetryName.MatchString(name) && !strings.Contains(name, "--") &&
		!strings.Contains(name, "/*") && !strings.Contains(name, "*/")
}

func ValidAttributeKey(key string) bool {
	return attributeKey.MatchString(key) && !strings.HasPrefix(key, "tag:") && !strings.Contains(key, "--")
}

// PresetDuration is shared by the query range and the dashboard time picker.
func PresetDuration(name string) (time.Duration, bool) {
	d, ok := map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}[name]
	return d, ok
}

func bounds(raw json.RawMessage, now time.Time) (time.Time, time.Time, error) {
	var preset string
	if json.Unmarshal(raw, &preset) == nil {
		if d, ok := PresetDuration(preset); ok {
			end := now.UTC().Truncate(time.Second)
			return end.Add(-d), end, nil
		}
	}
	var explicit struct{ Start, End json.RawMessage }
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&explicit); err != nil {
		return time.Time{}, time.Time{}, errors.New("range must be 1h, 6h, 24h, 7d or {start,end}")
	}
	start, err := timestamp(explicit.Start)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	end, err := timestamp(explicit.End)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !end.After(start) || !start.Add(end.Sub(start)).Equal(end) {
		return start, end, errors.New("invalid time range")
	}
	return start, end, nil
}

func timestamp(raw json.RawMessage) (time.Time, error) {
	var sec int64
	if len(raw) > 0 && raw[0] != 'n' && json.Unmarshal(raw, &sec) == nil && sec >= -62135596800 && sec <= 253402300799 {
		return time.Unix(sec, 0).UTC(), nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Truncate(time.Microsecond), nil
		}
	}
	return time.Time{}, errors.New("expected RFC3339 timestamp or integer Unix seconds")
}

func (p *Plan) Resolve(reg tags.Snapshot) error {
	p.Services = reg.ResolveServices(p.Tags)
	if axis, ok := strings.CutPrefix(p.GroupBy, "tag:"); ok {
		p.GroupValues = map[string]string{}
		for service, values := range reg {
			if v, ok := values[axis]; ok {
				p.GroupValues[service] = v
			}
		}
		if len(p.GroupValues) == 0 {
			return fmt.Errorf("unknown group_by tag axis %q", axis)
		}
	}
	return nil
}

// Metric name search limits shared by the REST parser and its tests.
const (
	MaxSearchBytes  = 512
	MaxSearchTokens = 8
)

// SearchTokens normalizes a fuzzy metric-name search string: it is trimmed,
// lowercased and split on runs of Unicode whitespace, and empty and duplicate
// tokens are dropped (first occurrence wins, order is preserved). A metric name
// matches when every token is a case-insensitive substring of it. Tokens are
// deliberately not split on punctuation. Empty input yields no tokens.
func SearchTokens(raw string) ([]string, error) {
	if len(raw) > MaxSearchBytes {
		return nil, fmt.Errorf("search too long: at most %d bytes", MaxSearchBytes)
	}
	fields := strings.Fields(strings.ToLower(raw))
	tokens := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		if _, dup := seen[field]; dup {
			continue
		}
		seen[field] = struct{}{}
		if !ValidName(field) {
			return nil, errors.New("invalid search")
		}
		tokens = append(tokens, field)
	}
	if len(tokens) > MaxSearchTokens {
		return nil, fmt.Errorf("too many search words: at most %d", MaxSearchTokens)
	}
	if len(tokens) == 0 {
		return nil, nil
	}
	return tokens, nil
}
