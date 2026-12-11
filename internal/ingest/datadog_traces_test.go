package ingest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

func TestDatadogTracesInfoEndpoint(t *testing.T) {
	dd := NewDatadogHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/info", nil)
	rec := httptest.NewRecorder()
	dd.HandleInfo(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /info = %d, want 200", rec.Code)
	}
	var info struct {
		Endpoints     []string `json:"endpoints"`
		ClientDropP0s bool     `json:"client_drop_p0s"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("unmarshal /info: %v", err)
	}
	if info.ClientDropP0s {
		t.Fatalf("expected client_drop_p0s=false")
	}
	has04, has03 := false, false
	for _, ep := range info.Endpoints {
		if ep == "/v0.4/traces" {
			has04 = true
		}
		if ep == "/v0.3/traces" {
			has03 = true
		}
	}
	if !has04 || !has03 {
		t.Fatalf("missing expected endpoints in /info: %+v", info.Endpoints)
	}
}

func TestDatadogTracesMsgPackAndJSON(t *testing.T) {
	// Build a realistic trace chunk in MsgPack (including 128-bit _dd.p.tid,
	// parent span, child error span, and integer metrics).
	rawChunks := [][]map[string]any{
		{
			{
				"trace_id":  uint64(0x1234567890abcdef),
				"span_id":   uint64(0x0000000000001111),
				"parent_id": uint64(0),
				"name":      "http.request",
				"resource":  "GET /orders/{id}",
				"service":   "orders-api",
				"type":      "web",
				"start":     int64(1700000000_000_000_000),
				"duration":  int64(25_500_000),
				"error":     0,
				"meta": map[string]string{
					"_dd.p.tid":        "6542341200000000",
					"http.status_code": "200",
					"env":              "prod",
				},
				"metrics": map[string]any{
					"_sampling_priority_v1": 1,
					"_dd.measured":          1,
				},
			},
			{
				"trace_id":  uint64(0x1234567890abcdef),
				"span_id":   uint64(0x2222),
				"parent_id": uint64(0x1111),
				"name":      "pg.query",
				"resource":  "SELECT * FROM orders",
				"service":   "orders-db",
				"type":      "sql",
				"start":     int64(1700000000_005_000_000),
				"duration":  int64(10_000_000),
				"error":     1,
				"meta": map[string]string{
					"error.message": "connection reset",
					"span.kind":     "client",
				},
				"metrics": map[string]float64{
					"db.rows": 0,
				},
			},
		},
		{
			{
				"trace_id":  uint64(42),
				"span_id":   uint64(0x3333),
				"parent_id": uint64(0),
				"name":      "http.request",
				"resource":  "GET /health",
				"service":   "health-api",
				"type":      "web",
				"start":     int64(1700000001_000_000_000),
				"duration":  int64(2_000_000),
			},
			{
				"trace_id":  uint64(42),
				"span_id":   uint64(0x4444),
				"parent_id": uint64(0x3333),
				"name":      "cache.get",
				"resource":  "health:status",
				"service":   "health-cache",
				"type":      "cache",
				"start":     int64(1700000001_001_000_000),
				"duration":  int64(500_000),
			},
		},
	}

	msgpackBytes, err := msgpack.Marshal(rawChunks)
	if err != nil {
		t.Fatalf("msgpack.Marshal: %v", err)
	}
	jsonBytes, err := json.Marshal(rawChunks)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	for _, tc := range []struct {
		name        string
		method      string
		path        string
		contentType string
		encoding    string
		body        []byte
	}{
		{"msgpack v0.4", http.MethodPost, "/v0.4/traces", "application/msgpack", "", msgpackBytes},
		{"msgpack+gzip v0.4", http.MethodPut, "/v0.4/traces", "application/msgpack", "gzip", compressGzipBytes(t, msgpackBytes)},
		{"json v0.3", http.MethodPost, "/v0.3/traces", "application/json", "", jsonBytes},
		{"json+deflate v0.4", http.MethodPost, "/v0.4/traces", "application/json", "deflate", compressZlibBytes(t, jsonBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flusher := &captureFlusher{}
			buf := NewBuffer(100, time.Minute, flusher)
			dd := NewDatadogHandler(buf)

			req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			rec := httptest.NewRecorder()
			dd.HandleTraces(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
			}
			var resp struct {
				RateByService map[string]float64 `json:"rate_by_service"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if resp.RateByService["service:,env:"] != 1.0 {
				t.Fatalf("unexpected rate_by_service: %+v", resp.RateByService)
			}

			if err := buf.Flush(t.Context()); err != nil {
				t.Fatalf("buf.Flush: %v", err)
			}
			if len(flusher.spans) != 4 {
				t.Fatalf("got %d spans, want 4", len(flusher.spans))
			}

			s0 := flusher.spans[0]
			if s0.TraceID != "65423412000000001234567890abcdef" {
				t.Fatalf("s0.TraceID = %q, want 128-bit hex", s0.TraceID)
			}
			if s0.SpanID != "0000000000001111" || s0.ParentSpanID != "" {
				t.Fatalf("s0 span/parent = %q / %q", s0.SpanID, s0.ParentSpanID)
			}
			if s0.ServiceName != "orders-api" || s0.Name != "http.request" || s0.Kind != "SERVER" || s0.StatusCode != "OK" {
				t.Fatalf("unexpected s0: %+v", s0)
			}
			if s0.DurationMs != 25.5 {
				t.Fatalf("s0.DurationMs = %v, want 25.5", s0.DurationMs)
			}
			if s0.Attributes["resource.name"] != "GET /orders/{id}" || s0.Attributes["span.type"] != "web" || s0.Attributes["_sampling_priority_v1"] != "1" {
				t.Fatalf("unexpected s0 attributes: %+v", s0.Attributes)
			}

			s1 := flusher.spans[1]
			if s1.TraceID != "65423412000000001234567890abcdef" {
				t.Fatalf("s1.TraceID = %q, want chunk 128-bit trace ID", s1.TraceID)
			}
			if s1.SpanID != "0000000000002222" || s1.ParentSpanID != "0000000000001111" {
				t.Fatalf("s1 span/parent = %q / %q", s1.SpanID, s1.ParentSpanID)
			}
			if s1.Kind != "CLIENT" || s1.StatusCode != "ERROR" || s1.StatusMessage != "connection reset" {
				t.Fatalf("unexpected s1: %+v", s1)
			}

			s2, s3 := flusher.spans[2], flusher.spans[3]
			if s2.TraceID != "0000000000000000000000000000002a" ||
				s3.TraceID != "0000000000000000000000000000002a" {
				t.Fatalf("unexpected 64-bit trace IDs: %q / %q", s2.TraceID, s3.TraceID)
			}
			if s2.ParentSpanID != "" || s3.ParentSpanID != "0000000000003333" {
				t.Fatalf("unexpected 64-bit parentage: %q / %q", s2.ParentSpanID, s3.ParentSpanID)
			}
		})
	}
}

