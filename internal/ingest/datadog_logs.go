package ingest

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DatadogHandler exposes native Datadog HTTP intake endpoints for logs,
// metrics, and APM traces, normalizing payloads into the shared ingest Buffer.
type DatadogHandler struct {
	buffer       *Buffer
	maxBodyBytes int64
}

// NewDatadogHandler creates a DatadogHandler backed by the given in-memory Buffer.
func NewDatadogHandler(buffer *Buffer) *DatadogHandler {
	return &DatadogHandler{
		buffer:       buffer,
		maxBodyBytes: maxIngestBodyBytes,
	}
}

func (h *DatadogHandler) bodyLimit() int64 {
	if h.maxBodyBytes > 0 {
		return h.maxBodyBytes
	}
	return maxIngestBodyBytes
}

func (h *DatadogHandler) retryAfterSeconds() int {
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

func (h *DatadogHandler) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	defer r.Body.Close()

	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity", "gzip", "deflate", "zstd":
	default:
		http.Error(w, "unsupported content encoding", http.StatusUnsupportedMediaType)
		return nil, false
	}

	limit := h.bodyLimit()
	body, err := readBounded(r.Body, limit)
	if err != nil {
		if errors.Is(err, errPayloadTooLarge) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return nil, false
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return nil, false
	}

	if encoding != "" && encoding != "identity" {
		body, err = decompressBounded(encoding, body, limit)
		if err != nil {
			if errors.Is(err, errPayloadTooLarge) {
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
				return nil, false
			}
			http.Error(w, fmt.Sprintf("invalid %s payload", encoding), http.StatusBadRequest)
			return nil, false
		}
	}
	return body, true
}

func (h *DatadogHandler) writeEnqueueError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrBufferFull) {
		w.Header().Set("Retry-After", strconv.Itoa(h.retryAfterSeconds()))
		http.Error(w, "ingest buffer capacity exceeded", http.StatusTooManyRequests)
		return
	}
	http.Error(w, "failed to buffer Datadog payload", http.StatusInternalServerError)
}

func writeDatadogJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// HandleLogs accepts Datadog log intake payloads on POST /api/v2/logs,
// POST /v1/input, and POST /v1/input/{apiKey}.
func (h *DatadogHandler) HandleLogs(w http.ResponseWriter, r *http.Request) {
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
	case "", contentTypeJSON, "application/x-ndjson", "application/ndjson", "text/plain":
	default:
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	body, ok := h.readBody(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()
	defaults := ddLogDefaults{
		ddsource: strings.TrimSpace(q.Get("ddsource")),
		service:  strings.TrimSpace(q.Get("service")),
		hostname: firstNonEmpty(strings.TrimSpace(q.Get("hostname")), strings.TrimSpace(q.Get("host"))),
		ddtags:   strings.TrimSpace(q.Get("ddtags")),
	}

	records, err := parseDatadogLogs(mediaType, body, defaults, time.Now().UTC())
	if err != nil {
		http.Error(w, "invalid Datadog logs payload", http.StatusBadRequest)
		return
	}

	if h.buffer != nil && len(records) > 0 {
		if err := h.buffer.TryAddLogs(records...); err != nil {
			h.writeEnqueueError(w, err)
			return
		}
	}

	writeDatadogJSON(w, http.StatusAccepted, map[string]any{})
}

type ddLogDefaults struct {
	ddsource string
	service  string
	hostname string
	ddtags   string
}

func parseDatadogLogs(mediaType string, body []byte, defaults ddLogDefaults, now time.Time) ([]LogRecord, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, nil
	}

	if mediaType == "" {
		if trimmed[0] == '[' || trimmed[0] == '{' {
			mediaType = contentTypeJSON
		} else {
			mediaType = "text/plain"
		}
	}

	switch mediaType {
	case contentTypeJSON:
		return parseDatadogJSONLogs(trimmed, defaults, now)
	case "application/x-ndjson", "application/ndjson":
		return parseDatadogNDJSONLogs(trimmed, defaults, now)
	case "text/plain":
		return parseDatadogTextLogs(trimmed, defaults, now), nil
	default:
		return nil, fmt.Errorf("unsupported media type %q", mediaType)
	}
}

func parseDatadogJSONLogs(body []byte, defaults ddLogDefaults, now time.Time) ([]LogRecord, error) {
	switch body[0] {
	case '[':
		var items []map[string]any
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&items); err != nil {
			return nil, err
		}
		records := make([]LogRecord, 0, len(items))
		for _, item := range items {
			records = append(records, normalizeDatadogLogMap(item, defaults, now))
		}
		return records, nil
	case '{':
		var item map[string]any
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&item); err != nil {
			return nil, err
		}
		return []LogRecord{normalizeDatadogLogMap(item, defaults, now)}, nil
	default:
		return nil, errors.New("expected JSON object or array")
	}
}

