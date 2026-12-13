package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
)

// DefaultMaintenanceOffset is the default UTC time-of-day (00:30 UTC) when
// daily DuckLake maintenance runs.
const DefaultMaintenanceOffset = 30 * time.Minute

const (
	DefaultCompactionInterval  = time.Hour
	DefaultCompactionTimeout   = 5 * time.Minute
	DefaultCompactionRetryWait = 30 * time.Second
	MaxCompactionRetryWait     = 30 * time.Minute
)

// QueryParams filters telemetry queries from the REST API.
type QueryParams struct {
	Service string
	// TaggedServices is nil when unrestricted. An empty non-nil list matches nothing.
	TaggedServices []string
	Limit          int
	Start          time.Time
	End            time.Time
	TraceID        string
	Operation      string
	Cursor         string
	// HasError and elapsed bounds are trace-summary predicates. Service,
	// operation and time fields remain candidate-span predicates.
	HasError     *bool
	MinElapsedMs *float64
	MaxElapsedMs *float64
	MetricName   string
	// Severities is a normalized set (see NormalizeSeverities); a log matches
	// when its severity equals any member, case-insensitively. Empty means
	// unrestricted.
	Severities     []string
	BodySearch     string
	EventName      string
	SpanID         string
	AttributeKey   string
	AttributeValue string
}

type TraceRootCondition string

const (
	TraceRootSingle   TraceRootCondition = "single"
	TraceRootMissing  TraceRootCondition = "missing"
	TraceRootMultiple TraceRootCondition = "multiple"
)

// TraceSummary is a trace-level view derived from all retained, deduplicated
// spans for a trace selected by the bounded candidate search.
type TraceSummary struct {
	TraceID       string             `json:"trace_id"`
	RootSpanID    string             `json:"root_span_id"`
	RootService   string             `json:"root_service"`
	RootOperation string             `json:"root_operation"`
	RootCondition TraceRootCondition `json:"root_condition"`
	StartTime     time.Time          `json:"start_time"`
	EndTime       time.Time          `json:"end_time"`
	ElapsedMs     float64            `json:"elapsed_ms"`
	SpanCount     int                `json:"span_count"`
	ServiceCount  int                `json:"service_count"`
	ErrorCount    int                `json:"error_count"`
}

