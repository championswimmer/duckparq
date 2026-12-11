package ingest

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

func compressGzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func compressZlibBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

func compressRawDeflateBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate.NewWriter: %v", err)
	}
	if _, err := fw.Write(raw); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return buf.Bytes()
}

func TestDatadogLogsJSONAndCompression(t *testing.T) {
	payload := `[
		{
			"message": "order processed",
			"service": "checkout",
			"ddsource": "nodejs",
			"hostname": "web-01",
			"status": "warn",
			"timestamp": 1700000000123,
			"ddtags": "env:prod,team:payments,canary,url:https://example.com",
			"dd.trace_id": "12345",
			"dd.span_id": "67890",
			"http": {"method": "POST", "status_code": 201}
		},
		{
			"msg": "fatal crash",
			"level": "critical",
			"timestamp": "2026-12-10T12:34:56.789Z",
			"ddtags": "service:worker-svc,env:staging",
			"dd": {"trace_id": "65423412000000001234567890abcdef", "span_id": "abcdef0123456789"}
		}
	]`

	for _, tc := range []struct {
		name     string
		encoding string
		body     func(t *testing.T) []byte
	}{
		{"identity", "", func(t *testing.T) []byte { return []byte(payload) }},
		{"gzip", "gzip", func(t *testing.T) []byte { return compressGzipBytes(t, []byte(payload)) }},
		{"deflate-zlib", "deflate", func(t *testing.T) []byte { return compressZlibBytes(t, []byte(payload)) }},
		{"deflate-raw", "deflate", func(t *testing.T) []byte { return compressRawDeflateBytes(t, []byte(payload)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flusher := &captureFlusher{}
			buf := NewBuffer(100, time.Minute, flusher)
			dd := NewDatadogHandler(buf)

			req := httptest.NewRequest(http.MethodPost, "/api/v2/logs", bytes.NewReader(tc.body(t)))
			req.Header.Set("Content-Type", "application/json")
			if tc.encoding != "" {
				req.Header.Set("Content-Encoding", tc.encoding)
			}
			rec := httptest.NewRecorder()
			dd.HandleLogs(rec, req)

			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body.String())
			}
			if strings.TrimSpace(rec.Body.String()) != "{}" {
				t.Fatalf("body = %q, want {}", rec.Body.String())
			}
			if err := buf.Flush(t.Context()); err != nil {
				t.Fatalf("buf.Flush: %v", err)
			}
			if len(flusher.logs) != 2 {
				t.Fatalf("got %d logs, want 2", len(flusher.logs))
			}

			l0 := flusher.logs[0]
			if l0.ServiceName != "checkout" || l0.Severity != "WARN" || l0.SeverityNumber != 13 {
				t.Fatalf("unexpected log[0] core fields: %+v", l0)
			}
			if l0.Body != "order processed" || l0.Timestamp.UnixMilli() != 1700000000123 {
				t.Fatalf("unexpected log[0] body/ts: %+v", l0)
			}
			if l0.TraceID != "00000000000000000000000000003039" || l0.SpanID != "0000000000010932" {
				t.Fatalf("unexpected log[0] trace/span ids: %q / %q", l0.TraceID, l0.SpanID)
			}
			if l0.Attributes["ddsource"] != "nodejs" || l0.Attributes["hostname"] != "web-01" ||
				l0.Attributes["env"] != "prod" || l0.Attributes["canary"] != "true" ||
				l0.Attributes["url"] != "https://example.com" || l0.Attributes["http.method"] != "POST" ||
				l0.Attributes["http.status_code"] != "201" {
				t.Fatalf("unexpected log[0] attributes: %+v", l0.Attributes)
			}

			l1 := flusher.logs[1]
			if l1.ServiceName != "worker-svc" || l1.Severity != "FATAL" || l1.SeverityNumber != 21 {
				t.Fatalf("unexpected log[1]: %+v", l1)
			}
			if l1.TraceID != "65423412000000001234567890abcdef" || l1.SpanID != "abcdef0123456789" {
				t.Fatalf("unexpected log[1] 128-bit trace/span ids: %q / %q", l1.TraceID, l1.SpanID)
			}
		})
	}
}