func parseDatadogNDJSONLogs(body []byte, defaults ddLogDefaults, now time.Time) ([]LogRecord, error) {
	var records []LogRecord
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64<<10), int(maxIngestBodyBytes))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if line[0] == '{' {
			var item map[string]any
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			if err := dec.Decode(&item); err != nil {
				return nil, err
			}
			records = append(records, normalizeDatadogLogMap(item, defaults, now))
		} else {
			records = append(records, normalizeDatadogTextLine(string(line), defaults, now))
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func parseDatadogTextLogs(body []byte, defaults ddLogDefaults, now time.Time) []LogRecord {
	var records []LogRecord
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64<<10), int(maxIngestBodyBytes))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		records = append(records, normalizeDatadogTextLine(line, defaults, now))
	}
	return records
}

func normalizeDatadogTextLine(line string, defaults ddLogDefaults, now time.Time) LogRecord {
	attrs := make(map[string]string)
	if defaults.ddtags != "" {
		parseDDTags(defaults.ddtags, attrs)
	}
	if defaults.ddsource != "" {
		attrs["ddsource"] = defaults.ddsource
	}
	if defaults.hostname != "" {
		attrs["hostname"] = defaults.hostname
	}
	service := firstNonEmpty(defaults.service, attrs["service"], "unknown")
	if len(attrs) == 0 {
		attrs = nil
	}
	return LogRecord{
		Timestamp:      now,
		ServiceName:    service,
		Severity:       "INFO",
		SeverityNumber: 9,
		Body:           line,
		TraceID:        normalizeDDTraceID(attrs["dd.trace_id"]),
		SpanID:         normalizeDDSpanID(attrs["dd.span_id"]),
		Attributes:     attrs,
	}
}

func normalizeDatadogLogMap(item map[string]any, defaults ddLogDefaults, now time.Time) LogRecord {
	attrs := make(map[string]string)
	if defaults.ddtags != "" {
		parseDDTags(defaults.ddtags, attrs)
	}
	if rawTags := stringifyScalar(item["ddtags"]); rawTags != "" {
		parseDDTags(rawTags, attrs)
	}

	ddsource := firstNonEmpty(stringifyScalar(item["ddsource"]), defaults.ddsource)
	if ddsource != "" {
		attrs["ddsource"] = ddsource
	}

	hostname := firstNonEmpty(
		stringifyScalar(item["hostname"]),
		stringifyScalar(item["host"]),
		defaults.hostname,
	)
	if hostname != "" {
		attrs["hostname"] = hostname
	}

	service := firstNonEmpty(
		stringifyScalar(item["service"]),
		defaults.service,
		attrs["service"],
		"unknown",
	)

	rawStatus := firstNonEmpty(
		stringifyScalar(item["status"]),
		stringifyScalar(item["level"]),
		stringifyScalar(item["severity"]),
	)
	severity, severityNum := mapDatadogLogSeverity(rawStatus)

	ts := now
	for _, tsKey := range []string{"timestamp", "date", "@timestamp", "ts"} {
		if rawTS, exists := item[tsKey]; exists && rawTS != nil {
			if parsed, ok := parseFlexibleTimestamp(rawTS); ok {
				ts = parsed
				break
			}
		}
	}

	rawTraceID := firstNonEmpty(stringifyScalar(item["dd.trace_id"]), attrs["dd.trace_id"])
	rawSpanID := firstNonEmpty(stringifyScalar(item["dd.span_id"]), attrs["dd.span_id"])
	if ddObj, ok := item["dd"].(map[string]any); ok {
		if rawTraceID == "" {
			rawTraceID = stringifyScalar(ddObj["trace_id"])
		}
		if rawSpanID == "" {
			rawSpanID = stringifyScalar(ddObj["span_id"])
		}
	}

	body := firstNonEmpty(
		stringifyLogBody(item["message"]),
		stringifyLogBody(item["msg"]),
		stringifyLogBody(item["log"]),
	)

	for k, v := range item {
		switch k {
		case "message", "msg", "log", "service", "status", "level", "severity",
			"timestamp", "date", "@timestamp", "ts", "ddsource", "ddtags",
			"hostname", "host", "dd.trace_id", "dd.span_id":
			continue
		default:
			flattenAttribute(attrs, k, v)
		}
	}

	if body == "" && len(item) > 0 {
		if b, err := json.Marshal(item); err == nil {
			body = string(b)
		}
	}

	if len(attrs) == 0 {
		attrs = nil
	}

	return LogRecord{
		Timestamp:      ts,
		ServiceName:    service,
		Severity:       severity,
		SeverityNumber: severityNum,
		Body:           body,
		TraceID:        normalizeDDTraceID(rawTraceID),
		SpanID:         normalizeDDSpanID(rawSpanID),
		EventName:      firstNonEmpty(stringifyScalar(item["event_name"]), stringifyScalar(item["event.name"])),
		Attributes:     attrs,
	}
}

func flattenAttribute(attrs map[string]string, prefix string, v any) {
	if v == nil || prefix == "" {
		return
	}
	switch val := v.(type) {
	case map[string]any:
		for subKey, subVal := range val {
			if subKey == "" {
				continue
			}
			flattenAttribute(attrs, prefix+"."+subKey, subVal)
		}
	case []any:
		if b, err := json.Marshal(val); err == nil {
			attrs[prefix] = string(b)
		}
	default:
		attrs[prefix] = stringifyScalar(val)
	}
}