// TraceSearchResult is a page of grouped traces. NextCursor is opaque and must
// be passed through QueryParams.Cursor unchanged.
type TraceSearchResult struct {
	Traces     []TraceSummary `json:"traces"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// TraceSpanWindowPadding widens a trace time window on both sides when a
// query gathers every span of the traces it selected. Bounding that read lets
// DuckLake prune day partitions and file start_time statistics instead of
// opening every retained span file; spans more than this far outside the
// window are not counted in the trace summary.
const TraceSpanWindowPadding = time.Hour

// TraceDetailParams selects one trace. Start and End, when set, bound the
// span start_time read (inclusive); a zero value leaves that side open.
type TraceDetailParams struct {
	TraceID string
	Limit   int
	Start   time.Time
	End     time.Time
}

// TraceDetailResult is an exact-ID read. Truncated is true only when another
// deduplicated span exists beyond Limit.
type TraceDetailResult struct {
	TraceID   string        `json:"trace_id"`
	Spans     []ingest.Span `json:"spans"`
	Truncated bool          `json:"truncated"`
}

// LogSearchResult is one stable, snapshot-bounded log page.
type LogSearchResult struct {
	Logs       []ingest.LogRecord `json:"logs"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

// MetricDiscoveryParams selects metric metadata over an explicit time range.
// TaggedServices is nil when unrestricted and empty when the tag filter
// resolved to no services. Search holds already-normalized (trimmed,
// lowercased, deduplicated) tokens; a metric name matches when every token is a
// case-insensitive substring of it. It composes (AND) with Name and Prefix and
// does not affect the lexicographic ordering or cursor.
type MetricDiscoveryParams struct {
	Name                   string
	Prefix                 string
	Search                 []string
	Service                string
	TaggedServices         []string
	MetricType             string
	Unit                   *string
	AggregationTemporality string
	Monotonic              *bool
	Start                  time.Time
	End                    time.Time
	Limit                  int
	Cursor                 string
}

// MetricMetadata describes one incompatible stored metric shape.
type MetricMetadata struct {
	Kind                string              `json:"kind"`
	Type                string              `json:"type"`
	Name                string              `json:"name"`
	Unit                string              `json:"unit"`
	Temporality         string              `json:"temporality,omitempty"`
	Monotonic           bool                `json:"monotonic"`
	Services            []string            `json:"services"`
	LastSeen            time.Time           `json:"last_seen"`
	DimensionKeys       []string            `json:"dimension_keys"`
	DimensionValues     map[string][]string `json:"dimension_values"`
	ValidOperations     []string            `json:"valid_operations"`
	Truncated           bool                `json:"truncated"`
	ServicesTruncated   bool                `json:"services_truncated,omitempty"`
	DimensionsTruncated bool                `json:"dimensions_truncated,omitempty"`
}

// MetricDiscoveryResult is a stable cursor page of metric metadata.
type MetricDiscoveryResult struct {
	Metrics    []MetricMetadata `json:"metrics"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

func (p QueryParams) MatchesService(name string) bool {
	if p.Service != "" && name != p.Service {
		return false
	}
	return p.TaggedServices == nil || slices.Contains(p.TaggedServices, name)
}

// serviceNames retains the sorted name-only view used by storage callers.
func serviceNames(seen map[string]time.Time, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// Engine defines the embedded telemetry storage interface.
type Engine interface {
	ingest.Flusher
	InsertSpans(ctx context.Context, spans []ingest.Span) error
	InsertMetrics(ctx context.Context, metrics []ingest.MetricPoint) error
	InsertLogs(ctx context.Context, logs []ingest.LogRecord) error
	Services(ctx context.Context) ([]string, error)
	ServiceLastSeen(ctx context.Context, params QueryParams) (map[string]time.Time, error)
	QuerySpans(ctx context.Context, params QueryParams) ([]ingest.Span, error)
	QueryTraces(ctx context.Context, params QueryParams) (TraceSearchResult, error)
	QueryTrace(ctx context.Context, params TraceDetailParams) (TraceDetailResult, error)
	QueryMetrics(ctx context.Context, params QueryParams) ([]ingest.MetricPoint, error)
	DiscoverMetrics(ctx context.Context, params MetricDiscoveryParams) (MetricDiscoveryResult, error)
	QueryLogs(ctx context.Context, params QueryParams) ([]ingest.LogRecord, error)
	SearchLogs(ctx context.Context, params QueryParams) (LogSearchResult, error)
	Close() error
}

var errEngineClosed = errors.New("storage engine is closed")

var allSignals = []ingest.Signal{
	ingest.SignalTraces,
	ingest.SignalMetrics,
	ingest.SignalLogs,
}

type signalSpec struct {
	table        string
	tsCol        string
	exportCols   string
	defaultLimit int
}

var signalSpecs = map[ingest.Signal]signalSpec{
	ingest.SignalTraces: {
		table:        "spans",
		tsCol:        "start_time",
		exportCols:   "trace_id, span_id, parent_span_id, service_name, name, kind, start_time, end_time, duration_ms, status_code, attributes, trace_state, status_message, scope_name, scope_version, events, links",
		defaultLimit: 100,
	},
	ingest.SignalMetrics: {
		table:        "metrics",
		tsCol:        "timestamp",
		exportCols:   "name, service_name, type, timestamp, value, unit, attributes, start_time, aggregation_temporality, is_monotonic, scope_name, scope_version, histogram",
		defaultLimit: 500,
	},
	ingest.SignalLogs: {
		table:        "logs",
		tsCol:        "timestamp",
		exportCols:   "timestamp, service_name, severity, body, trace_id, span_id, attributes, observed_timestamp, severity_number, event_name, scope_name, scope_version, log_id, log_sequence",
		defaultLimit: 200,
	},
}

func specForSignal(signal ingest.Signal) (signalSpec, error) {
	spec, ok := signalSpecs[signal]
	if !ok {
		return signalSpec{}, fmt.Errorf("unsupported signal %q", signal)
	}
	return spec, nil
}

// NextDailyMaintenanceTime returns the next UTC instant at 00:00 + offset
// strictly after now.
func NextDailyMaintenanceTime(now time.Time, offset time.Duration) time.Time {
	if offset <= 0 {
		offset = DefaultMaintenanceOffset
	}

	utc := now.UTC()
	dayStart := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	next := dayStart.Add(offset)
	if !next.After(utc) {
		next = dayStart.Add(24 * time.Hour).Add(offset)
	}
	return next
}

// NextCompactionTime returns the next aligned UTC compaction time strictly
// after now. Midnight is reserved for the daily 00:30 maintenance pass.
func NextCompactionTime(now time.Time, interval time.Duration) time.Time {
	if interval <= 0 {
		interval = DefaultCompactionInterval
	}
	utc := now.UTC()
	dayStart := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)
	next := dayStart.Add(interval)
	for !next.After(utc) && next.Before(dayEnd) {
		next = next.Add(interval)
	}
	if !next.Before(dayEnd) {
		next = dayEnd.Add(interval)
	}
	return next
}

// BuildS3SecretSQL generates the DuckDB CREATE OR REPLACE SECRET statement for an S3-compatible store.
func BuildS3SecretSQL(cfg config.S3Config) (string, error) {
	keyID, err := escapeDuckDBString(strings.TrimSpace(cfg.AccessKeyID))
	if err != nil {
		return "", fmt.Errorf("invalid s3 access key id: %w", err)
	}
	secret, err := escapeDuckDBString(strings.TrimSpace(cfg.SecretAccessKey))
	if err != nil {
		return "", fmt.Errorf("invalid s3 secret access key: %w", err)
	}
	regionVal := strings.TrimSpace(cfg.Region)
	if regionVal == "" {
		regionVal = "auto"
	}
	region, err := escapeDuckDBString(regionVal)
	if err != nil {
		return "", fmt.Errorf("invalid s3 region: %w", err)
	}

	urlStyle := "vhost"
	if cfg.ForcePathStyle {
		urlStyle = "path"
	}

	endpoint, useSSL := parseS3Endpoint(cfg.Endpoint)
	var b strings.Builder
	b.WriteString("CREATE OR REPLACE SECRET duckparq_s3 (\n")
	b.WriteString("\tTYPE S3,\n")
	fmt.Fprintf(&b, "\tKEY_ID '%s',\n", keyID)
	fmt.Fprintf(&b, "\tSECRET '%s',\n", secret)
	fmt.Fprintf(&b, "\tREGION '%s',\n", region)
	if endpoint != "" {
		escapedEndpoint, err := escapeDuckDBString(endpoint)
		if err != nil {
			return "", fmt.Errorf("invalid s3 endpoint: %w", err)
		}
		fmt.Fprintf(&b, "\tENDPOINT '%s',\n", escapedEndpoint)
		fmt.Fprintf(&b, "\tUSE_SSL %t,\n", useSSL)
	}
	fmt.Fprintf(&b, "\tURL_STYLE '%s'\n", urlStyle)
	b.WriteString(")")
	return b.String(), nil
}

func parseS3Endpoint(raw string) (hostPort string, useSSL bool) {
	ep := strings.TrimSpace(raw)
	if ep == "" {
		return "", true
	}
	lower := strings.ToLower(ep)
	switch {
	case strings.HasPrefix(lower, "http://"):
		useSSL = false
		ep = ep[len("http://"):]
	case strings.HasPrefix(lower, "https://"):
		useSSL = true
		ep = ep[len("https://"):]
	default:
		useSSL = true
	}
	ep = strings.TrimRight(ep, "/")
	return ep, useSSL
}

func serviceTimeClauses(spec signalSpec, params QueryParams) ([]string, []any) {
	var conds []string
	var args []any

	if params.Service != "" {
		conds = append(conds, "service_name = ?")
		args = append(args, params.Service)
	}
	switch {
	case params.TaggedServices == nil:
	case len(params.TaggedServices) == 0:
		conds = append(conds, "FALSE")
	default:
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(params.TaggedServices)), ",")
		conds = append(conds, "service_name IN ("+placeholders+")")
		for _, name := range params.TaggedServices {
			args = append(args, name)
		}
	}
	if !params.Start.IsZero() {
		conds = append(conds, spec.tsCol+" >= ?")
		args = append(args, params.Start.UTC().Truncate(time.Microsecond))
	}
	if !params.End.IsZero() {
		conds = append(conds, spec.tsCol+" <= ?")
		args = append(args, params.End.UTC().Truncate(time.Microsecond))
	}

	return conds, args
}

func signalFilterClauses(signal ingest.Signal, spec signalSpec, params QueryParams) ([]string, []any) {
	conds, args := serviceTimeClauses(spec, params)
	switch signal {
	case ingest.SignalTraces:
		if params.TraceID != "" {
			conds = append(conds, "trace_id = ?")
			args = append(args, params.TraceID)
		}
		if params.Operation != "" {
			conds = append(conds, "name = ?")
			args = append(args, params.Operation)
		}
	case ingest.SignalMetrics:
		if params.MetricName != "" {
			conds = append(conds, "name = ?")
			args = append(args, params.MetricName)
		}
	case ingest.SignalLogs:
		if severities := NormalizeSeverities(params.Severities); len(severities) > 0 {
			placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(severities)), ", ")
			conds = append(conds, "UPPER(severity) IN ("+placeholders+")")
			for _, severity := range severities {
				args = append(args, severity)
			}
		}
		if params.TraceID != "" {
			conds = append(conds, "trace_id = ?")
			args = append(args, params.TraceID)
		}
		if params.SpanID != "" {
			conds = append(conds, "span_id = ?")
			args = append(args, params.SpanID)
		}
		if params.BodySearch != "" {
			conds = append(conds, "strpos(lower(body), lower(?)) > 0")
			args = append(args, params.BodySearch)
		}
		if params.EventName != "" {
			conds = append(conds, "event_name = ?")
			args = append(args, params.EventName)
		}
		if params.AttributeKey != "" {
			pathBytes, _ := json.Marshal(params.AttributeKey)
			conds = append(conds, "json_extract_string(attributes, ?) = ?")
			args = append(args, "$."+string(pathBytes), params.AttributeValue)
		}
	}
	return conds, args
}

func formatTimestampLiteral(t time.Time) string {
	return fmt.Sprintf("TIMESTAMP '%s'", t.UTC().Format("2006-01-02 15:04:05.000000"))
}

func escapeDuckDBString(s string) (string, error) {
	if strings.ContainsRune(s, '\x00') {
		return "", errors.New("path contains NUL byte")
	}
	return strings.ReplaceAll(s, "'", "''"), nil
}

func encodeAttributes(attrs map[string]string) (string, error) {
	if len(attrs) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(attrs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeAttributes(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil, nil
	}
	var attrs map[string]string
	if err := json.Unmarshal([]byte(trimmed), &attrs); err != nil {
		return nil, err
	}
	if len(attrs) == 0 {
		return nil, nil
	}
	return attrs, nil
}

func nullableTimeValue(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func encodeJSONSlice[T any](items []T) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeSpanEvents(raw string) ([]ingest.SpanEvent, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, nil
	}
	var events []ingest.SpanEvent
	if err := json.Unmarshal([]byte(trimmed), &events); err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}
	for i := range events {
		events[i].Timestamp = events[i].Timestamp.UTC()
	}
	return events, nil
}

func decodeSpanLinks(raw string) ([]ingest.SpanLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, nil
	}
	var links []ingest.SpanLink
	if err := json.Unmarshal([]byte(trimmed), &links); err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return nil, nil
	}
	return links, nil
}

func encodeHistogram(h *ingest.HistogramData) (string, error) {
	if h == nil {
		return "", nil
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeHistogram(raw, metricType string, attrs map[string]string) (*ingest.HistogramData, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		if metricType != "summary" {
			return nil, nil
		}
		return legacySummaryHistogram(attrs), nil
	}
	var h ingest.HistogramData
	if err := json.Unmarshal([]byte(trimmed), &h); err != nil {
		return nil, err
	}
	if h.Kind == "" {
		h.Kind = inferHistogramKind(&h, metricType)
	}
	return &h, nil
}

func inferHistogramKind(h *ingest.HistogramData, metricType string) ingest.HistogramKind {
	switch metricType {
	case "exponential_histogram":
		return ingest.HistogramKindOTLPExponential
	case "summary":
		return ingest.HistogramKindOTLPSummary
	}
	switch h.BucketMapping {
	case "datadog.ddsketch":
		return ingest.HistogramKindDatadogDDSketch
	case "datadog.gkarray":
		return ingest.HistogramKindDatadogGKArray
	case "":
	default:
		if len(h.BucketKeys) > 0 || len(h.BucketValues) > 0 {
			return ingest.HistogramKindRawBounded
		}
	}
	if h.Positive != nil || h.Negative != nil {
		return ingest.HistogramKindOTLPExponential
	}
	if h.ExplicitBounds != nil || h.BucketCounts != nil {
		return ingest.HistogramKindOTLPExplicit
	}
	return ingest.HistogramKindLegacyTotals
}

func legacySummaryHistogram(attrs map[string]string) *ingest.HistogramData {
	if attrs == nil {
		return nil
	}
	rawCount, hasCount := attrs["summary.count"]
	_, hasSum := attrs["summary.sum"]
	quantiles := []ingest.QuantileValue{}
	for key, rawValue := range attrs {
		quantileText, ok := strings.CutPrefix(key, "summary.quantile.")
		if !ok {
			continue
		}
		quantile, err := strconv.ParseFloat(quantileText, 64)
		if err != nil {
			continue
		}
		value, err := strconv.ParseFloat(rawValue, 64)
		if err != nil {
			continue
		}
		quantiles = append(quantiles, ingest.QuantileValue{Quantile: quantile, Value: value})
	}
	if !hasCount && !hasSum && len(quantiles) == 0 {
		return nil
	}
	h := &ingest.HistogramData{Kind: ingest.HistogramKindOTLPSummary, QuantileValues: quantiles}
	if hasCount {
		if count, err := strconv.ParseUint(rawCount, 10, 64); err == nil {
			h.Count = count
		}
	}
	if rawSum, ok := attrs["summary.sum"]; ok {
		if sum, err := strconv.ParseFloat(rawSum, 64); err == nil {
			h.Sum = &sum
		}
	}
	sort.Slice(h.QuantileValues, func(i, j int) bool {
		return h.QuantileValues[i].Quantile < h.QuantileValues[j].Quantile
	})
	return h
}

func normalizeLimit(limit, def int) int {
	if limit <= 0 {
		return def
	}
	return limit
}

var ErrInvalidTraceCursor = errors.New("invalid trace cursor")

type traceCursor struct {
	StartTime time.Time `json:"start_time"`
	TraceID   string    `json:"trace_id"`
}

func encodeTraceCursor(summary TraceSummary) string {
	payload, err := json.Marshal(traceCursor{
		StartTime: summary.StartTime.UTC(),
		TraceID:   summary.TraceID,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeTraceCursor(raw string) (traceCursor, error) {
	if strings.TrimSpace(raw) == "" {
		return traceCursor{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return traceCursor{}, ErrInvalidTraceCursor
	}
	var cursor traceCursor
	if err := json.Unmarshal(payload, &cursor); err != nil ||
		cursor.StartTime.IsZero() ||
		strings.TrimSpace(cursor.TraceID) == "" {
		return traceCursor{}, ErrInvalidTraceCursor
	}
	cursor.StartTime = cursor.StartTime.UTC()
	return cursor, nil
}

var ErrInvalidLogCursor = errors.New("invalid log cursor")

type logCursor struct {
	Timestamp        time.Time `json:"timestamp"`
	Sequence         uint64    `json:"sequence"`
	ID               string    `json:"id"`
	SnapshotSequence uint64    `json:"snapshot_sequence"`
	SearchHash       string    `json:"search_hash"`
}

type logSearchFingerprint struct {
	Service        string
	TaggedServices []string
	Start          string
	End            string
	TraceID        string
	SpanID         string
	Severities     []string
	BodySearch     string
	EventName      string
	AttributeKey   string
	AttributeValue string
}

func hashLogSearch(params QueryParams) string {
	tags := slices.Clone(params.TaggedServices)
	if tags != nil {
		slices.Sort(tags)
	}
	fingerprint := logSearchFingerprint{
		Service:        params.Service,
		TaggedServices: tags,
		TraceID:        params.TraceID,
		SpanID:         params.SpanID,
		Severities:     NormalizeSeverities(params.Severities),
		BodySearch:     params.BodySearch,
		EventName:      params.EventName,
		AttributeKey:   params.AttributeKey,
		AttributeValue: params.AttributeValue,
	}
	if !params.Start.IsZero() {
		fingerprint.Start = params.Start.UTC().Format(time.RFC3339Nano)
	}
	if !params.End.IsZero() {
		fingerprint.End = params.End.UTC().Format(time.RFC3339Nano)
	}
	payload, _ := json.Marshal(fingerprint)
	return fmt.Sprintf("%x", sha256.Sum256(payload))
}

func encodeLogCursor(log ingest.LogRecord, snapshot uint64, params QueryParams) string {
	payload, err := json.Marshal(logCursor{
		Timestamp:        log.Timestamp.UTC(),
		Sequence:         log.Sequence,
		ID:               log.ID,
		SnapshotSequence: snapshot,
		SearchHash:       hashLogSearch(params),
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeLogCursor(raw string, params QueryParams) (logCursor, error) {
	if strings.TrimSpace(raw) == "" {
		return logCursor{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return logCursor{}, ErrInvalidLogCursor
	}
	var cursor logCursor
	if err := json.Unmarshal(payload, &cursor); err != nil ||
		cursor.Timestamp.IsZero() ||
		cursor.ID == "" ||
		cursor.SearchHash != hashLogSearch(params) {
		return logCursor{}, ErrInvalidLogCursor
	}
	cursor.Timestamp = cursor.Timestamp.UTC()
	return cursor, nil
}

// severityRank orders the standard levels by OpenTelemetry severity so a
// normalized set reads TRACE, DEBUG, INFO, WARN, ERROR, FATAL; custom values
// follow alphabetically.
var severityRank = map[string]int{"TRACE": 1, "DEBUG": 2, "INFO": 3, "WARN": 4, "ERROR": 5, "FATAL": 6}

// NormalizeSeverities trims, upper-cases, deduplicates and orders severity
// values. Empty values are dropped; nil is returned for an empty set.
func NormalizeSeverities(values []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := strings.ToUpper(strings.TrimSpace(value))
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	slices.SortFunc(out, func(a, b string) int {
		ra, rb := severityRank[a], severityRank[b]
		switch {
		case ra != 0 && rb != 0:
			return ra - rb
		case ra != 0:
			return -1
		case rb != 0:
			return 1
		}
		return strings.Compare(a, b)
	})
	return out
}

// matchesSeverity reports whether severity is in the normalized set; an
// empty set matches everything.
func matchesSeverity(severity string, severities []string) bool {
	if len(severities) == 0 {
		return true
	}
	return slices.Contains(severities, strings.ToUpper(severity))
}
