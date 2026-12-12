package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

func storageReadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "query timed out")
	case errors.Is(err, context.Canceled):
		writeError(w, http.StatusServiceUnavailable, "query canceled")
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

const (
	LogSearchDefaultWindow   = 24 * time.Hour
	LogSearchMaxWindow       = 30 * 24 * time.Hour
	LogSearchDefaultPageSize = 100
	LogSearchMaxPageSize     = 200
)

// IngestStatsProvider supplies live ingest buffer and flush counters.
type IngestStatsProvider interface {
	Stats() ingest.Stats
}

type PoolStatsProvider interface {
	PoolStats() diagnostics.PoolSnapshot
}

type StorageDiagnosticsProvider interface {
	Diagnostics() storage.EngineDiagnostics
}

// API exposes REST endpoints for the React + uPlot dashboard.
type API struct {
	registry  *tags.Registry
	engine    storage.Engine
	s3Enabled bool
	stats     IngestStatsProvider
	pools     map[string]PoolStatsProvider
	storage   StorageDiagnosticsProvider
	nowFunc   func() time.Time
}

// NewAPI creates a Query API backed by the storage Engine.
func NewAPI(engine storage.Engine, s3Enabled bool, registry *tags.Registry) *API {
	return &API{
		registry:  registry,
		engine:    engine,
		s3Enabled: s3Enabled,
		nowFunc:   func() time.Time { return time.Now().UTC() },
		pools:     make(map[string]PoolStatsProvider, 2),
	}
}

// SetIngestStats attaches an IngestStatsProvider exposed on /api/v1/health and /api/v1/stats.
func (a *API) SetIngestStats(provider IngestStatsProvider) {
	a.stats = provider
}

func (a *API) SetPoolStats(name string, provider PoolStatsProvider) {
	if provider != nil {
		a.pools[name] = provider
	}
}

func (a *API) SetStorageDiagnostics(provider StorageDiagnosticsProvider) {
	a.storage = provider
}

func (a *API) HandleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.statusPayload(false))
}

func (a *API) HandleStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.statusPayload(true))
}

func (a *API) statusPayload(includeDiagnostics bool) map[string]any {
	payload := map[string]any{
		"status":    "ok",
		"service":   "duckparq",
		"s3Enabled": a.s3Enabled,
		"timestamp": time.Now().UTC(),
	}
	if a.stats != nil {
		payload["ingest"] = a.stats.Stats()
	}
	if includeDiagnostics {
		pools := make(map[string]diagnostics.PoolSnapshot, len(a.pools))
		for name, provider := range a.pools {
			pools[name] = provider.PoolStats()
		}
		payload["pools"] = pools
		if a.storage != nil {
			payload["storage"] = a.storage.Diagnostics()
		}
	}
	return payload
}

func (a *API) HandleServices(w http.ResponseWriter, r *http.Request) {
	params, registry, ok := a.queryParams(w, r, true)
	if !ok {
		return
	}
	seen, err := a.engine.ServiceLastSeen(r.Context(), params)
	if err != nil {
		writeStorageReadError(w, r, err)
		return
	}
	mergeDone := diagnostics.StartStage(r.Context(), diagnostics.StageMerge)
	all := make(map[string]bool, len(seen))
	for name := range seen {
		all[name] = true
	}

	// Time-bounded discovery only includes services observed in that window.
	if params.Start.IsZero() && params.End.IsZero() {
		names := params.TaggedServices
		if names == nil {
			names = slices.Collect(maps.Keys(registry))
		}
		for _, name := range names {
			if params.Service == "" || name == params.Service {
				all[name] = true
			}
		}
	}
	names := slices.Sorted(maps.Keys(all))
	if names == nil {
		names = []string{}
	}
	details := make([]serviceDetail, 0, len(names))
	for _, name := range names {
		d := serviceDetail{Name: name, Tags: registry[name]}
		if d.Tags == nil {
			d.Tags = map[string]string{}
		}
		if ts, ok := seen[name]; ok {
			d.LastSeen = &ts
		}
		details = append(details, d)
	}
	mergeDone()
	writeTimedJSON(w, r, http.StatusOK, map[string]any{"services": names, "serviceDetails": details})
}

func writeStorageReadError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	message := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		status, message = http.StatusGatewayTimeout, "query timed out"
	case errors.Is(err, context.Canceled):
		status, message = http.StatusServiceUnavailable, "query canceled"
	}
	writeTimedError(w, r, status, message)
}

func writeTimedJSON(w http.ResponseWriter, r *http.Request, status int, payload any) {
	done := diagnostics.StartStage(r.Context(), diagnostics.StageResponse)
	writeJSON(w, status, payload)
	done()
}

func writeTimedError(w http.ResponseWriter, r *http.Request, status int, message string) {
	done := diagnostics.StartStage(r.Context(), diagnostics.StageResponse)
	writeError(w, status, message)
	done()
}