func TestDatadogLogsNDJSONPlainTextAndSingleObject(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBuffer(100, time.Minute, flusher)
	dd := NewDatadogHandler(buf)

	// 1. Single JSON object on /v1/input with query defaults
	reqObj := httptest.NewRequest(http.MethodPost, "/v1/input?ddsource=nginx&service=edge&hostname=edge-1&ddtags=env:prod",
		strings.NewReader(`{"message":"GET / 200","status":"ok"}`))
	reqObj.Header.Set("Content-Type", "application/json")
	recObj := httptest.NewRecorder()
	dd.HandleLogs(recObj, reqObj)
	if recObj.Code != http.StatusAccepted {
		t.Fatalf("single json status = %d, want 202", recObj.Code)
	}

	// 2. NDJSON on /v1/input/{apiKey}
	ndjson := "{\"message\":\"line 1\",\"status\":\"debug\"}\n{\"message\":\"line 2\",\"status\":\"error\"}\n"
	reqND := httptest.NewRequest(http.MethodPost, "/v1/input/test-key?service=batch", strings.NewReader(ndjson))
	reqND.Header.Set("Content-Type", "application/x-ndjson")
	recND := httptest.NewRecorder()
	dd.HandleLogs(recND, reqND)
	if recND.Code != http.StatusAccepted {
		t.Fatalf("ndjson status = %d, want 202", recND.Code)
	}

	// 3. Plain text lines
	reqTxt := httptest.NewRequest(http.MethodPost, "/v1/input?service=syslog&ddsource=syslog", strings.NewReader("boot complete\nready\n"))
	reqTxt.Header.Set("Content-Type", "text/plain; charset=utf-8")
	recTxt := httptest.NewRecorder()
	dd.HandleLogs(recTxt, reqTxt)
	if recTxt.Code != http.StatusAccepted {
		t.Fatalf("text/plain status = %d, want 202", recTxt.Code)
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.logs) != 5 {
		t.Fatalf("got %d logs, want 5", len(flusher.logs))
	}
	if flusher.logs[0].ServiceName != "edge" || flusher.logs[0].Severity != "INFO" || flusher.logs[0].Attributes["ddsource"] != "nginx" {
		t.Fatalf("unexpected log[0]: %+v", flusher.logs[0])
	}
	if flusher.logs[1].Severity != "DEBUG" || flusher.logs[2].Severity != "ERROR" {
		t.Fatalf("unexpected ndjson severities: %+v, %+v", flusher.logs[1], flusher.logs[2])
	}
	if flusher.logs[3].Body != "boot complete" || flusher.logs[4].Body != "ready" {
		t.Fatalf("unexpected text/plain logs: %+v, %+v", flusher.logs[3], flusher.logs[4])
	}
}

func TestDatadogLogsErrorsAndBackpressure(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBufferWithMaxRecords(100, 1, 3*time.Second, flusher)
	dd := NewDatadogHandler(buf)

	// Unsupported media type -> 415
	badCT := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader("<xml/>"))
	badCT.Header.Set("Content-Type", "application/xml")
	recCT := httptest.NewRecorder()
	dd.HandleLogs(recCT, badCT)
	if recCT.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("bad Content-Type = %d, want 415", recCT.Code)
	}

	// Unsupported encoding -> 415
	badEnc := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader("[]"))
	badEnc.Header.Set("Content-Type", "application/json")
	badEnc.Header.Set("Content-Encoding", "br")
	recEnc := httptest.NewRecorder()
	dd.HandleLogs(recEnc, badEnc)
	if recEnc.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("bad Content-Encoding = %d, want 415", recEnc.Code)
	}

	// Malformed JSON -> 400
	badJSON := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader("{bad"))
	badJSON.Header.Set("Content-Type", "application/json")
	recJSON := httptest.NewRecorder()
	dd.HandleLogs(recJSON, badJSON)
	if recJSON.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON = %d, want 400", recJSON.Code)
	}

	// Bounded body limit -> 413
	dd.maxBodyBytes = 32
	tooBig := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader(`[{"message":"`+strings.Repeat("x", 64)+`"}]`))
	tooBig.Header.Set("Content-Type", "application/json")
	recBig := httptest.NewRecorder()
	dd.HandleLogs(recBig, tooBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d, want 413", recBig.Code)
	}
	dd.maxBodyBytes = maxIngestBodyBytes

	// Buffer full -> 429 with Retry-After
	okReq := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader(`[{"message":"one"}]`))
	okReq.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	dd.HandleLogs(okRec, okReq)
	if okRec.Code != http.StatusAccepted {
		t.Fatalf("first log = %d, want 202", okRec.Code)
	}

	fullReq := httptest.NewRequest(http.MethodPost, "/api/v2/logs", strings.NewReader(`[{"message":"two"}]`))
	fullReq.Header.Set("Content-Type", "application/json")
	fullRec := httptest.NewRecorder()
	dd.HandleLogs(fullRec, fullReq)
	if fullRec.Code != http.StatusTooManyRequests {
		t.Fatalf("full buffer = %d, want 429", fullRec.Code)
	}
	if fullRec.Header().Get("Retry-After") != "3" {
		t.Fatalf("Retry-After = %q, want 3", fullRec.Header().Get("Retry-After"))
	}

	var emptyResp map[string]any
	if err := json.Unmarshal(okRec.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
}

