package query

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/storage"
)

// IngestStatsProvider supplies live ingest buffer and flush counters.
type IngestStatsProvider interface {
	Stats() ingest.Stats
}

// API exposes read-only REST endpoints for the React + uPlot dashboard.
type API struct {
	engine    storage.Engine
	s3Enabled bool
	stats     IngestStatsProvider
}

// NewAPI creates a Query API backed by the storage Engine.
func NewAPI(engine storage.Engine, s3Enabled bool) *API {
	return &API{
		engine:    engine,
		s3Enabled: s3Enabled,
	}
}

// SetIngestStats attaches an IngestStatsProvider exposed on /api/v1/health and /api/v1/stats.
func (a *API) SetIngestStats(provider IngestStatsProvider) {
	a.stats = provider
}

func (a *API) HandleHealth(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"status":    "ok",
		"service":   "duckparq",
		"s3Enabled": a.s3Enabled,
		"timestamp": time.Now().UTC(),
	}
	if a.stats != nil {
		payload["ingest"] = a.stats.Stats()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (a *API) HandleStats(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"status":    "ok",
		"service":   "duckparq",
		"s3Enabled": a.s3Enabled,
		"timestamp": time.Now().UTC(),
	}
	if a.stats != nil {
		payload["ingest"] = a.stats.Stats()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (a *API) HandleServices(w http.ResponseWriter, r *http.Request) {
	services, err := a.engine.Services(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"services": services,
	})
}

func (a *API) HandleTraces(w http.ResponseWriter, r *http.Request) {
	params := parseParams(r)
	spans, err := a.engine.QuerySpans(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spans": spans,
		"count": len(spans),
	})
}

func (a *API) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	params := parseParams(r)
	metrics, err := a.engine.QueryMetrics(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"metrics": metrics,
		"count":   len(metrics),
	})
}

func (a *API) HandleLogs(w http.ResponseWriter, r *http.Request) {
	params := parseParams(r)
	logs, err := a.engine.QueryLogs(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logs":  logs,
		"count": len(logs),
	})
}

func parseParams(r *http.Request) storage.QueryParams {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	return storage.QueryParams{
		Service: q.Get("service"),
		Limit:   limit,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
