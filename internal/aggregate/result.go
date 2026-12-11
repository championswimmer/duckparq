package aggregate

import "time"

type Bucket struct {
	Name  string
	Index int
	Value float64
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
}

type Top struct {
	Rows      []Row `json:"rows"`
	Truncated bool  `json:"truncated"`
}

type Single struct {
	Value    *float64 `json:"value"`
	Previous *float64 `json:"previous"`
	Delta    *float64 `json:"delta"`
}

// Result aligns the sparse SQL buckets of each ranked group to one time axis.
func (p Plan) Result(buckets []Bucket, truncated bool) any {
	duration := p.End.Sub(p.Start)
	value := func(b Bucket) float64 {
		if p.Agg != "rate" || p.MetricKind == "rate" {
			return b.Value
		}
		width := duration
		if p.Shape == "timeseries" {
			width = min(p.Step, duration-time.Duration(b.Index)*p.Step)
		}
		return b.Value / width.Seconds()
	}
	switch p.Shape {
	case "single":
		var r Single
		for _, b := range buckets {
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
		r := Top{Rows: []Row{}, Truncated: truncated}
		for _, b := range buckets {
			r.Rows = append(r.Rows, Row{b.Name, value(b)})
		}
		return r
	default:
		r := Timeseries{Timestamps: []float64{}, Series: []Series{}, Truncated: truncated}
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
			v := value(b)
			r.Series[i].Values[b.Index] = &v
		}
		return r
	}
}
