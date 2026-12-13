package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

// MemoryStubEngine is a lightweight in-memory Engine implementation kept for
// fast unit tests that do not require embedded DuckDB persistence.
type MemoryStubEngine struct {
	mu              sync.RWMutex
	spans           []ingest.Span
	metrics         []ingest.MetricPoint
	logs            []ingest.LogRecord
	nextLogSequence uint64
}

// NewMemoryStubEngine creates a new in-memory stub Engine.
func NewMemoryStubEngine() *MemoryStubEngine {
	return &MemoryStubEngine{}
}

// FlushBatch satisfies ingest.Flusher by writing buffered signals into storage.
func (e *MemoryStubEngine) FlushBatch(ctx context.Context, batch ingest.Batch) error {
	if err := e.InsertSpans(ctx, batch.Spans); err != nil {
		return err
	}
	if err := e.InsertMetrics(ctx, batch.Metrics); err != nil {
		return err
	}
	return e.InsertLogs(ctx, batch.Logs)
}

func (e *MemoryStubEngine) InsertSpans(_ context.Context, spans []ingest.Span) error {
	if len(spans) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.spans = append(e.spans, spans...)
	return nil
}

func (e *MemoryStubEngine) InsertMetrics(_ context.Context, metrics []ingest.MetricPoint) error {
	if len(metrics) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.metrics = append(e.metrics, metrics...)
	return nil
}

func (e *MemoryStubEngine) InsertLogs(_ context.Context, logs []ingest.LogRecord) error {
	if len(logs) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, log := range logs {
		if log.Sequence == 0 {
			e.nextLogSequence++
			log.Sequence = e.nextLogSequence
		} else if log.Sequence > e.nextLogSequence {
			e.nextLogSequence = log.Sequence
		}
		if log.ID == "" {
			log.ID = fmt.Sprintf("%020d", log.Sequence)
		}
		e.logs = append(e.logs, log)
	}
	return nil
}

func (e *MemoryStubEngine) Services(ctx context.Context) ([]string, error) {
	return e.ServicesWithParams(ctx, QueryParams{})
}

func (e *MemoryStubEngine) ServicesWithParams(ctx context.Context, params QueryParams) ([]string, error) {
	return serviceNames(e.ServiceLastSeen(ctx, params))
}

func (e *MemoryStubEngine) ServiceLastSeen(_ context.Context, params QueryParams) (map[string]time.Time, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	seen := map[string]time.Time{}
	record := func(service string, ts time.Time) {
		if service == "" || !params.MatchesService(service) || !withinTimeRange(ts, params.Start, params.End) {
			return
		}
		if prev, ok := seen[service]; !ok || ts.After(prev) {
			seen[service] = ts.UTC()
		}
	}
	for _, s := range e.spans {
		record(s.ServiceName, s.StartTime)
	}
	for _, m := range e.metrics {
		record(m.ServiceName, m.Timestamp)
	}
	for _, l := range e.logs {
		record(l.ServiceName, l.Timestamp)
	}
	return seen, nil
}

func (e *MemoryStubEngine) QuerySpans(_ context.Context, params QueryParams) ([]ingest.Span, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 100)
	out := make([]ingest.Span, 0, min(limit, len(e.spans)))
	for _, s := range e.spans {
		if !params.MatchesService(s.ServiceName) {
			continue
		}
		if params.TraceID != "" && s.TraceID != params.TraceID {
			continue
		}
		if params.Operation != "" && s.Name != params.Operation {
			continue
		}
		if !withinTimeRange(s.StartTime, params.Start, params.End) {
			continue
		}
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *MemoryStubEngine) QueryTraces(_ context.Context, params QueryParams) (TraceSearchResult, error) {
	cursor, err := decodeTraceCursor(params.Cursor)
	if err != nil {
		return TraceSearchResult{}, err
	}

	e.mu.RLock()
	allSpans := append([]ingest.Span(nil), e.spans...)
	unique := deduplicateSpans(e.spans)
	e.mu.RUnlock()

	candidates := make(map[string]struct{})
	for _, span := range allSpans {
		if !params.MatchesService(span.ServiceName) {
			continue
		}
		if params.TraceID != "" && span.TraceID != params.TraceID {
			continue
		}
		if params.Operation != "" && span.Name != params.Operation {
			continue
		}
		if withinTimeRange(span.StartTime, params.Start, params.End) {
			candidates[span.TraceID] = struct{}{}
		}
	}

	var spanStart, spanEnd time.Time
	if !params.Start.IsZero() {
		spanStart = params.Start.Add(-TraceSpanWindowPadding)
	}
	if !params.End.IsZero() {
		spanEnd = params.End.Add(TraceSpanWindowPadding)
	}
	byTrace := make(map[string][]ingest.Span)
	for _, span := range unique {
		if !withinTimeRange(span.StartTime, spanStart, spanEnd) {
			continue
		}
		if _, ok := candidates[span.TraceID]; ok {
			byTrace[span.TraceID] = append(byTrace[span.TraceID], span)
		}
	}

	summaries := make([]TraceSummary, 0, len(byTrace))
	for _, spans := range byTrace {
		summaries = append(summaries, summarizeTrace(spans))
	}
	sort.Slice(summaries, func(i, j int) bool {
		if !summaries[i].StartTime.Equal(summaries[j].StartTime) {
			return summaries[i].StartTime.After(summaries[j].StartTime)
		}
		return summaries[i].TraceID < summaries[j].TraceID
	})

	filtered := summaries[:0]
	for _, summary := range summaries {
		if !cursor.StartTime.IsZero() &&
			(summary.StartTime.After(cursor.StartTime) ||
				(summary.StartTime.Equal(cursor.StartTime) && summary.TraceID <= cursor.TraceID)) {
			continue
		}
		if params.HasError != nil && (summary.ErrorCount > 0) != *params.HasError {
			continue
		}
		if params.MinElapsedMs != nil && summary.ElapsedMs < *params.MinElapsedMs {
			continue
		}
		if params.MaxElapsedMs != nil && summary.ElapsedMs > *params.MaxElapsedMs {
			continue
		}
		filtered = append(filtered, summary)
	}

	limit := normalizeLimit(params.Limit, 100)
	result := TraceSearchResult{Traces: filtered}
	if len(filtered) > limit {
		result.Traces = filtered[:limit]
		result.NextCursor = encodeTraceCursor(result.Traces[len(result.Traces)-1])
	}
	return result, nil
}

