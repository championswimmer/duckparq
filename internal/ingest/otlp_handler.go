package ingest

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	maxIngestBodyBytes  int64 = 16 << 20 // 16 MiB
	contentTypeProtobuf       = "application/x-protobuf"
	contentTypeJSON           = "application/json"
)

var errPayloadTooLarge = errors.New("request payload exceeds maximum size")

// OTLPHandler exposes HTTP endpoints for OTLP/HTTP telemetry ingestion
// (/v1/traces, /v1/metrics, /v1/logs).
type OTLPHandler struct {
	buffer       *Buffer
	maxBodyBytes int64
}

// NewOTLPHandler creates an OTLPHandler backed by the given in-memory Buffer.
func NewOTLPHandler(buffer *Buffer) *OTLPHandler {
	return &OTLPHandler{
		buffer:       buffer,
		maxBodyBytes: maxIngestBodyBytes,
	}
}

func (h *OTLPHandler) bodyLimit() int64 {
	if h.maxBodyBytes > 0 {
		return h.maxBodyBytes
	}
	return maxIngestBodyBytes
}

// HandleTraces accepts OTLP trace export payloads.
func (h *OTLPHandler) HandleTraces(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &coltracepb.ExportTraceServiceRequest{}, &coltracepb.ExportTraceServiceResponse{}, func(req *coltracepb.ExportTraceServiceRequest) {
		if h.buffer == nil {
			return
		}
		if spans := convertTraces(req); len(spans) > 0 {
			h.buffer.AddSpans(spans...)
		}
	})
}

// HandleMetrics accepts OTLP metric export payloads.
func (h *OTLPHandler) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &colmetricspb.ExportMetricsServiceRequest{}, &colmetricspb.ExportMetricsServiceResponse{}, func(req *colmetricspb.ExportMetricsServiceRequest) {
		if h.buffer == nil {
			return
		}
		if points := convertMetrics(req); len(points) > 0 {
			h.buffer.AddMetrics(points...)
		}
	})
}

// HandleLogs accepts OTLP log export payloads.
func (h *OTLPHandler) HandleLogs(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &collogspb.ExportLogsServiceRequest{}, &collogspb.ExportLogsServiceResponse{}, func(req *collogspb.ExportLogsServiceRequest) {
		if h.buffer == nil {
			return
		}
		if logs := convertLogs(req); len(logs) > 0 {
			h.buffer.AddLogs(logs...)
		}
	})
}

func handleOTLP[Req proto.Message, Resp proto.Message](
	h *OTLPHandler,
	w http.ResponseWriter,
	r *http.Request,
	req Req,
	resp Resp,
	enqueue func(Req),
) {
	defer r.Body.Close()

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != contentTypeProtobuf && mediaType != contentTypeJSON) {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity", "gzip":
	default:
		http.Error(w, "unsupported content encoding", http.StatusUnsupportedMediaType)
		return
	}

	limit := h.bodyLimit()
	body, err := readBounded(r.Body, limit)
	if err != nil {
		if errors.Is(err, errPayloadTooLarge) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	if encoding == "gzip" {
		gz, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			http.Error(w, "invalid gzip payload", http.StatusBadRequest)
			return
		}
		body, err = readBounded(gz, limit)
		closeErr := gz.Close()
		if err != nil {
			if errors.Is(err, errPayloadTooLarge) {
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid gzip payload", http.StatusBadRequest)
			return
		}
		if closeErr != nil {
			http.Error(w, "invalid gzip payload", http.StatusBadRequest)
			return
		}
	}

	switch mediaType {
	case contentTypeProtobuf:
		err = proto.Unmarshal(body, req)
	case contentTypeJSON:
		err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(body, req)
	}
	if err != nil {
		http.Error(w, "invalid OTLP payload", http.StatusBadRequest)
		return
	}

	enqueue(req)

	var respBytes []byte
	switch mediaType {
	case contentTypeProtobuf:
		respBytes, err = proto.Marshal(resp)
	case contentTypeJSON:
		respBytes, err = protojson.Marshal(resp)
	}
	if err != nil {
		http.Error(w, "failed to encode OTLP response", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", mediaType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errPayloadTooLarge
	}
	return b, nil
}