func TestDatadogLogsPreserveStructuredBodyAndCanonicalIDs(t *testing.T) {
	records, err := parseDatadogJSONLogs([]byte(`[
		{"message":{"error":{"message":"boom","large":90071992547409931234},"frames":[1,"two"]},"dd.trace_id":"00000000000000000000000000abcdef","dd.span_id":"00000000000000ab"},
		{"msg":["fatal",{"code":90071992547409931235}],"event_name":"checkout.failed","dd.trace_id":"malformed","dd.span_id":"also-bad"},
		{"log":{"ok":true},"dd.trace_id":"00000000000000000000000000000000","dd.span_id":"0000000000000000"}
	]`), ddLogDefaults{service: "api"}, time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got := records[0].Body; got != `{"error":{"large":90071992547409931234,"message":"boom"},"frames":[1,"two"]}` {
		t.Fatalf("structured body = %s", got)
	}
	if records[0].TraceID != "00000000000000000000000000abcdef" || records[0].SpanID != "00000000000000ab" {
		t.Fatalf("canonical IDs = %q / %q", records[0].TraceID, records[0].SpanID)
	}
	if got := records[1].Body; got != `["fatal",{"code":90071992547409931235}]` {
		t.Fatalf("array body = %s", got)
	}
	if records[1].TraceID != "" || records[1].SpanID != "" || records[2].TraceID != "" || records[2].SpanID != "" {
		t.Fatalf("malformed IDs were retained: %+v", records)
	}
	if records[1].EventName != "checkout.failed" {
		t.Fatalf("Datadog event name = %q", records[1].EventName)
	}
}

func TestOTLPLogIDsRejectInvalidLengthsAndZeroes(t *testing.T) {
	records := convertLogs(&collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{
					{TraceId: bytes.Repeat([]byte{1}, 15), SpanId: bytes.Repeat([]byte{1}, 8)},
					{TraceId: make([]byte, 16), SpanId: make([]byte, 8)},
					{TraceId: bytes.Repeat([]byte{1}, 16), SpanId: bytes.Repeat([]byte{2}, 8)},
					{
						TraceId: append(make([]byte, 8), bytes.Repeat([]byte{3}, 8)...),
						SpanId:  bytes.Repeat([]byte{4}, 8),
						Attributes: []*commonpb.KeyValue{{
							Key: "_dd.p.tid",
							Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{
								StringValue: "65423412",
							}},
						}},
					},
				},
			}},
		}},
	})
	if records[0].TraceID != "" || records[0].SpanID != "0101010101010101" {
		t.Fatalf("invalid trace length = %+v", records[0])
	}
	if records[1].TraceID != "" || records[1].SpanID != "" {
		t.Fatalf("zero IDs = %+v", records[1])
	}
	if records[2].TraceID != "01010101010101010101010101010101" || records[2].SpanID != "0202020202020202" {
		t.Fatalf("valid IDs = %+v", records[2])
	}
	if records[3].TraceID != "00000000654234120303030303030303" || records[3].SpanID != "0404040404040404" {
		t.Fatalf("Datadog upper trace ID = %+v", records[3])
	}
}
