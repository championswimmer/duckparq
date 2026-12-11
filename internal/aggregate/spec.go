// Package aggregate defines the structured widget query supported by DuckLake.
package aggregate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	Signal  string            `json:"signal"`
	Name    string            `json:"name,omitempty"`
	Filters []Filter          `json:"filters,omitempty"`
	Agg     string            `json:"agg"`
	Field   string            `json:"field,omitempty"`
	GroupBy string            `json:"group_by,omitempty"`
	Tags    map[string]string `json:"tags,omitempty"`
	Range   json.RawMessage   `json:"range"`
	Shape   string            `json:"shape,omitempty"`
}

type Plan struct {
	Spec
	Start, End  time.Time
	Step        time.Duration
	Services    []string          // nil means unrestricted
	GroupValues map[string]string // exact service -> tag value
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
	if err := ValidateSource(s.Signal, s.Name); err != nil {
		return p, err
	}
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
	// Use whole-second steps and at most 100 buckets, anchored at start.
	step := ((end.Sub(start)-1)/(100*time.Second) + 1) * time.Second
	return Plan{Spec: s, Start: start, End: end, Step: step}, nil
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
