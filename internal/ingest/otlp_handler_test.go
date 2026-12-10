package ingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type captureFlusher struct {
	mu      sync.Mutex
	spans   []Span
	metrics []MetricPoint
	logs    []LogRecord
}

func (f *captureFlusher) FlushBatch(_ context.Context, batch Batch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spans = append(f.spans, batch.Spans...)
	f.metrics = append(f.metrics, batch.Metrics...)
	f.logs = append(f.logs, batch.Logs...)
	return nil
}

func newTestHandlerAndFlusher() (*OTLPHandler, *Buffer, *captureFlusher) {
	flusher := &captureFlusher{}
	buf := NewBuffer(1000, time.Minute, flusher)
	return NewOTLPHandler(buf), buf, flusher
}

type wireCase struct {
	name            string
	contentType     string
	wantContentType string
	useJSON         bool
	useGzip         bool
}

var wireCases = []wireCase{
	{
		name:            "protobuf",
		contentType:     "application/x-protobuf",
		wantContentType: "application/x-protobuf",
		useJSON:         false,
		useGzip:         false,
	},
	{
		name:            "protobuf+gzip",
		contentType:     "application/x-protobuf",
		wantContentType: "application/x-protobuf",
		useJSON:         false,
		useGzip:         true,
	},
	{
		name:            "json",
		contentType:     "application/json",
		wantContentType: "application/json",
		useJSON:         true,
		useGzip:         false,
	},
	{
		name:            "json+charset+gzip",
		contentType:     "application/json; charset=utf-8",
		wantContentType: "application/json",
		useJSON:         true,
		useGzip:         true,
	},
}

func encodeOTLPRequest(t *testing.T, msg proto.Message, wc wireCase) []byte {
	t.Helper()
	var raw []byte
	var err error
	if wc.useJSON {
		raw, err = protojson.Marshal(msg)
	} else {
		raw, err = proto.Marshal(msg)
	}
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if !wc.useGzip {
		return raw
	}
	return gzipCompress(t, raw)
}

func gzipCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func assertValidOTLPResponse(t *testing.T, rec *httptest.ResponseRecorder, wc wireCase, resp proto.Message) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if gotCT := rec.Header().Get("Content-Type"); gotCT != wc.wantContentType {
		t.Fatalf("Content-Type = %q, want %q", gotCT, wc.wantContentType)
	}
	var err error
	if wc.useJSON {
		err = protojson.Unmarshal(rec.Body.Bytes(), resp)
	} else {
		err = proto.Unmarshal(rec.Body.Bytes(), resp)
	}
	if err != nil {
		t.Fatalf("unmarshal response (%s): %v", wc.name, err)
	}
}

func strAttr(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}},
	}
}

