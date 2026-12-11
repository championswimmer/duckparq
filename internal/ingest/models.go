package ingest

import "time"

// Signal identifies the telemetry category.
type Signal string

const (
	SignalTraces  Signal = "traces"
	SignalMetrics Signal = "metrics"
	SignalLogs    Signal = "logs"
)

// SpanEvent represents a timestamped annotation attached to a Span (e.g. exception events).
type SpanEvent struct {
	Timestamp  time.Time         `json:"timestamp"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// SpanLink represents a pointer from a Span to another span in the same or another trace.
type SpanLink struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	TraceState string            `json:"trace_state,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// Span represents a normalized distributed trace span.
type Span struct {
	TraceID       string            `json:"trace_id"`
	SpanID        string            `json:"span_id"`
	ParentSpanID  string            `json:"parent_span_id,omitempty"`
	TraceState    string            `json:"trace_state,omitempty"`
	ServiceName   string            `json:"service_name"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind,omitempty"`
	StartTime     time.Time         `json:"start_time"`
	EndTime       time.Time         `json:"end_time"`
	DurationMs    float64           `json:"duration_ms"`
	StatusCode    string            `json:"status_code,omitempty"`
	StatusMessage string            `json:"status_message,omitempty"`
	ScopeName     string            `json:"scope_name,omitempty"`
	ScopeVersion  string            `json:"scope_version,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
	Events        []SpanEvent       `json:"events,omitempty"`
	Links         []SpanLink        `json:"links,omitempty"`
}

// ExponentialBuckets captures one sign range of an OTLP exponential histogram.
type ExponentialBuckets struct {
	Offset       int32    `json:"offset"`
	BucketCounts []uint64 `json:"bucket_counts,omitempty"`
}

// HistogramKind identifies the producer representation stored in HistogramData.
type HistogramKind string

const (
	HistogramKindOTLPExplicit    HistogramKind = "otlp_explicit"
	HistogramKindOTLPExponential HistogramKind = "otlp_exponential"
	HistogramKindDatadogDDSketch HistogramKind = "datadog_ddsketch"
	HistogramKindDatadogGKArray  HistogramKind = "datadog_gkarray"
	HistogramKindRawBounded      HistogramKind = "raw_bounded"
	HistogramKindOTLPSummary     HistogramKind = "otlp_summary"
	HistogramKindDatadogSummary  HistogramKind = "datadog_summary"
	HistogramKindLegacyTotals    HistogramKind = "legacy_totals"
)

// QuantileValue preserves an explicitly reported OTLP summary quantile.
type QuantileValue struct {
	Quantile float64 `json:"quantile"`
	Value    float64 `json:"value"`
}

// HistogramData holds the complete distribution or summary payload. Kind
// disambiguates encodings that share fields, including legacy totals-only rows.
type HistogramData struct {
	Kind           HistogramKind       `json:"kind,omitempty"`
	Count          uint64              `json:"count"`
	Sum            *float64            `json:"sum,omitempty"`
	Min            *float64            `json:"min,omitempty"`
	Max            *float64            `json:"max,omitempty"`
	ExplicitBounds []float64           `json:"explicit_bounds,omitempty"`
	BucketCounts   []uint64            `json:"bucket_counts,omitempty"`
	BucketKeys     []int32             `json:"bucket_keys,omitempty"`
	BucketValues   []float64           `json:"bucket_values,omitempty"`
	BucketDeltas   []uint32            `json:"bucket_deltas,omitempty"`
	BucketMapping  string              `json:"bucket_mapping,omitempty"`
	Scale          int32               `json:"scale,omitempty"`
	ZeroCount      uint64              `json:"zero_count,omitempty"`
	ZeroThreshold  float64             `json:"zero_threshold,omitempty"`
	Positive       *ExponentialBuckets `json:"positive,omitempty"`
	Negative       *ExponentialBuckets `json:"negative,omitempty"`
	QuantileValues []QuantileValue     `json:"quantile_values,omitempty"`
}

// MetricPoint represents a single numeric metric sample.
type MetricPoint struct {
	Name                   string            `json:"name"`
	ServiceName            string            `json:"service_name"`
	Type                   string            `json:"type"` // gauge, sum, histogram, exponential_histogram, summary
	Timestamp              time.Time         `json:"timestamp"`
	StartTime              *time.Time        `json:"start_time,omitempty"`
	Value                  float64           `json:"value"`
	Unit                   string            `json:"unit,omitempty"`
	AggregationTemporality string            `json:"aggregation_temporality,omitempty"`
	IsMonotonic            bool              `json:"is_monotonic,omitempty"`
	ScopeName              string            `json:"scope_name,omitempty"`
	ScopeVersion           string            `json:"scope_version,omitempty"`
	Attributes             map[string]string `json:"attributes,omitempty"`
	Histogram              *HistogramData    `json:"histogram,omitempty"`
}

// LogRecord represents a structured log event.
type LogRecord struct {
	ID                string            `json:"id,omitempty"`
	Sequence          uint64            `json:"-"`
	Timestamp         time.Time         `json:"timestamp"`
	ObservedTimestamp *time.Time        `json:"observed_timestamp,omitempty"`
	ServiceName       string            `json:"service_name"`
	Severity          string            `json:"severity"`
	SeverityNumber    int32             `json:"severity_number,omitempty"`
	Body              string            `json:"body"`
	TraceID           string            `json:"trace_id,omitempty"`
	SpanID            string            `json:"span_id,omitempty"`
	EventName         string            `json:"event_name,omitempty"`
	ScopeName         string            `json:"scope_name,omitempty"`
	ScopeVersion      string            `json:"scope_version,omitempty"`
	Attributes        map[string]string `json:"attributes,omitempty"`
}

// Batch holds a snapshot of buffered telemetry signals ready to flush to storage.
type Batch struct {
	Spans   []Span
	Metrics []MetricPoint
	Logs    []LogRecord
}

// Total returns the combined count of records in the batch.
func (b Batch) Total() int {
	return len(b.Spans) + len(b.Metrics) + len(b.Logs)
}
