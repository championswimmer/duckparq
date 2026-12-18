package aggregate

import "time"

type Bucket struct {
	Name    string
	Index   int
	Value   float64
	Missing bool
}

type Series struct {
	Name   string     `json:"name"`
	Values []*float64 `json:"values"`
}

type Row struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type Timeseries struct {
	Timestamps []float64 `json:"timestamps"`
	Series     []Series  `json:"series"`
	Truncated  bool      `json:"truncated"`
	Notices    []string  `json:"notices,omitempty"`
	Unit       string    `json:"unit,omitempty"`
}

type Top struct {
	Rows      []Row    `json:"rows"`
	Truncated bool     `json:"truncated"`
	Notices   []string `json:"notices,omitempty"`
	Unit      string   `json:"unit,omitempty"`
}

type Single struct {
	Value    *float64 `json:"value"`
	Previous *float64 `json:"previous"`
	Delta    *float64 `json:"delta"`
	Notices  []string `json:"notices,omitempty"`
	Unit     string   `json:"unit,omitempty"`
}

// ResultUnit names the unit of the values Result produces, or "" when it is
// unknown. Rate division in Result is what turns a total into "<unit>/second".
func (p Plan) ResultUnit() string {
	selected := ""
	if p.Unit != nil {
		selected = *p.Unit
	}
	perSecond := func() string {
		if selected == "" {
			return "per_second"
		}
		return selected + "/second"
	}
	switch p.Operation {
	case "throughput":
		if p.MetricKind == "rate" {
			return selected // Datadog rate values are already per second
		}
		return perSecond()
	case "gauge_level", "delta_total", "cumulative_increase", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99":
		return selected
	case "observation_count":
		return "count"
	}
	switch p.Agg {
	case "count":
		return "count"
	case "rate":
		switch {
		case p.Signal == "metrics" && p.MetricKind == "rate":
			return selected
		case p.Signal == "metrics":
			// Legacy metric rate divides a sum of values, not a count.
			if selected == "" {
				return ""
			}
			return selected + "/second"
		}
		return "count/second"
	case "sum", "avg", "min", "max", "p50", "p95", "p99":
		switch p.Signal {
		case "spans":
			return "ms"
		case "metrics":
			return selected
		}
	}
	return ""
}

// Result aligns the sparse SQL buckets of each ranked group to one time axis.
func (p Plan) Result(buckets []Bucket, truncated bool) any {
	duration := p.End.Sub(p.Start)
	value := func(b Bucket) float64 {
		if (p.Agg != "rate" && p.Operation != "throughput") || p.MetricKind == "rate" {
			return b.Value
		}
		width := duration
		if p.Shape == "timeseries" {
			width = min(p.Step, duration-time.Duration(b.Index)*p.Step)
		}
		return b.Value / width.Seconds()
	}
	unit := p.ResultUnit()
	switch p.Shape {
	case "single":
		r := Single{Unit: unit}
		for _, b := range buckets {
			if b.Missing {
				continue
			}
			v := value(b)
			if b.Index == 0 {
				r.Previous = &v
			} else {
				r.Value = &v
			}
		}
		if r.Previous != nil && r.Value != nil {
			d := *r.Value - *r.Previous
			r.Delta = &d
		}
		return r
	case "top":
		r := Top{Rows: []Row{}, Truncated: truncated, Unit: unit}
		for _, b := range buckets {
			if b.Missing {
				continue
			}
			r.Rows = append(r.Rows, Row{b.Name, value(b)})
		}
		return r
	default:
		r := Timeseries{Timestamps: []float64{}, Series: []Series{}, Truncated: truncated, Unit: unit}
		if len(buckets) == 0 {
			return r
		}
		for t := p.Start; t.Before(p.End); t = t.Add(p.Step) {
			r.Timestamps = append(r.Timestamps, float64(t.UnixMicro())/1e6)
		}
		for _, b := range buckets {
			i := len(r.Series) - 1
			if i < 0 || r.Series[i].Name != b.Name {
				r.Series = append(r.Series, Series{Name: b.Name, Values: make([]*float64, len(r.Timestamps))})
				i++
			}
			if b.Missing {
				continue
			}
			v := value(b)
			r.Series[i].Values[b.Index] = &v
		}
		return r
	}
}

func WithNotices(result any, notices []string) any {
	if len(notices) == 0 {
		return result
	}
	switch value := result.(type) {
	case Timeseries:
		value.Notices = append(value.Notices, notices...)
		return value
	case Top:
		value.Notices = append(value.Notices, notices...)
		return value
	case Single:
		value.Notices = append(value.Notices, notices...)
		return value
	default:
		return result
	}
}