func parseDDTags(raw string, attrs map[string]string) {
	for _, part := range strings.Split(raw, ",") {
		applyDDTag(part, attrs)
	}
}

func parseDDTagSlice(tags []string, attrs map[string]string) {
	for _, tag := range tags {
		applyDDTag(tag, attrs)
	}
}

func applyDDTag(raw string, attrs map[string]string) {
	tag := strings.TrimSpace(raw)
	if tag == "" {
		return
	}
	if k, v, ok := strings.Cut(tag, ":"); ok {
		key := strings.TrimSpace(k)
		if key != "" {
			attrs[key] = strings.TrimSpace(v)
		}
		return
	}
	attrs[tag] = "true"
}

func mapDatadogLogSeverity(raw string) (string, int32) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "trace":
		return "TRACE", 1
	case "debug":
		return "DEBUG", 5
	case "info", "ok", "notice", "informational":
		return "INFO", 9
	case "warn", "warning":
		return "WARN", 13
	case "error", "err":
		return "ERROR", 17
	case "crit", "critical", "alert", "emerg", "emergency", "fatal":
		return "FATAL", 21
	case "":
		return "UNSPECIFIED", 0
	default:
		return strings.ToUpper(strings.TrimSpace(raw)), 0
	}
}

func parseFlexibleTimestamp(v any) (time.Time, bool) {
	switch val := v.(type) {
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return epochFloatToTime(f)
		}
		return time.Time{}, false
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return epochIntToTime(i)
		}
		if f, err := val.Float64(); err == nil {
			return epochFloatToTime(f)
		}
		return time.Time{}, false
	case float64:
		return epochFloatToTime(val)
	case int64:
		return epochIntToTime(val)
	default:
		return time.Time{}, false
	}
}

func epochIntToTime(n int64) (time.Time, bool) {
	if n <= 0 {
		return time.Time{}, false
	}
	switch {
	case n >= 1_000_000_000_000_000_000:
		return time.Unix(0, n).UTC(), true
	case n >= 1_000_000_000_000_000:
		return time.UnixMicro(n).UTC(), true
	case n >= 1_000_000_000_000:
		return time.UnixMilli(n).UTC(), true
	default:
		return time.Unix(n, 0).UTC(), true
	}
}

func epochFloatToTime(f float64) (time.Time, bool) {
	if f <= 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return time.Time{}, false
	}
	if f >= 1e12 {
		return epochIntToTime(int64(f))
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true
}

func normalizeDDTraceID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return ""
	}
	if len(s) == 32 && isHex(s) {
		return canonicalTraceIDBytes(s)
	}
	if len(s) == 16 && (strings.HasPrefix(s, "0") || hasHexLetters(s)) && isHex(s) {
		return canonicalTraceIDBytes("0000000000000000" + s)
	}
	if id, err := strconv.ParseUint(s, 10, 64); err == nil {
		if id == 0 {
			return ""
		}
		return fmt.Sprintf("%032x", id)
	}
	if hasHexLetters(s) && isHex(s) && len(s) < 32 {
		return canonicalTraceIDBytes(strings.Repeat("0", 32-len(s)) + s)
	}
	return ""
}

func normalizeDDSpanID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return ""
	}
	if len(s) == 16 && (strings.HasPrefix(s, "0") || hasHexLetters(s)) && isHex(s) {
		return canonicalSpanIDHex(s)
	}
	if id, err := strconv.ParseUint(s, 10, 64); err == nil {
		if id == 0 {
			return ""
		}
		return fmt.Sprintf("%016x", id)
	}
	if hasHexLetters(s) && isHex(s) && len(s) < 16 {
		return canonicalSpanIDHex(strings.Repeat("0", 16-len(s)) + s)
	}
	return ""
}

func isHex(s string) bool {
	if s == "" || len(s)%2 != 0 {
		// hex.DecodeString requires even length; check bytewise so odd lengths work too
		for i := 0; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return s != ""
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func hasHexLetters(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			return true
		}
	}
	return false
}

func stringifyScalar(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case bool:
		return strconv.FormatBool(val)
	case json.Number:
		return val.String()
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64)
	case int64:
		return strconv.FormatInt(val, 10)
	case int:
		return strconv.Itoa(val)
	default:
		return fmt.Sprintf("%v", val)
	}
}

func stringifyLogBody(v any) string {
	switch v.(type) {
	case map[string]any, []any:
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	default:
		return stringifyScalar(v)
	}
}

func canonicalTraceIDBytes(raw string) string {
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != 16 {
		return ""
	}
	for _, b := range decoded {
		if b != 0 {
			return hex.EncodeToString(decoded)
		}
	}
	return ""
}

func canonicalSpanIDHex(raw string) string {
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != 8 {
		return ""
	}
	for _, b := range decoded {
		if b != 0 {
			return hex.EncodeToString(decoded)
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
