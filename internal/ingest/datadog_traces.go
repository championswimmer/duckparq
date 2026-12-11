package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vmihailenco/msgpack/v5"
	"github.com/vmihailenco/msgpack/v5/msgpcode"
)

const contentTypeMsgPack = "application/msgpack"

type ddFlexUint64 uint64

func (u *ddFlexUint64) UnmarshalMsgpack(dec *msgpack.Decoder) error {
	code, err := dec.PeekCode()
	if err != nil {
		return err
	}
	switch {
	case code == msgpcode.Nil:
		*u = 0
		return dec.DecodeNil()
	case msgpcode.IsFixedNum(code) || code == msgpcode.Int8 || code == msgpcode.Int16 || code == msgpcode.Int32 || code == msgpcode.Int64:
		v, err := dec.DecodeInt64()
		if err != nil {
			return err
		}
		*u = ddFlexUint64(uint64(v))
		return nil
	case msgpcode.IsString(code):
		s, err := dec.DecodeString()
		if err != nil {
			return err
		}
		parsed, err := parseFlexUint64String(s)
		if err != nil {
			return err
		}
		*u = ddFlexUint64(parsed)
		return nil
	default:
		v, err := dec.DecodeUint64()
		if err != nil {
			return err
		}
		*u = ddFlexUint64(v)
		return nil
	}
}

func (u *ddFlexUint64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*u = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		parsed, err := parseFlexUint64String(s)
		if err != nil {
			return err
		}
		*u = ddFlexUint64(parsed)
		return nil
	}
	if trimmed[0] == '-' {
		var signed int64
		if err := json.Unmarshal(trimmed, &signed); err != nil {
			return err
		}
		*u = ddFlexUint64(uint64(signed))
		return nil
	}
	var v uint64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*u = ddFlexUint64(v)
	return nil
}

func parseFlexUint64String(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseUint(s[2:], 16, 64)
	}
	if id, err := strconv.ParseUint(s, 10, 64); err == nil {
		return id, nil
	}
	if id, err := strconv.ParseInt(s, 10, 64); err == nil {
		return uint64(id), nil
	}
	return strconv.ParseUint(s, 16, 64)
}

type ddFlexInt32 int32

func (v *ddFlexInt32) UnmarshalMsgpack(dec *msgpack.Decoder) error {
	code, err := dec.PeekCode()
	if err != nil {
		return err
	}
	switch {
	case code == msgpcode.Nil:
		*v = 0
		return dec.DecodeNil()
	case code == msgpcode.True || code == msgpcode.False:
		b, err := dec.DecodeBool()
		if err != nil {
			return err
		}
		if b {
			*v = 1
		} else {
			*v = 0
		}
		return nil
	default:
		n, err := dec.DecodeInt32()
		if err != nil {
			return err
		}
		*v = ddFlexInt32(n)
		return nil
	}
}

func (v *ddFlexInt32) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*v = 0
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		*v = 1
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		*v = 0
		return nil
	}
	var n int32
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return err
	}
	*v = ddFlexInt32(n)
	return nil
}

type ddSpan struct {
	TraceID  ddFlexUint64       `json:"trace_id" msgpack:"trace_id"`
	SpanID   ddFlexUint64       `json:"span_id" msgpack:"span_id"`
	ParentID ddFlexUint64       `json:"parent_id" msgpack:"parent_id"`
	Name     string             `json:"name" msgpack:"name"`
	Resource string             `json:"resource" msgpack:"resource"`
	Service  string             `json:"service" msgpack:"service"`
	Type     string             `json:"type" msgpack:"type"`
	Start    int64              `json:"start" msgpack:"start"`
	Duration int64              `json:"duration" msgpack:"duration"`
	Error    ddFlexInt32        `json:"error" msgpack:"error"`
	Meta     map[string]string  `json:"meta" msgpack:"meta"`
	Metrics  map[string]float64 `json:"metrics" msgpack:"metrics"`
}

// HandleInfo responds to GET /info for dd-trace SDK discovery handshakes.
func (h *DatadogHandler) HandleInfo(w http.ResponseWriter, r *http.Request) {
	writeDatadogJSON(w, http.StatusOK, map[string]any{
		"version":           "duckparq",
		"endpoints":         []string{"/v0.4/traces", "/v0.3/traces", "/info"},
		"client_drop_p0s":   false,
		"span_meta_structs": false,
	})
}