func TestDatadogTracesSignedMsgPackIDsEmptyAndBackpressure(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBufferWithMaxRecords(100, 1, 2*time.Second, flusher)
	dd := NewDatadogHandler(buf)

	// Signed negative int64 trace_id / span_id encoded in MsgPack (common in JVM/Node)
	signedPayload, err := msgpack.Marshal([][]map[string]any{
		{
			{
				"trace_id": int64(-1),
				"span_id":  int64(-2),
				"name":     "jvm.op",
				"service":  "jvm-svc",
				"start":    int64(1700000000_000_000_000),
				"duration": int64(1_000_000),
			},
		},
	})
	if err != nil {
		t.Fatalf("msgpack.Marshal signed: %v", err)
	}

	req1 := httptest.NewRequest(http.MethodPost, "/v0.4/traces", bytes.NewReader(signedPayload))
	req1.Header.Set("Content-Type", "application/msgpack")
	rec1 := httptest.NewRecorder()
	dd.HandleTraces(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("signed msgpack = %d, want 200 (%s)", rec1.Code, rec1.Body.String())
	}

	// Empty body succeeds with 200 rate_by_service
	reqEmpty := httptest.NewRequest(http.MethodPost, "/v0.4/traces", nil)
	reqEmpty.Header.Set("Content-Type", "application/msgpack")
	recEmpty := httptest.NewRecorder()
	dd.HandleTraces(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty body = %d, want 200", recEmpty.Code)
	}

	// Second non-empty trace hits buffer limit -> 429
	req2 := httptest.NewRequest(http.MethodPost, "/v0.4/traces", bytes.NewReader(signedPayload))
	req2.Header.Set("Content-Type", "application/msgpack")
	rec2 := httptest.NewRecorder()
	dd.HandleTraces(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("full buffer = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", rec2.Header().Get("Retry-After"))
	}

	// Malformed MsgPack -> 400
	reqBad := httptest.NewRequest(http.MethodPost, "/v0.4/traces", strings.NewReader("not-msgpack"))
	reqBad.Header.Set("Content-Type", "application/msgpack")
	recBad := httptest.NewRecorder()
	dd.HandleTraces(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad msgpack = %d, want 400", recBad.Code)
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(flusher.spans))
	}
	if flusher.spans[0].TraceID != "0000000000000000ffffffffffffffff" || flusher.spans[0].SpanID != "fffffffffffffffe" {
		t.Fatalf("unexpected signed IDs conversion: trace=%q span=%q", flusher.spans[0].TraceID, flusher.spans[0].SpanID)
	}
}