func (a *API) HandleTraces(w http.ResponseWriter, r *http.Request) {
	params, _, ok := a.queryParams(w, r, false)
	if !ok {
		return
	}
	spans, err := a.engine.QuerySpans(r.Context(), params)
	if err != nil {
		storageReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spans": spans,
		"count": len(spans),
	})
}

func (a *API) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	params, _, ok := a.queryParams(w, r, false)
	if !ok {
		return
	}
	metrics, err := a.engine.QueryMetrics(r.Context(), params)
	if err != nil {
		storageReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"metrics": metrics,
		"count":   len(metrics),
	})
}

func (a *API) HandleLogs(w http.ResponseWriter, r *http.Request) {
	params, _, ok := a.queryParams(w, r, false)
	if !ok {
		return
	}
	logs, err := a.engine.QueryLogs(r.Context(), params)
	if err != nil {
		storageReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logs":  logs,
		"count": len(logs),
	})
}

type LogSearchResponse struct {
	Logs       []ingest.LogRecord `json:"logs"`
	Count      int                `json:"count"`
	Start      time.Time          `json:"start"`
	End        time.Time          `json:"end"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

// HandleLogSearch serves a bounded, snapshot-stable page for the Logs explorer.
func (a *API) HandleLogSearch(w http.ResponseWriter, r *http.Request) {
	params, _, ok := a.queryParams(w, r, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, err := parseTraceLimit(q.Get("limit"), LogSearchDefaultPageSize, LogSearchMaxPageSize, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	params.Limit = limit

	now := time.Now().UTC()
	if a.nowFunc != nil {
		now = a.nowFunc().UTC()
	}
	if params.End.IsZero() {
		params.End = now
	}
	if params.Start.IsZero() {
		params.Start = params.End.Add(-LogSearchDefaultWindow)
	}
	if params.End.Before(params.Start) {
		writeError(w, http.StatusBadRequest, "invalid time range: end must not be before start")
		return
	}
	if params.End.Sub(params.Start) > LogSearchMaxWindow {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid time range: window must not exceed %s", LogSearchMaxWindow))
		return
	}
	if params.TraceID != "" {
		params.TraceID, err = canonicalTraceID(params.TraceID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if params.SpanID != "" {
		params.SpanID, err = canonicalSpanID(params.SpanID)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	result, err := a.engine.SearchLogs(r.Context(), params)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidLogCursor) {
			writeError(w, http.StatusBadRequest, "invalid or mismatched log cursor")
			return
		}
		storageReadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, LogSearchResponse{
		Logs:       result.Logs,
		Count:      len(result.Logs),
		Start:      params.Start.UTC(),
		End:        params.End.UTC(),
		NextCursor: result.NextCursor,
	})
}

func parseParams(q url.Values) (storage.QueryParams, error) {

	var limit int
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 0 {
			return storage.QueryParams{}, fmt.Errorf("invalid limit %q: must be a non-negative integer", rawLimit)
		}
		limit = parsed
	}

	start, err := parseTimestampParam(q.Get("start"))
	if err != nil {
		return storage.QueryParams{}, fmt.Errorf("invalid start: %w", err)
	}
	end, err := parseTimestampParam(q.Get("end"))
	if err != nil {
		return storage.QueryParams{}, fmt.Errorf("invalid end: %w", err)
	}
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return storage.QueryParams{}, fmt.Errorf("invalid time range: end (%s) must not be before start (%s)", end.Format(time.RFC3339Nano), start.Format(time.RFC3339Nano))
	}
	attributeKey := strings.TrimSpace(q.Get("attribute_key"))
	attributeValue := q.Get("attribute_value")
	if (attributeKey == "") != (attributeValue == "" && !q.Has("attribute_value")) {
		return storage.QueryParams{}, errors.New("attribute_key and attribute_value must be provided together")
	}
	bodySearch := q.Get("q")
	if bodySearch == "" {
		bodySearch = q.Get("body")
	}

	return storage.QueryParams{
		Service:        q.Get("service"),
		Limit:          limit,
		Start:          start,
		End:            end,
		TraceID:        strings.TrimSpace(q.Get("trace_id")),
		SpanID:         strings.TrimSpace(q.Get("span_id")),
		Operation:      strings.TrimSpace(q.Get("operation")),
		Cursor:         strings.TrimSpace(q.Get("cursor")),
		MetricName:     strings.TrimSpace(q.Get("metric_name")),
		Severities:     storage.NormalizeSeverities(q["severity"]),
		BodySearch:     bodySearch,
		EventName:      strings.TrimSpace(q.Get("event_name")),
		AttributeKey:   attributeKey,
		AttributeValue: attributeValue,
	}, nil
}

func parseTimestampParam(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t.UTC(), nil
	}
	if sec, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return time.Unix(sec, 0).UTC(), nil
	}
	if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		sec := int64(math.Floor(f))
		nsec := int64(math.Round((f - float64(sec)) * 1e9))
		return time.Unix(sec, nsec).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q (expected RFC3339 or Unix seconds)", raw)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
