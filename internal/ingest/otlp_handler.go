package ingest

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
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

func (h *OTLPHandler) retryAfterSeconds() int {
	if h.buffer != nil {
		secs := int(math.Ceil(h.buffer.FlushInterval().Seconds()))
		if secs >= 1 && secs <= 60 {
			return secs
		}
		if secs > 60 {
			return 60
		}
	}
	return 5
}

// HandleTraces accepts OTLP trace export payloads.
func (h *OTLPHandler) HandleTraces(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &coltracepb.ExportTraceServiceRequest{}, &coltracepb.ExportTraceServiceResponse{}, func(req *coltracepb.ExportTraceServiceRequest) error {
		if h.buffer == nil {
			return nil
		}
		if spans := convertTraces(req); len(spans) > 0 {
			return h.buffer.TryAddSpans(spans...)
		}
		return nil
	})
}

// HandleMetrics accepts OTLP metric export payloads.
func (h *OTLPHandler) HandleMetrics(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &colmetricspb.ExportMetricsServiceRequest{}, &colmetricspb.ExportMetricsServiceResponse{}, func(req *colmetricspb.ExportMetricsServiceRequest) error {
		if h.buffer == nil {
			return nil
		}
		if points := convertMetrics(req); len(points) > 0 {
			return h.buffer.TryAddMetrics(points...)
		}
		return nil
	})
}

// HandleLogs accepts OTLP log export payloads.
func (h *OTLPHandler) HandleLogs(w http.ResponseWriter, r *http.Request) {
	handleOTLP(h, w, r, &collogspb.ExportLogsServiceRequest{}, &collogspb.ExportLogsServiceResponse{}, func(req *collogspb.ExportLogsServiceRequest) error {
		if h.buffer == nil {
			return nil
		}
		if logs := convertLogs(req); len(logs) > 0 {
			return h.buffer.TryAddLogs(logs...)
		}
		return nil
	})
}

func handleOTLP[Req proto.Message, Resp proto.Message](
	h *OTLPHandler,
	w http.ResponseWriter,
	r *http.Request,
	req Req,
	resp Resp,
	enqueue func(Req) error,
) {
	defer r.Body.Close()

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != contentTypeProtobuf && mediaType != contentTypeJSON) {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity", "gzip", "deflate", "zstd":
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

	if encoding != "" && encoding != "identity" {
		body, err = decompressBounded(encoding, body, limit)
		if err != nil {
			if errors.Is(err, errPayloadTooLarge) {
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, fmt.Sprintf("invalid %s payload", encoding), http.StatusBadRequest)
			return
		}
	}

	switch mediaType {
	case contentTypeProtobuf:
		err = proto.Unmarshal(body, req)
	case contentTypeJSON:
		switch any(req).(type) {
		case *coltracepb.ExportTraceServiceRequest, *collogspb.ExportLogsServiceRequest:
			body, err = normalizeOTLPTraceJSON(body)
		}
		if err == nil {
			err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(body, req)
		}
	}
	if err == nil {
		if traceReq, ok := any(req).(*coltracepb.ExportTraceServiceRequest); ok {
			err = validateOTLPTraceIDs(traceReq)
		}
	}
	if err != nil {
		http.Error(w, "invalid OTLP payload", http.StatusBadRequest)
		return
	}

	if err := enqueue(req); err != nil {
		if errors.Is(err, ErrBufferFull) {
			w.Header().Set("Retry-After", strconv.Itoa(h.retryAfterSeconds()))
			http.Error(w, "ingest buffer capacity exceeded", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "failed to buffer OTLP payload", http.StatusInternalServerError)
		return
	}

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

func normalizeOTLPTraceJSON(body []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, errors.New("multiple JSON values")
		}
		return nil, err
	}
	root, ok := value.(map[string]any)
	if !ok {
		return body, nil
	}

	changed := false
	err := walkJSONObjects(root, "resourceSpans", "resource_spans", func(resourceSpans map[string]any) error {
		return walkJSONObjects(resourceSpans, "scopeSpans", "scope_spans", func(scopeSpans map[string]any) error {
			return walkJSONObjects(scopeSpans, "spans", "", func(span map[string]any) error {
				for _, field := range []struct {
					jsonName  string
					protoName string
					size      int
					emptyOK   bool
				}{
					{jsonName: "traceId", protoName: "trace_id", size: 16},
					{jsonName: "spanId", protoName: "span_id", size: 8},
					{jsonName: "parentSpanId", protoName: "parent_span_id", size: 8, emptyOK: true},
				} {
					didChange, err := normalizeOTLPJSONIDField(span, field.jsonName, field.protoName, field.size, field.emptyOK)
					changed = changed || didChange
					if err != nil {
						return err
					}
				}
				return walkJSONObjects(span, "links", "", func(link map[string]any) error {
					for _, field := range []struct {
						jsonName  string
						protoName string
						size      int
					}{
						{jsonName: "traceId", protoName: "trace_id", size: 16},
						{jsonName: "spanId", protoName: "span_id", size: 8},
					} {
						didChange, err := normalizeOTLPJSONIDField(link, field.jsonName, field.protoName, field.size, false)
						changed = changed || didChange
						if err != nil {
							return err
						}
					}
					return nil
				})
			})
		})
	})
	if err != nil {
		return nil, err
	}
	err = walkJSONObjects(root, "resourceLogs", "resource_logs", func(resourceLogs map[string]any) error {
		return walkJSONObjects(resourceLogs, "scopeLogs", "scope_logs", func(scopeLogs map[string]any) error {
			return walkJSONObjects(scopeLogs, "logRecords", "log_records", func(log map[string]any) error {
				for _, field := range []struct {
					jsonName  string
					protoName string
					size      int
				}{
					{jsonName: "traceId", protoName: "trace_id", size: 16},
					{jsonName: "spanId", protoName: "span_id", size: 8},
				} {
					didChange, err := normalizeOTLPJSONIDField(log, field.jsonName, field.protoName, field.size, false)
					changed = changed || didChange
					if err != nil {
						return err
					}
				}
				return nil
			})
		})
	})
	if err != nil {
		return nil, err
	}
	if !changed {
		return body, nil
	}
	return json.Marshal(value)
}