func TestHandleTraces(t *testing.T) {
	traceID := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	spanID1 := []byte{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18}
	spanID2 := []byte{0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28}

	start := uint64(1700000000_000_000_000)
	end := uint64(1700000000_125_500_000)

	reqMsg := &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{
						strAttr("service.name", "checkout-api"),
						strAttr("env", "prod"),
						strAttr("override.key", "from-resource"),
					},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Scope: &commonpb.InstrumentationScope{
							Attributes: []*commonpb.KeyValue{
								strAttr("scope.name", "http-tracer"),
								strAttr("override.key", "from-scope"),
							},
						},
						Spans: []*tracepb.Span{
							{
								TraceId:           traceID,
								SpanId:            spanID1,
								Name:              "GET /checkout",
								Kind:              tracepb.Span_SPAN_KIND_SERVER,
								StartTimeUnixNano: start,
								EndTimeUnixNano:   end,
								Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
								Attributes: []*commonpb.KeyValue{
									strAttr("http.method", "GET"),
									strAttr("override.key", "from-span-1"),
								},
							},
							{
								TraceId:           traceID,
								SpanId:            spanID2,
								ParentSpanId:      spanID1,
								Name:              "db.query",
								Kind:              tracepb.Span_SPAN_KIND_CLIENT,
								StartTimeUnixNano: start,
								EndTimeUnixNano:   start + 10_000_000,
								Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR},
								Attributes: []*commonpb.KeyValue{
									strAttr("db.system", "duckdb"),
								},
							},
						},
					},
				},
			},
			{
				// Missing service.name -> defaults to "unknown"
				Resource: &resourcepb.Resource{},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								TraceId:           traceID,
								SpanId:            spanID2,
								Name:              "orphan-task",
								StartTimeUnixNano: start,
								EndTimeUnixNano:   start,
							},
						},
					},
				},
			},
		},
	}

	for _, wc := range wireCases {
		t.Run(wc.name, func(t *testing.T) {
			h, buf, flusher := newTestHandlerAndFlusher()
			payload := encodeOTLPRequest(t, reqMsg, wc)
			req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(payload))
			req.Header.Set("Content-Type", wc.contentType)
			if wc.useGzip {
				req.Header.Set("Content-Encoding", "gzip")
			}

			rec := httptest.NewRecorder()
			h.HandleTraces(rec, req)
			assertValidOTLPResponse(t, rec, wc, &coltracepb.ExportTraceServiceResponse{})

			if err := buf.Flush(context.Background()); err != nil {
				t.Fatalf("flush error: %v", err)
			}
			if len(flusher.spans) != 3 {
				t.Fatalf("got %d spans, want 3", len(flusher.spans))
			}

			s0 := flusher.spans[0]
			if s0.TraceID != hex.EncodeToString(traceID) || s0.SpanID != hex.EncodeToString(spanID1) || s0.ParentSpanID != "" {
				t.Fatalf("unexpected IDs: %+v", s0)
			}
			if s0.ServiceName != "checkout-api" || s0.Name != "GET /checkout" {
				t.Fatalf("unexpected service/name: %+v", s0)
			}
			if s0.Kind != "SERVER" || s0.StatusCode != "OK" {
				t.Fatalf("unexpected kind/status: %s/%s", s0.Kind, s0.StatusCode)
			}
			if s0.DurationMs != 125.5 {
				t.Fatalf("DurationMs = %v, want 125.5", s0.DurationMs)
			}
			if s0.StartTime.Location() != time.UTC || s0.EndTime.Location() != time.UTC {
				t.Fatalf("timestamps must be UTC: %v / %v", s0.StartTime, s0.EndTime)
			}
			wantS0Attrs := map[string]string{
				"service.name": "checkout-api",
				"env":          "prod",
				"scope.name":   "http-tracer",
				"http.method":  "GET",
				"override.key": "from-span-1",
			}
			if !reflect.DeepEqual(s0.Attributes, wantS0Attrs) {
				t.Fatalf("s0.Attributes = %+v, want %+v", s0.Attributes, wantS0Attrs)
			}

			// Sibling span must not contain s0's attributes or override
			s1 := flusher.spans[1]
			if s1.ParentSpanID != hex.EncodeToString(spanID1) || s1.Kind != "CLIENT" || s1.StatusCode != "ERROR" {
				t.Fatalf("unexpected s1 fields: %+v", s1)
			}
			if _, ok := s1.Attributes["http.method"]; ok {
				t.Fatalf("s1 leaked s0 attributes: %+v", s1.Attributes)
			}
			if s1.Attributes["override.key"] != "from-scope" {
				t.Fatalf("s1 override.key = %q, want from-scope", s1.Attributes["override.key"])
			}

			s2 := flusher.spans[2]
			if s2.ServiceName != "unknown" {
				t.Fatalf("s2.ServiceName = %q, want unknown", s2.ServiceName)
			}
			if s2.Attributes != nil {
				t.Fatalf("expected nil attributes on empty resource/scope/span, got %+v", s2.Attributes)
			}
		})
	}
}