func (e *MemoryStubEngine) QueryTrace(_ context.Context, params TraceDetailParams) (TraceDetailResult, error) {
	e.mu.RLock()
	unique := deduplicateSpans(e.spans)
	e.mu.RUnlock()

	traceID := params.TraceID
	limit := normalizeLimit(params.Limit, 100)
	spans := make([]ingest.Span, 0)
	for _, span := range unique {
		if span.TraceID == traceID && withinTimeRange(span.StartTime, params.Start, params.End) {
			spans = append(spans, span)
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		return spanLess(spans[i], spans[j])
	})

	result := TraceDetailResult{TraceID: traceID, Spans: spans}
	if len(spans) > limit {
		result.Spans = spans[:limit]
		result.Truncated = true
	}
	return result, nil
}

func deduplicateSpans(spans []ingest.Span) []ingest.Span {
	unique := make(map[string]ingest.Span, len(spans))
	for _, span := range spans {
		key := span.TraceID + "\x00" + span.SpanID
		existing, ok := unique[key]
		if !ok || duplicateSpanLess(span, existing) {
			unique[key] = span
		}
	}
	out := make([]ingest.Span, 0, len(unique))
	for _, span := range unique {
		span.StartTime = span.StartTime.UTC()
		span.EndTime = span.EndTime.UTC()
		out = append(out, span)
	}
	return out
}

func duplicateSpanLess(left, right ingest.Span) bool {
	lKey := []string{
		left.StartTime.UTC().Format(time.RFC3339Nano),
		left.EndTime.UTC().Format(time.RFC3339Nano),
		left.ParentSpanID,
		left.ServiceName,
		left.Name,
		left.Kind,
		spanCanonicalKey(left),
	}
	rKey := []string{
		right.StartTime.UTC().Format(time.RFC3339Nano),
		right.EndTime.UTC().Format(time.RFC3339Nano),
		right.ParentSpanID,
		right.ServiceName,
		right.Name,
		right.Kind,
		spanCanonicalKey(right),
	}
	for i := range lKey {
		if lKey[i] != rKey[i] {
			return lKey[i] < rKey[i]
		}
	}
	return false
}

func summarizeTrace(spans []ingest.Span) TraceSummary {
	services := make(map[string]struct{})
	var summary TraceSummary
	for i, span := range spans {
		if i == 0 || span.StartTime.Before(summary.StartTime) {
			summary.StartTime = span.StartTime
		}
		if i == 0 || span.EndTime.After(summary.EndTime) {
			summary.EndTime = span.EndTime
		}
		services[span.ServiceName] = struct{}{}
		if strings.EqualFold(span.StatusCode, "ERROR") {
			summary.ErrorCount++
		}
	}
	summary.TraceID = spans[0].TraceID
	summary.ElapsedMs = float64(summary.EndTime.Sub(summary.StartTime)) / float64(time.Millisecond)
	summary.SpanCount = len(spans)
	summary.ServiceCount = len(services)

	roots := make([]ingest.Span, 0)
	for _, span := range spans {
		if span.ParentSpanID == "" {
			roots = append(roots, span)
		}
	}
	representatives := roots
	switch len(roots) {
	case 0:
		summary.RootCondition = TraceRootMissing
		representatives = spans
	case 1:
		summary.RootCondition = TraceRootSingle
	default:
		summary.RootCondition = TraceRootMultiple
	}
	sort.Slice(representatives, func(i, j int) bool {
		return spanLess(representatives[i], representatives[j])
	})
	root := representatives[0]
	summary.RootSpanID = root.SpanID
	summary.RootService = root.ServiceName
	summary.RootOperation = root.Name
	return summary
}