func walkJSONObjects(parent map[string]any, jsonName, protoName string, fn func(map[string]any) error) error {
	names := []string{jsonName}
	if protoName != "" && protoName != jsonName {
		names = append(names, protoName)
	}
	for _, name := range names {
		raw, ok := parent[name]
		if !ok {
			continue
		}
		items, ok := raw.([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if err := fn(obj); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeOTLPJSONIDField(parent map[string]any, jsonName, protoName string, size int, emptyOK bool) (bool, error) {
	changed := false
	for _, name := range []string{jsonName, protoName} {
		raw, ok := parent[name]
		if !ok {
			continue
		}
		encoded, ok := raw.(string)
		if !ok {
			return false, fmt.Errorf("%s must be a string", name)
		}
		normalized, isHex, err := normalizeOTLPJSONID(encoded, size, emptyOK)
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		if isHex {
			parent[name] = normalized
			changed = true
		}
	}
	return changed, nil
}

func normalizeOTLPJSONID(encoded string, size int, emptyOK bool) (string, bool, error) {
	if encoded == "" && emptyOK {
		return encoded, false, nil
	}
	if len(encoded) == size*2 {
		decoded, err := hex.DecodeString(encoded)
		if err == nil {
			return base64.StdEncoding.EncodeToString(decoded), true, nil
		}
	}

	encoding := base64.StdEncoding
	if strings.ContainsAny(encoded, "-_") {
		encoding = base64.URLEncoding
	}
	if len(encoded)%4 != 0 {
		encoding = encoding.WithPadding(base64.NoPadding)
	}
	decoded, err := encoding.DecodeString(encoded)
	if err != nil {
		return "", false, fmt.Errorf("invalid hex or base64 encoding")
	}
	if len(decoded) != size {
		return "", false, fmt.Errorf("decoded length is %d bytes, want %d", len(decoded), size)
	}
	return encoded, false, nil
}

func decompressBounded(encoding string, compressed []byte, limit int64) ([]byte, error) {
	switch encoding {
	case "gzip":
		gz, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, err
		}
		out, err := readBounded(gz, limit)
		closeErr := gz.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return out, nil

	case "deflate":
		// RFC 9110 defines deflate as zlib-wrapped (RFC 1950); fall back to raw
		// deflate (RFC 1951) only when zlib header initialization fails.
		zr, err := zlib.NewReader(bytes.NewReader(compressed))
		if err == nil {
			out, readErr := readBounded(zr, limit)
			closeErr := zr.Close()
			if readErr != nil {
				return nil, readErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			return out, nil
		}
		fr := flate.NewReader(bytes.NewReader(compressed))
		out, readErr := readBounded(fr, limit)
		closeErr := fr.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return out, nil

	case "zstd":
		dec, err := zstd.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, err
		}
		defer dec.Close()
		return readBounded(dec, limit)

	default:
		return compressed, nil
	}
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
