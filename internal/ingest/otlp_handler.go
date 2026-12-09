package ingest

import (
	"encoding/json"
	"io"
	"net/http"
)

const maxIngestBodyBytes = 16 << 20 // 16 MiB

// OTLPHandler exposes HTTP endpoints for OTLP/HTTP telemetry ingestion
// (/v1/traces, /v1/metrics, /v1/logs).
type OTLPHandler struct {
	buffer *Buffer
}

// NewOTLPHandler creates an OTLPHandler backed by the given in-memory Buffer.
func NewOTLPHandler(buffer *Buffer) *OTLPHandler {
	return &OTLPHandler{buffer: buffer}
}

// HandleTraces accepts OTLP trace export payloads.
func (h *OTLPHandler) HandleTraces(w http.ResponseWriter, r *http.Request) {
	h.handleSignal(w, r, SignalTraces)
}

// HandleMetrics accepts OTLP metric export payloads.
func (h *OTLPHandler) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	h.handleSignal(w, r, SignalMetrics)
}

// HandleLogs accepts OTLP log export payloads.
func (h *OTLPHandler) HandleLogs(w http.ResponseWriter, r *http.Request) {
	h.handleSignal(w, r, SignalLogs)
}

func (h *OTLPHandler) handleSignal(w http.ResponseWriter, r *http.Request, signal Signal) {
	defer r.Body.Close()

	body, err := io.ReadAll(io.LimitReader(r.Body, maxIngestBodyBytes))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	// TODO(phase-1): Decode OTLP protobuf (go.opentelemetry.io/proto/otlp) and
	// OTLP JSON payloads based on Content-Type, then enqueue into h.buffer.
	_ = body
	_ = signal

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":         "accepted",
		"signal":         signal,
		"partialSuccess": map[string]any{},
	})
}
