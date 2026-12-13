package query

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

const (
	// TraceSearchDefaultWindow bounds searches when start and end are omitted.
	TraceSearchDefaultWindow = 24 * time.Hour
	// TraceSearchMaxWindow prevents an explicitly supplied range from scanning
	// an arbitrary amount of retained history.
	TraceSearchMaxWindow = 30 * 24 * time.Hour
	// TraceSearchDefaultPageSize and TraceSearchMaxPageSize are trace counts,
	// not span counts.
	TraceSearchDefaultPageSize = 100
	TraceSearchMaxPageSize     = 200
	// TraceDetailDefaultLimit and TraceDetailMaxLimit bound the number of spans
	// returned for one trace.
	TraceDetailDefaultLimit = 100
	TraceDetailMaxLimit     = 1000
	// TraceDetailRecentWindow is searched first when a detail request carries
	// no start/end hint, before falling back to all retained data.
	TraceDetailRecentWindow = 24 * time.Hour
)

// TraceSearchRequest documents GET /api/v1/traces/search query parameters.
// RFC3339 timestamps or Unix seconds are accepted and normalized to UTC.
// A missing start or end selects TraceSearchDefaultWindow ending at end (or
// the server's current UTC time). min_elapsed_ms and max_elapsed_ms are
// inclusive milliseconds; error accepts true or false.
type TraceSearchRequest struct {
	Start        *time.Time
	End          *time.Time
	Service      string
	Operation    string
	Tags         []string
	Error        *bool
	MinElapsedMs *float64
	MaxElapsedMs *float64
	Limit        int
	Cursor       string
}

// TraceSearchResponse is one trace-summary page. Traces are sorted by
// start_time descending and trace_id ascending. next_cursor is omitted on the
// final page; clients must treat it as opaque.
type TraceSearchResponse = storage.TraceSearchResult

// TraceDetailResponse is returned by GET /api/v1/traces/{trace_id}. Timestamps
// are RFC3339Nano UTC, duration_ms and elapsed_ms are milliseconds, count is
// the returned span count, and truncated reports omitted retained spans.
type TraceDetailResponse struct {
	TraceID   string               `json:"trace_id"`
	Summary   storage.TraceSummary `json:"summary"`
	Spans     []ingest.Span        `json:"spans"`
	Count     int                  `json:"count"`
	Truncated bool                 `json:"truncated"`
}

// HandleTraceSearch serves grouped trace summaries with candidate-span filters
// and trace-level error and elapsed filters.
func (a *API) HandleTraceSearch(w http.ResponseWriter, r *http.Request) {
	params, _, ok := a.queryParams(w, r, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, err := parseTraceLimit(q.Get("limit"), TraceSearchDefaultPageSize, TraceSearchMaxPageSize, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	params.Limit = limit

	now := time.Now()
	if a.nowFunc != nil {
		now = a.nowFunc()
	}
	now = now.UTC()
	if params.End.IsZero() {
		params.End = now
	}
	if params.Start.IsZero() {
		params.Start = params.End.Add(-TraceSearchDefaultWindow)
	}
	if params.End.Before(params.Start) {
		writeError(w, http.StatusBadRequest, "invalid time range: end must not be before start")
		return
	}
	if params.End.Sub(params.Start) > TraceSearchMaxWindow {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid time range: window must not exceed %s", TraceSearchMaxWindow))
		return
	}

	hasError, err := parseOptionalBool(q.Get("error"), "error")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	minElapsed, err := parseOptionalElapsed(q.Get("min_elapsed_ms"), "min_elapsed_ms")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	maxElapsed, err := parseOptionalElapsed(q.Get("max_elapsed_ms"), "max_elapsed_ms")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if minElapsed != nil && maxElapsed != nil && *minElapsed > *maxElapsed {
		writeError(w, http.StatusBadRequest, "invalid elapsed range: min_elapsed_ms must not exceed max_elapsed_ms")
		return
	}
	params.HasError = hasError
	params.MinElapsedMs = minElapsed
	params.MaxElapsedMs = maxElapsed

	result, err := a.engine.QueryTraces(r.Context(), params)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidTraceCursor) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		storageReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, TraceSearchResponse(result))
}