func spanLess(left, right ingest.Span) bool {
	if !left.StartTime.Equal(right.StartTime) {
		return left.StartTime.Before(right.StartTime)
	}
	if left.SpanID != right.SpanID {
		return left.SpanID < right.SpanID
	}
	return spanCanonicalKey(left) < spanCanonicalKey(right)
}

func spanCanonicalKey(span ingest.Span) string {
	raw, _ := json.Marshal(span)
	return string(raw)
}

func (e *MemoryStubEngine) QueryMetrics(_ context.Context, params QueryParams) ([]ingest.MetricPoint, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	limit := normalizeLimit(params.Limit, 500)
	out := make([]ingest.MetricPoint, 0, min(limit, len(e.metrics)))
	for _, m := range e.metrics {
		if !params.MatchesService(m.ServiceName) {
			continue
		}
		if params.MetricName != "" && m.Name != params.MetricName {
			continue
		}
		if !withinTimeRange(m.Timestamp, params.Start, params.End) {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (e *MemoryStubEngine) DiscoverMetrics(ctx context.Context, params MetricDiscoveryParams) (MetricDiscoveryResult, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	points := make([]ingest.MetricPoint, 0)
	taggedServices := make(map[string]struct{}, len(params.TaggedServices))
	for _, service := range params.TaggedServices {
		taggedServices[service] = struct{}{}
	}
	for _, point := range e.metrics {
		if err := ctx.Err(); err != nil {
			return MetricDiscoveryResult{}, err
		}
		if metricMatchesDiscovery(point, params, taggedServices) {
			points = append(points, point)
			if len(points) > maxQueryRows {
				return MetricDiscoveryResult{}, ErrQueryRowLimit
			}
		}
	}
	return buildMetricDiscovery(ctx, points, params)
}

func (e *MemoryStubEngine) QueryLogs(_ context.Context, params QueryParams) ([]ingest.LogRecord, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	params.Cursor = ""
	result, err := e.searchLogsLocked(params, e.nextLogSequence)
	return result.Logs, err
}

func (e *MemoryStubEngine) SearchLogs(_ context.Context, params QueryParams) (LogSearchResult, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.searchLogsLocked(params, e.nextLogSequence)
}

func (e *MemoryStubEngine) searchLogsLocked(params QueryParams, latestSequence uint64) (LogSearchResult, error) {
	cursor, err := decodeLogCursor(params.Cursor, params)
	if err != nil {
		return LogSearchResult{}, err
	}
	snapshot := cursor.SnapshotSequence
	if params.Cursor == "" {
		snapshot = latestSequence
	}
	params.Severities = NormalizeSeverities(params.Severities)

	matches := make([]ingest.LogRecord, 0, len(e.logs))
	for _, log := range e.logs {
		if log.Sequence > snapshot || !matchesLog(log, params) || logAfterCursor(log, cursor) {
			continue
		}
		matches = append(matches, log)
	}
	sort.Slice(matches, func(i, j int) bool {
		return logNewer(matches[i], matches[j])
	})

	limit := normalizeLimit(params.Limit, 200)
	result := LogSearchResult{Logs: matches}
	if len(matches) > limit {
		result.Logs = matches[:limit]
		result.NextCursor = encodeLogCursor(result.Logs[len(result.Logs)-1], snapshot, params)
	}
	return result, nil
}

func withinTimeRange(ts, start, end time.Time) bool {
	utc := ts.UTC()
	if !start.IsZero() && utc.Before(start.UTC()) {
		return false
	}
	if !end.IsZero() && utc.After(end.UTC()) {
		return false
	}
	return true
}

func matchesLog(log ingest.LogRecord, params QueryParams) bool {
	if !params.MatchesService(log.ServiceName) ||
		!matchesSeverity(log.Severity, params.Severities) ||
		(params.TraceID != "" && log.TraceID != params.TraceID) ||
		(params.SpanID != "" && log.SpanID != params.SpanID) ||
		(params.EventName != "" && log.EventName != params.EventName) ||
		(params.BodySearch != "" && !strings.Contains(strings.ToLower(log.Body), strings.ToLower(params.BodySearch))) ||
		!withinTimeRange(log.Timestamp, params.Start, params.End) {
		return false
	}
	return params.AttributeKey == "" || log.Attributes[params.AttributeKey] == params.AttributeValue
}

func logNewer(left, right ingest.LogRecord) bool {
	if !left.Timestamp.Equal(right.Timestamp) {
		return left.Timestamp.After(right.Timestamp)
	}
	if left.Sequence != right.Sequence {
		return left.Sequence > right.Sequence
	}
	return left.ID > right.ID
}

func logAfterCursor(log ingest.LogRecord, cursor logCursor) bool {
	if cursor.Timestamp.IsZero() {
		return false
	}
	if !log.Timestamp.Equal(cursor.Timestamp) {
		return log.Timestamp.After(cursor.Timestamp)
	}
	if log.Sequence != cursor.Sequence {
		return log.Sequence > cursor.Sequence
	}
	return log.ID >= cursor.ID
}

func (e *MemoryStubEngine) Close() error {
	return nil
}
