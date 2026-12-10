package ingest

import "time"

// Signal identifies the telemetry category.
type Signal string

const (
	SignalTraces  Signal = "traces"
	SignalMetrics Signal = "metrics"
	SignalLogs    Signal = "logs"
)

// Span represents a normalized distributed trace span.
type Span struct {
	TraceID      string            `json:"trace_id"`
	SpanID       string            `json:"span_id"`
	ParentSpanID string            `json:"parent_span_id,omitempty"`
	ServiceName  string            `json:"service_name"`
	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	StartTime    time.Time         `json:"start_time"`
	EndTime      time.Time         `json:"end_time"`
	DurationMs   float64           `json:"duration_ms"`
	StatusCode   string            `json:"status_code,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// MetricPoint represents a single numeric metric sample.
type MetricPoint struct {
	Name        string            `json:"name"`
	ServiceName string            `json:"service_name"`
	Type        string            `json:"type"` // gauge, sum, histogram, exponential_histogram, summary
	Timestamp   time.Time         `json:"timestamp"`
	Value       float64           `json:"value"`
	Unit        string            `json:"unit,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}

// LogRecord represents a structured log event.
type LogRecord struct {
	Timestamp   time.Time         `json:"timestamp"`
	ServiceName string            `json:"service_name"`
	Severity    string            `json:"severity"`
	Body        string            `json:"body"`
	TraceID     string            `json:"trace_id,omitempty"`
	SpanID      string            `json:"span_id,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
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