func TestHandleMetrics(t *testing.T) {
	ts := uint64(1700000100_000_000_000)
	sumVal := 30.0
	minVal := 5.0
	maxVal := 15.0

	reqMsg := &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "worker")},
				},
				ScopeMetrics: []*metricspb.ScopeMetrics{
					{
						Scope: &commonpb.InstrumentationScope{
							Attributes: []*commonpb.KeyValue{strAttr("meter", "runtime")},
						},
						Metrics: []*metricspb.Metric{
							{
								Name: "cpu.usage",
								Unit: "%",
								Data: &metricspb.Metric_Gauge{
									Gauge: &metricspb.Gauge{
										DataPoints: []*metricspb.NumberDataPoint{
											{
												TimeUnixNano: ts,
												Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 42.5},
												Attributes:   []*commonpb.KeyValue{strAttr("core", "0")},
											},
										},
									},
								},
							},
							{
								Name: "jobs.completed",
								Unit: "1",
								Data: &metricspb.Metric_Sum{
									Sum: &metricspb.Sum{
										DataPoints: []*metricspb.NumberDataPoint{
											{
												TimeUnixNano: ts,
												Value:        &metricspb.NumberDataPoint_AsInt{AsInt: 12},
											},
										},
									},
								},
							},
							{
								Name: "http.latency",
								Unit: "ms",
								Data: &metricspb.Metric_Histogram{
									Histogram: &metricspb.Histogram{
										DataPoints: []*metricspb.HistogramDataPoint{
											{
												TimeUnixNano: ts,
												Count:        3,
												Sum:          &sumVal,
												Min:          &minVal,
												Max:          &maxVal,
												Attributes:   []*commonpb.KeyValue{strAttr("route", "/pay")},
											},
											{
												TimeUnixNano: ts,
												Count:        5,
											},
										},
									},
								},
							},
							{
								Name: "rpc.duration",
								Unit: "ms",
								Data: &metricspb.Metric_ExponentialHistogram{
									ExponentialHistogram: &metricspb.ExponentialHistogram{
										DataPoints: []*metricspb.ExponentialHistogramDataPoint{
											{
												TimeUnixNano: ts,
												Count:        2,
												Sum:          &sumVal,
											},
										},
									},
								},
							},
							{
								Name: "legacy.summary",
								Unit: "s",
								Data: &metricspb.Metric_Summary{
									Summary: &metricspb.Summary{
										DataPoints: []*metricspb.SummaryDataPoint{
											{
												TimeUnixNano: ts,
												Count:        4,
												Sum:          8.0,
												QuantileValues: []*metricspb.SummaryDataPoint_ValueAtQuantile{
													{Quantile: 0.99, Value: 3.5},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for _, wc := range wireCases {
		t.Run(wc.name, func(t *testing.T) {
			h, buf, flusher := newTestHandlerAndFlusher()
			payload := encodeOTLPRequest(t, reqMsg, wc)
			req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(payload))
			req.Header.Set("Content-Type", wc.contentType)
			if wc.useGzip {
				req.Header.Set("Content-Encoding", "gzip")
			}

			rec := httptest.NewRecorder()
			h.HandleMetrics(rec, req)
			assertValidOTLPResponse(t, rec, wc, &colmetricspb.ExportMetricsServiceResponse{})

			if err := buf.Flush(context.Background()); err != nil {
				t.Fatalf("flush error: %v", err)
			}
			if len(flusher.metrics) != 6 {
				t.Fatalf("got %d metric points, want 6", len(flusher.metrics))
			}

			g := flusher.metrics[0]
			if g.Name != "cpu.usage" || g.Type != "gauge" || g.Value != 42.5 || g.Unit != "%" || g.ServiceName != "worker" {
				t.Fatalf("unexpected gauge point: %+v", g)
			}
			if g.Timestamp.Location() != time.UTC || g.Attributes["core"] != "0" || g.Attributes["meter"] != "runtime" {
				t.Fatalf("unexpected gauge metadata: %+v", g)
			}

			s := flusher.metrics[1]
			if s.Name != "jobs.completed" || s.Type != "sum" || s.Value != 12 {
				t.Fatalf("unexpected sum point: %+v", s)
			}

			h1 := flusher.metrics[2]
			if h1.Type != "histogram" || h1.Value != 10.0 {
				t.Fatalf("unexpected histogram point 1: %+v", h1)
			}
			if h1.Attributes["histogram.count"] != "3" || h1.Attributes["histogram.sum"] != "30" ||
				h1.Attributes["histogram.min"] != "5" || h1.Attributes["histogram.max"] != "15" ||
				h1.Attributes["route"] != "/pay" {
				t.Fatalf("unexpected histogram attrs: %+v", h1.Attributes)
			}

			h2 := flusher.metrics[3]
			if h2.Type != "histogram" || h2.Value != 5.0 || h2.Attributes["histogram.count"] != "5" {
				t.Fatalf("unexpected histogram point 2: %+v", h2)
			}
			if _, ok := h2.Attributes["histogram.sum"]; ok {
				t.Fatalf("did not expect histogram.sum when unset: %+v", h2.Attributes)
			}

			eh := flusher.metrics[4]
			if eh.Type != "exponential_histogram" || eh.Value != 15.0 || eh.Attributes["histogram.count"] != "2" {
				t.Fatalf("unexpected exponential histogram: %+v", eh)
			}

			sumPoint := flusher.metrics[5]
			if sumPoint.Type != "summary" || sumPoint.Value != 2.0 ||
				sumPoint.Attributes["summary.count"] != "4" ||
				sumPoint.Attributes["summary.sum"] != "8" ||
				sumPoint.Attributes["summary.quantile.0.99"] != "3.5" {
				t.Fatalf("unexpected summary point: %+v", sumPoint)
			}
		})
	}
}

func TestHandleLogs(t *testing.T) {
	traceID := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99}
	spanID := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	ts := uint64(1700000200_000_000_000)
	obsTS := uint64(1700000201_000_000_000)

	reqMsg := &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{strAttr("service.name", "auth-svc")},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						Scope: &commonpb.InstrumentationScope{
							Attributes: []*commonpb.KeyValue{strAttr("logger", "zap")},
						},
						LogRecords: []*logspb.LogRecord{
							{
								TimeUnixNano:   ts,
								SeverityText:   "WARN",
								SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_WARN,
								Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "token near expiry"}},
								TraceId:        traceID,
								SpanId:         spanID,
								Attributes: []*commonpb.KeyValue{
									{Key: "attempt", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 3}}},
									{Key: "retry", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}}},
									{Key: "latency", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 12.25}}},
									{Key: "raw", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte("hi")}}},
								},
							},
							{
								ObservedTimeUnixNano: obsTS,
								SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_ERROR2,
								Body: &commonpb.AnyValue{
									Value: &commonpb.AnyValue_KvlistValue{
										KvlistValue: &commonpb.KeyValueList{
											Values: []*commonpb.KeyValue{
												strAttr("event", "db_fail"),
												{
													Key: "codes",
													Value: &commonpb.AnyValue{
														Value: &commonpb.AnyValue_ArrayValue{
															ArrayValue: &commonpb.ArrayValue{
																Values: []*commonpb.AnyValue{
																	{Value: &commonpb.AnyValue_IntValue{IntValue: 500}},
																	{Value: &commonpb.AnyValue_BoolValue{BoolValue: false}},
																},
															},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for _, wc := range wireCases {
		t.Run(wc.name, func(t *testing.T) {
			h, buf, flusher := newTestHandlerAndFlusher()
			payload := encodeOTLPRequest(t, reqMsg, wc)
			req := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(payload))
			req.Header.Set("Content-Type", wc.contentType)
			if wc.useGzip {
				req.Header.Set("Content-Encoding", "gzip")
			}

			rec := httptest.NewRecorder()
			h.HandleLogs(rec, req)
			assertValidOTLPResponse(t, rec, wc, &collogspb.ExportLogsServiceResponse{})

			if err := buf.Flush(context.Background()); err != nil {
				t.Fatalf("flush error: %v", err)
			}
			if len(flusher.logs) != 2 {
				t.Fatalf("got %d logs, want 2", len(flusher.logs))
			}

			l0 := flusher.logs[0]
			if l0.ServiceName != "auth-svc" || l0.Severity != "WARN" || l0.Body != "token near expiry" {
				t.Fatalf("unexpected l0 fields: %+v", l0)
			}
			if !l0.Timestamp.Equal(time.Unix(0, int64(ts)).UTC()) {
				t.Fatalf("l0.Timestamp = %v, want %v", l0.Timestamp, time.Unix(0, int64(ts)).UTC())
			}
			if l0.TraceID != hex.EncodeToString(traceID) || l0.SpanID != hex.EncodeToString(spanID) {
				t.Fatalf("unexpected l0 trace/span ids: %+v", l0)
			}
			if l0.Attributes["attempt"] != "3" || l0.Attributes["retry"] != "true" ||
				l0.Attributes["latency"] != "12.25" || l0.Attributes["raw"] != "aGk=" ||
				l0.Attributes["logger"] != "zap" {
				t.Fatalf("unexpected l0 attrs: %+v", l0.Attributes)
			}

			l1 := flusher.logs[1]
			if !l1.Timestamp.Equal(time.Unix(0, int64(obsTS)).UTC()) {
				t.Fatalf("l1 fallback timestamp = %v, want %v", l1.Timestamp, time.Unix(0, int64(obsTS)).UTC())
			}
			if l1.Severity != "ERROR" {
				t.Fatalf("l1 severity = %q, want ERROR", l1.Severity)
			}
			if !strings.Contains(l1.Body, `"event":"db_fail"`) || !strings.Contains(l1.Body, `"codes":[500,false]`) {
				t.Fatalf("unexpected structured l1 body: %s", l1.Body)
			}
		})
	}
}

func TestHandleOTLPErrorsAndEdgeCases(t *testing.T) {
	t.Run("unsupported content-type and content-encoding return 415", func(t *testing.T) {
		h, _, _ := newTestHandlerAndFlusher()
		cases := []struct {
			name        string
			contentType string
			encoding    string
		}{
			{name: "missing content-type", contentType: ""},
			{name: "text/plain", contentType: "text/plain"},
			{name: "malformed content-type", contentType: "application/json; bad==="},
			{name: "unsupported encoding br", contentType: "application/json", encoding: "br"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader("{}"))
				if tc.contentType != "" {
					req.Header.Set("Content-Type", tc.contentType)
				}
				if tc.encoding != "" {
					req.Header.Set("Content-Encoding", tc.encoding)
				}
				rec := httptest.NewRecorder()
				h.HandleTraces(rec, req)
				if rec.Code != http.StatusUnsupportedMediaType {
					t.Fatalf("status = %d, want 415", rec.Code)
				}
			})
		}
	})

	t.Run("malformed payloads and corrupt gzip return 400", func(t *testing.T) {
		h, _, _ := newTestHandlerAndFlusher()

		validCompressed := gzipCompress(t, []byte(`{"resourceSpans":[]}`))
		truncatedCompressed := validCompressed[:len(validCompressed)-4]

		cases := []struct {
			name        string
			contentType string
			encoding    string
			body        []byte
		}{
			{name: "malformed json", contentType: "application/json", body: []byte("{not-json")},
			{name: "malformed protobuf", contentType: "application/x-protobuf", body: []byte{0xff, 0xff, 0xff}},
			{name: "corrupt gzip", contentType: "application/json", encoding: "gzip", body: []byte("not-gzip")},
			{name: "truncated gzip", contentType: "application/json", encoding: "gzip", body: truncatedCompressed},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(tc.body))
				req.Header.Set("Content-Type", tc.contentType)
				if tc.encoding != "" {
					req.Header.Set("Content-Encoding", tc.encoding)
				}
				rec := httptest.NewRecorder()
				h.HandleTraces(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400", rec.Code)
				}
			})
		}
	})

	t.Run("oversized raw, compressed, and gzip bomb return 413", func(t *testing.T) {
		flusher := &captureFlusher{}
		buf := NewBuffer(100, time.Minute, flusher)
		h := &OTLPHandler{buffer: buf, maxBodyBytes: 256}

		// Oversized uncompressed raw body
		rawBig := bytes.Repeat([]byte("a"), 257)
		reqRaw := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(rawBig))
		reqRaw.Header.Set("Content-Type", "application/json")
		recRaw := httptest.NewRecorder()
		h.HandleLogs(recRaw, reqRaw)
		if recRaw.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("raw oversized status = %d, want 413", recRaw.Code)
		}

		// Oversized compressed raw body (incompressible random-like data > 256 bytes)
		incompressible := make([]byte, 400)
		for i := range incompressible {
			incompressible[i] = byte((i*73 + 19) % 251)
		}
		reqCompBig := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(incompressible))
		reqCompBig.Header.Set("Content-Type", "application/json")
		reqCompBig.Header.Set("Content-Encoding", "gzip")
		recCompBig := httptest.NewRecorder()
		h.HandleLogs(recCompBig, reqCompBig)
		if recCompBig.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("compressed oversized status = %d, want 413", recCompBig.Code)
		}

		// Gzip bomb: small compressed payload (< 256 bytes) expanding past 256 bytes
		bombPayload := gzipCompress(t, bytes.Repeat([]byte(" "), 2048))
		if len(bombPayload) >= 256 {
			t.Fatalf("expected compressed bomb < 256 bytes, got %d", len(bombPayload))
		}
		reqBomb := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(bombPayload))
		reqBomb.Header.Set("Content-Type", "application/json")
		reqBomb.Header.Set("Content-Encoding", "gzip")
		recBomb := httptest.NewRecorder()
		h.HandleLogs(recBomb, reqBomb)
		if recBomb.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("gzip bomb status = %d, want 413", recBomb.Code)
		}
	})

	t.Run("empty valid payloads return 200 without buffering", func(t *testing.T) {
		h, buf, _ := newTestHandlerAndFlusher()

		reqJSON := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader("{}"))
		reqJSON.Header.Set("Content-Type", "application/json")
		recJSON := httptest.NewRecorder()
		h.HandleMetrics(recJSON, reqJSON)
		if recJSON.Code != http.StatusOK {
			t.Fatalf("empty json status = %d, want 200", recJSON.Code)
		}

		reqPB := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(nil))
		reqPB.Header.Set("Content-Type", "application/x-protobuf")
		recPB := httptest.NewRecorder()
		h.HandleMetrics(recPB, reqPB)
		if recPB.Code != http.StatusOK {
			t.Fatalf("empty protobuf status = %d, want 200", recPB.Code)
		}

		if buf.Len() != 0 {
			t.Fatalf("expected 0 buffered records, got %d", buf.Len())
		}
	})

	t.Run("severity number mapping ranges", func(t *testing.T) {
		cases := []struct {
			num  logspb.SeverityNumber
			want string
		}{
			{logspb.SeverityNumber_SEVERITY_NUMBER_UNSPECIFIED, "UNSPECIFIED"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_TRACE, "TRACE"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_DEBUG4, "DEBUG"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_INFO, "INFO"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_WARN2, "WARN"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, "ERROR"},
			{logspb.SeverityNumber_SEVERITY_NUMBER_FATAL4, "FATAL"},
		}
		for _, tc := range cases {
			if got := severityFromNumber(tc.num); got != tc.want {
				t.Fatalf("severityFromNumber(%v) = %q, want %q", tc.num, got, tc.want)
			}
		}
	})
}

func TestHandleOTLPConcurrent(t *testing.T) {
	h, buf, flusher := newTestHandlerAndFlusher()
	tracePayload := encodeOTLPRequest(t, &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", "conc-svc")}},
				ScopeSpans: []*tracepb.ScopeSpans{
					{Spans: []*tracepb.Span{{TraceId: []byte{1, 2, 3, 4}, SpanId: []byte{5, 6}, Name: "op"}}},
				},
			},
		},
	}, wireCases[1])

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(tracePayload))
			req.Header.Set("Content-Type", "application/x-protobuf")
			req.Header.Set("Content-Encoding", "gzip")
			rec := httptest.NewRecorder()
			h.HandleTraces(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent status = %d, want 200", rec.Code)
			}
		}()
	}
	wg.Wait()

	if err := buf.Flush(context.Background()); err != nil {
		t.Fatalf("flush error: %v", err)
	}
	if len(flusher.spans) != workers {
		t.Fatalf("got %d spans, want %d", len(flusher.spans), workers)
	}
}