// HandleTraceDetail returns the complete retained trace up to limit, without
// applying list/search filters to the selected trace. Optional start and end
// query parameters hint where the trace lives (for example its summary
// start_time) and only narrow the lookup; a miss falls back to all data.
func (a *API) HandleTraceDetail(w http.ResponseWriter, r *http.Request) {
	traceID, err := canonicalTraceID(r.PathValue("trace_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query string")
		return
	}
	limit, err := parseTraceLimit(q.Get("limit"), TraceDetailDefaultLimit, TraceDetailMaxLimit, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	hintStart, err := parseTimestampParam(q.Get("start"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid start: "+err.Error())
		return
	}
	hintEnd, err := parseTimestampParam(q.Get("end"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid end: "+err.Error())
		return
	}
	if !hintStart.IsZero() && !hintEnd.IsZero() && hintEnd.Before(hintStart) {
		writeError(w, http.StatusBadRequest, "invalid time range: end must not be before start")
		return
	}

	detail, window, err := a.findTrace(r, traceID, limit, hintStart, hintEnd)
	if err != nil {
		storageReadError(w, err)
		return
	}
	if len(detail.Spans) == 0 {
		writeError(w, http.StatusNotFound, "trace not found")
		return
	}
	// Bound the summary by the spans just read so it prunes the same files;
	// a truncated read does not know the trace's last span, so it keeps the
	// lookup window's end (open when the lookup was unbounded).
	summaryEnd := detail.Spans[len(detail.Spans)-1].StartTime
	if detail.Truncated {
		summaryEnd = window.End
	}
	summaryPage, err := a.engine.QueryTraces(r.Context(), storage.QueryParams{
		TraceID: traceID,
		Start:   detail.Spans[0].StartTime,
		End:     summaryEnd,
		Limit:   1,
	})
	if err != nil {
		storageReadError(w, err)
		return
	}
	if len(summaryPage.Traces) == 0 {
		writeError(w, http.StatusNotFound, "trace not found")
		return
	}

	writeJSON(w, http.StatusOK, TraceDetailResponse{
		TraceID:   traceID,
		Summary:   summaryPage.Traces[0],
		Spans:     detail.Spans,
		Count:     len(detail.Spans),
		Truncated: detail.Truncated,
	})
}

// findTrace reads one trace from the narrowest window likely to hold it, so
// the lookup prunes span files by time instead of opening every retained file:
// the caller's start/end hint (padded by TraceSpanWindowPadding), otherwise the
// last TraceDetailRecentWindow. If that finds nothing it falls back to an
// unbounded read, so a wrong hint or an old trace is still found.
func (a *API) findTrace(r *http.Request, traceID string, limit int, hintStart, hintEnd time.Time) (storage.TraceDetailResult, storage.TraceDetailParams, error) {
	pad := storage.TraceSpanWindowPadding
	first := storage.TraceDetailParams{TraceID: traceID, Limit: limit}
	switch {
	case !hintStart.IsZero() || !hintEnd.IsZero():
		if hintStart.IsZero() {
			hintStart = hintEnd
		}
		if hintEnd.IsZero() {
			hintEnd = hintStart
		}
		first.Start, first.End = hintStart.Add(-pad), hintEnd.Add(pad)
	default:
		now := time.Now()
		if a.nowFunc != nil {
			now = a.nowFunc()
		}
		now = now.UTC()
		first.Start, first.End = now.Add(-TraceDetailRecentWindow-pad), now.Add(pad)
	}
	detail, err := a.engine.QueryTrace(r.Context(), first)
	if err != nil || len(detail.Spans) > 0 {
		return detail, first, err
	}
	unbounded := storage.TraceDetailParams{TraceID: traceID, Limit: limit}
	detail, err = a.engine.QueryTrace(r.Context(), unbounded)
	return detail, unbounded, err
}

func canonicalTraceID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	decoded, err := hex.DecodeString(id)
	if err != nil || len(id) != 32 || len(decoded) != 16 {
		return "", fmt.Errorf("invalid trace_id %q: expected 32 hexadecimal characters", raw)
	}

	allZero := true
	for _, b := range decoded {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", errors.New("invalid trace_id: all-zero trace IDs are not valid")
	}
	return strings.ToLower(id), nil
}

func canonicalSpanID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	decoded, err := hex.DecodeString(id)
	if err != nil || len(id) != 16 || len(decoded) != 8 {
		return "", fmt.Errorf("invalid span_id %q: expected 16 hexadecimal characters", raw)
	}
	for _, b := range decoded {
		if b != 0 {
			return strings.ToLower(id), nil
		}
	}
	return "", errors.New("invalid span_id: all-zero span IDs are not valid")
}

func parseTraceLimit(raw string, def, max int, name string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("invalid %s %q: must be a positive integer", name, raw)
	}
	if value > max {
		return 0, fmt.Errorf("invalid %s %q: maximum is %d", name, raw, max)
	}
	return value, nil
}

func parseOptionalBool(raw, name string) (*bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var value bool
	switch strings.ToLower(trimmed) {
	case "true":
		value = true
	case "false":
		value = false
	default:
		return nil, fmt.Errorf("invalid %s %q: expected true or false", name, raw)
	}
	return &value, nil
}

func parseOptionalElapsed(raw, name string) (*float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("invalid %s %q: must be a non-negative finite number of milliseconds", name, raw)
	}
	return &value, nil
}