// HandleTraces accepts Datadog APM trace chunks on POST/PUT /v0.4/traces and /v0.3/traces.
func (h *DatadogHandler) HandleTraces(w http.ResponseWriter, r *http.Request) {
	mediaType := ""
	if rawCT := strings.TrimSpace(r.Header.Get("Content-Type")); rawCT != "" {
		parsed, _, err := mime.ParseMediaType(rawCT)
		if err != nil {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return
		}
		mediaType = parsed
	}
	switch mediaType {
	case "", contentTypeMsgPack, "application/x-msgpack", contentTypeJSON:
	default:
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	body, ok := h.readBody(w, r)
	if !ok {
		return
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeDatadogTraceResponse(w)
		return
	}

	if mediaType == "" {
		if trimmed[0] == '[' || trimmed[0] == '{' {
			mediaType = contentTypeJSON
		} else {
			mediaType = contentTypeMsgPack
		}
	}

	var chunks [][]ddSpan
	switch mediaType {
	case contentTypeJSON:
		if err := json.Unmarshal(trimmed, &chunks); err != nil {
			http.Error(w, "invalid Datadog JSON trace payload", http.StatusBadRequest)
			return
		}
	case contentTypeMsgPack, "application/x-msgpack":
		if err := msgpack.Unmarshal(body, &chunks); err != nil {
			http.Error(w, "invalid Datadog MsgPack trace payload", http.StatusBadRequest)
			return
		}
	}

	spans := convertDatadogTraceChunks(chunks)
	if h.buffer != nil && len(spans) > 0 {
		if err := h.buffer.TryAddSpans(spans...); err != nil {
			h.writeEnqueueError(w, err)
			return
		}
	}

	writeDatadogTraceResponse(w)
}

func writeDatadogTraceResponse(w http.ResponseWriter) {
	writeDatadogJSON(w, http.StatusOK, map[string]any{
		"rate_by_service": map[string]float64{
			"service:,env:": 1.0,
		},
	})
}

func convertDatadogTraceChunks(chunks [][]ddSpan) []Span {
	var total int
	for _, chunk := range chunks {
		total += len(chunk)
	}
	if total == 0 {
		return nil
	}

	out := make([]Span, 0, total)
	for _, chunk := range chunks {
		traceUpper := make(map[uint64]string)
		for _, s := range chunk {
			if upper, ok := normalizeDatadogTraceUpper(s.Meta["_dd.p.tid"]); ok {
				traceUpper[uint64(s.TraceID)] = upper
			}
		}
		for _, s := range chunk {
			upper := s.Meta["_dd.p.tid"]
			if _, ok := normalizeDatadogTraceUpper(upper); !ok {
				upper = traceUpper[uint64(s.TraceID)]
			}
			out = append(out, convertDatadogSpan(s, upper))
		}
	}
	return out
}

func convertDatadogSpan(s ddSpan, traceUpper string) Span {
	attrs := maps.Clone(s.Meta)
	if attrs == nil && (len(s.Metrics) > 0 || s.Resource != "" || s.Type != "") {
		attrs = make(map[string]string, len(s.Metrics)+2)
	}
	for k, v := range s.Metrics {
		attrs[k] = strconv.FormatFloat(v, 'g', -1, 64)
	}
	if s.Resource != "" {
		attrs["resource.name"] = s.Resource
	}
	if s.Type != "" {
		attrs["span.type"] = s.Type
	}
	if len(attrs) == 0 {
		attrs = nil
	}

	var startTime, endTime time.Time
	if s.Start > 0 {
		startTime = time.Unix(0, s.Start).UTC()
		if s.Duration >= 0 {
			endTime = time.Unix(0, s.Start+s.Duration).UTC()
		} else {
			endTime = startTime
		}
	}
	var durationMs float64
	if s.Duration > 0 {
		durationMs = float64(s.Duration) / 1e6
	}

	statusCode := "OK"
	var statusMsg string
	if s.Error != 0 {
		statusCode = "ERROR"
		statusMsg = firstNonEmpty(s.Meta["error.message"], s.Meta["error.msg"])
	}

	var parentID string
	if s.ParentID != 0 {
		parentID = fmt.Sprintf("%016x", uint64(s.ParentID))
	}

	return Span{
		TraceID:       formatDatadogTraceID(uint64(s.TraceID), traceUpper),
		SpanID:        fmt.Sprintf("%016x", uint64(s.SpanID)),
		ParentSpanID:  parentID,
		ServiceName:   firstNonEmpty(s.Service, "unknown"),
		Name:          firstNonEmpty(s.Name, s.Resource),
		Kind:          mapDatadogSpanKind(s.Meta["span.kind"], s.Type),
		StartTime:     startTime,
		EndTime:       endTime,
		DurationMs:    durationMs,
		StatusCode:    statusCode,
		StatusMessage: statusMsg,
		Attributes:    attrs,
	}
}

func formatDatadogTraceID(low uint64, upperHex string) string {
	if upper, ok := normalizeDatadogTraceUpper(upperHex); ok {
		return fmt.Sprintf("%s%016x", upper, low)
	}
	return fmt.Sprintf("%032x", low)
}

func normalizeDatadogTraceUpper(value string) (string, bool) {
	upper := strings.ToLower(strings.TrimSpace(value))
	if upper == "" || len(upper) > 16 || !isHex(upper) {
		return "", false
	}
	return strings.Repeat("0", 16-len(upper)) + upper, true
}

func mapDatadogSpanKind(spanKindMeta, spanType string) string {
	switch strings.ToLower(strings.TrimSpace(spanKindMeta)) {
	case "server":
		return "SERVER"
	case "client":
		return "CLIENT"
	case "producer":
		return "PRODUCER"
	case "consumer":
		return "CONSUMER"
	case "internal":
		return "INTERNAL"
	}
	switch strings.ToLower(strings.TrimSpace(spanType)) {
	case "web":
		return "SERVER"
	case "http", "db", "sql", "cache", "redis", "elasticsearch", "mongodb":
		return "CLIENT"
	default:
		return ""
	}
}
