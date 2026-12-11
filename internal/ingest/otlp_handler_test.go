package ingest

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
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

func TestHandleTracesJSONStandardHexIDsPreserveTrace(t *testing.T) {
	h, buf, flusher := newTestHandlerAndFlusher()
	const (
		traceID       = "0102030405060708090a0b0c0d0e0f10"
		rootSpanID    = "1112131415161718"
		childSpanID   = "2122232425262728"
		linkedTraceID = "a1a2a3a4a5a6a7a8b1b2b3b4b5b6b7b8"
		linkedSpanID  = "3132333435363738"
	)
	exports := []string{
		fmt.Sprintf(`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"worker"}}]},"scopeSpans":[{"scope":{"name":"http-client","version":"1.2.3","attributes":[{"key":"scope.attr","value":{"stringValue":"yes"}}]},"spans":[{"traceId":%q,"spanId":%q,"parentSpanId":%q,"traceState":"vendor=value","name":"db.query","kind":3,"startTimeUnixNano":"1700000000010000000","endTimeUnixNano":"1700000000030000000","status":{"code":2,"message":"query failed"},"attributes":[{"key":"db.system","value":{"stringValue":"postgres"}}],"events":[{"timeUnixNano":"1700000000020000000","name":"retry","attributes":[{"key":"attempt","value":{"intValue":"1"}}]}],"links":[{"traceId":%q,"spanId":%q,"traceState":"link=value","attributes":[{"key":"link.kind","value":{"stringValue":"follows_from"}}]}]}]}]}]}`,
			traceID, childSpanID, rootSpanID, linkedTraceID, linkedSpanID),
		fmt.Sprintf(`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"frontend"}}]},"scopeSpans":[{"spans":[{"traceId":%q,"spanId":%q,"name":"GET /orders","kind":2,"startTimeUnixNano":"1700000000000000000","endTimeUnixNano":"1700000000040000000","status":{"code":1}}]}]}]}`,
			traceID, rootSpanID),
	}

	for i, payload := range exports {
		body := []byte(payload)
		if i == 0 {
			body = gzipCompress(t, body)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if i == 0 {
			req.Header.Set("Content-Encoding", "gzip")
		}
		rec := httptest.NewRecorder()
		h.HandleTraces(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("export %d status = %d, want 200 (%s)", i, rec.Code, rec.Body.String())
		}
	}
	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(flusher.spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(flusher.spans))
	}

	child := flusher.spans[0]
	if child.TraceID != traceID || child.SpanID != childSpanID || child.ParentSpanID != rootSpanID {
		t.Fatalf("unexpected child identity: %+v", child)
	}
	if child.ServiceName != "worker" || child.Name != "db.query" || child.Kind != "CLIENT" ||
		child.StatusCode != "ERROR" || child.StatusMessage != "query failed" ||
		child.TraceState != "vendor=value" {
		t.Fatalf("unexpected child fields: %+v", child)
	}
	if child.ScopeName != "http-client" || child.ScopeVersion != "1.2.3" ||
		child.Attributes["scope.attr"] != "yes" || child.Attributes["db.system"] != "postgres" {
		t.Fatalf("unexpected child scope/attributes: %+v", child)
	}
	if child.DurationMs != 20 || !child.StartTime.Equal(time.Unix(0, 1700000000010000000).UTC()) {
		t.Fatalf("unexpected child timing: %+v", child)
	}
	if len(child.Events) != 1 || child.Events[0].Name != "retry" || child.Events[0].Attributes["attempt"] != "1" {
		t.Fatalf("unexpected child events: %+v", child.Events)
	}
	if len(child.Links) != 1 || child.Links[0].TraceID != linkedTraceID ||
		child.Links[0].SpanID != linkedSpanID || child.Links[0].TraceState != "link=value" ||
		child.Links[0].Attributes["link.kind"] != "follows_from" {
		t.Fatalf("unexpected child links: %+v", child.Links)
	}

	root := flusher.spans[1]
	if root.TraceID != traceID || root.SpanID != rootSpanID || root.ParentSpanID != "" ||
		root.ServiceName != "frontend" || root.StatusCode != "OK" {
		t.Fatalf("unexpected root span: %+v", root)
	}
}

func TestConvertTracesPreservesCollectorDatadogTraceMetadata(t *testing.T) {
	traceID := append(make([]byte, 8), []byte{0x12, 0x34, 0x56, 0x78, 0x90, 0xab, 0xcd, 0xef}...)
	spans := convertTraces(&coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			ScopeSpans: []*tracepb.ScopeSpans{{
				Spans: []*tracepb.Span{{
					TraceId: traceID,
					SpanId:  []byte{1, 2, 3, 4, 5, 6, 7, 8},
					Name:    "dd.operation",
					Status:  &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR},
					Attributes: []*commonpb.KeyValue{
						strAttr("_dd.p.tid", "6542341200000000"),
						strAttr("error.message", "collector child failed"),
					},
				}},
			}},
		}},
	})
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	if spans[0].TraceID != "65423412000000001234567890abcdef" {
		t.Fatalf("TraceID = %q, want Datadog 128-bit trace ID", spans[0].TraceID)
	}
	if spans[0].StatusMessage != "collector child failed" {
		t.Fatalf("StatusMessage = %q, want preserved error.message", spans[0].StatusMessage)
	}
}

func TestHandleTracesRejectsMalformedIdentityEncodings(t *testing.T) {
	const (
		validTrace = "0102030405060708090a0b0c0d0e0f10"
		validSpan  = "1112131415161718"
	)
	badTrace := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 15))
	badSpan := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 7))
	cases := []struct {
		name     string
		traceID  string
		spanID   string
		parentID string
		links    string
	}{
		{name: "base64 trace wrong length", traceID: badTrace, spanID: validSpan},
		{name: "base64 span wrong length", traceID: validTrace, spanID: badSpan},
		{name: "base64 parent wrong length", traceID: validTrace, spanID: validSpan, parentID: badSpan},
		{name: "malformed hex characters", traceID: "g102030405060708090a0b0c0d0e0f10", spanID: validSpan},
		{name: "link trace wrong length", traceID: validTrace, spanID: validSpan, links: fmt.Sprintf(`"links":[{"traceId":%q,"spanId":%q}],`, badTrace, validSpan)},
		{name: "link span wrong length", traceID: validTrace, spanID: validSpan, links: fmt.Sprintf(`"links":[{"traceId":%q,"spanId":%q}],`, validTrace, badSpan)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, buf, _ := newTestHandlerAndFlusher()
			parent := ""
			if tc.parentID != "" {
				parent = fmt.Sprintf(`,"parentSpanId":%q`, tc.parentID)
			}
			payload := fmt.Sprintf(
				`{"resourceSpans":[{"scopeSpans":[{"spans":[{%s"traceId":%q,"spanId":%q%s,"name":"bad"}]}]}]}`,
				tc.links, tc.traceID, tc.spanID, parent,
			)
			req := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.HandleTraces(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if buf.Len() != 0 {
				t.Fatalf("malformed identity buffered %d records", buf.Len())
			}
		})
	}

	t.Run("protobuf decoded lengths", func(t *testing.T) {
		h, buf, _ := newTestHandlerAndFlusher()
		payload, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{
			ResourceSpans: []*tracepb.ResourceSpans{{
				ScopeSpans: []*tracepb.ScopeSpans{{
					Spans: []*tracepb.Span{{
						TraceId: bytes.Repeat([]byte{1}, 15),
						SpanId:  bytes.Repeat([]byte{2}, 8),
					}},
				}},
			}},
		})
		if err != nil {
			t.Fatalf("marshal protobuf: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		rec := httptest.NewRecorder()
		h.HandleTraces(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
		}
		if buf.Len() != 0 {
			t.Fatalf("malformed protobuf identity buffered %d records", buf.Len())
		}
	})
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
			if h1.Histogram == nil || h1.Histogram.Kind != HistogramKindOTLPExplicit {
				t.Fatalf("histogram kind not retained: %+v", h1.Histogram)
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
			if eh.Histogram == nil || eh.Histogram.Kind != HistogramKindOTLPExponential {
				t.Fatalf("exponential histogram kind not retained: %+v", eh.Histogram)
			}

			sumPoint := flusher.metrics[5]
			if sumPoint.Type != "summary" || sumPoint.Value != 2.0 ||
				sumPoint.Attributes["summary.count"] != "4" ||
				sumPoint.Attributes["summary.sum"] != "8" ||
				sumPoint.Attributes["summary.quantile.0.99"] != "3.5" {
				t.Fatalf("unexpected summary point: %+v", sumPoint)
			}
			if sumPoint.Histogram == nil || sumPoint.Histogram.Kind != HistogramKindOTLPSummary ||
				!reflect.DeepEqual(sumPoint.Histogram.QuantileValues, []QuantileValue{{Quantile: 0.99, Value: 3.5}}) {
				t.Fatalf("summary distribution not retained: %+v", sumPoint.Histogram)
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
					{Spans: []*tracepb.Span{
						{
							TraceId: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
							SpanId:  []byte{1, 2, 3, 4, 5, 6, 7, 8},
							Name:    "op",
						},
					}},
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

func zlibCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

func rawDeflateCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate.NewWriter: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err := fw.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return buf.Bytes()
}

func zstdCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	defer enc.Close()
	return enc.EncodeAll(data, nil)
}

func TestHandleOTLPFidelityTracesMetricsLogs(t *testing.T) {
	traceID := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	spanID := []byte{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18}
	linkedTraceID := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99}
	linkedSpanID := []byte{0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28}

	startNs := uint64(1700000000_000_000_000)
	eventNs := uint64(1700000000_020_000_000)
	endNs := uint64(1700000000_050_000_000)

	t.Run("trace status_message, trace_state, scope, events, links", func(t *testing.T) {
		h, buf, flusher := newTestHandlerAndFlusher()
		reqMsg := &coltracepb.ExportTraceServiceRequest{
			ResourceSpans: []*tracepb.ResourceSpans{{
				Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", "payments")}},
				ScopeSpans: []*tracepb.ScopeSpans{{
					Scope: &commonpb.InstrumentationScope{Name: "otelhttp", Version: "0.52.0"},
					Spans: []*tracepb.Span{{
						TraceId:           traceID,
						SpanId:            spanID,
						TraceState:        "rojo=00f067aa0ba902b7",
						Name:              "POST /charge",
						Kind:              tracepb.Span_SPAN_KIND_SERVER,
						StartTimeUnixNano: startNs,
						EndTimeUnixNano:   endNs,
						Status: &tracepb.Status{
							Code:    tracepb.Status_STATUS_CODE_ERROR,
							Message: "card declined",
						},
						Events: []*tracepb.Span_Event{{
							TimeUnixNano: eventNs,
							Name:         "exception",
							Attributes: []*commonpb.KeyValue{
								strAttr("exception.type", "PaymentError"),
								strAttr("exception.message", "insufficient funds"),
								strAttr("exception.stacktrace", "goroutine 1 ..."),
							},
						}},
						Links: []*tracepb.Span_Link{{
							TraceId:    linkedTraceID,
							SpanId:     linkedSpanID,
							TraceState: "congo=t61rcWkgMzE",
							Attributes: []*commonpb.KeyValue{strAttr("link.kind", "follows_from")},
						}},
					}},
				}},
			}},
		}

		payload := encodeOTLPRequest(t, reqMsg, wireCases[0])
		req := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		rec := httptest.NewRecorder()
		h.HandleTraces(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if err := buf.Flush(context.Background()); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if len(flusher.spans) != 1 {
			t.Fatalf("got %d spans, want 1", len(flusher.spans))
		}
		sp := flusher.spans[0]
		if sp.TraceState != "rojo=00f067aa0ba902b7" || sp.StatusMessage != "card declined" {
			t.Fatalf("unexpected trace_state/status_message: %+v", sp)
		}
		if sp.ScopeName != "otelhttp" || sp.ScopeVersion != "0.52.0" {
			t.Fatalf("unexpected scope: %s/%s", sp.ScopeName, sp.ScopeVersion)
		}
		if len(sp.Events) != 1 || sp.Events[0].Name != "exception" ||
			sp.Events[0].Attributes["exception.type"] != "PaymentError" ||
			sp.Events[0].Attributes["exception.stacktrace"] != "goroutine 1 ..." ||
			!sp.Events[0].Timestamp.Equal(time.Unix(0, int64(eventNs)).UTC()) {
			t.Fatalf("unexpected events: %+v", sp.Events)
		}
		if len(sp.Links) != 1 ||
			sp.Links[0].TraceID != hex.EncodeToString(linkedTraceID) ||
			sp.Links[0].SpanID != hex.EncodeToString(linkedSpanID) ||
			sp.Links[0].TraceState != "congo=t61rcWkgMzE" ||
			sp.Links[0].Attributes["link.kind"] != "follows_from" {
			t.Fatalf("unexpected links: %+v", sp.Links)
		}
	})

	t.Run("metrics temporality, monotonic, start_time, histogram buckets, exp histogram, scope", func(t *testing.T) {
		h, buf, flusher := newTestHandlerAndFlusher()
		sumVal := 45.0
		minVal := 2.0
		maxVal := 25.0
		reqMsg := &colmetricspb.ExportMetricsServiceRequest{
			ResourceMetrics: []*metricspb.ResourceMetrics{{
				Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", "worker")}},
				ScopeMetrics: []*metricspb.ScopeMetrics{{
					Scope: &commonpb.InstrumentationScope{Name: "runtime-meter", Version: "1.2.3"},
					Metrics: []*metricspb.Metric{
						{
							Name: "http.requests.total",
							Data: &metricspb.Metric_Sum{
								Sum: &metricspb.Sum{
									AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
									IsMonotonic:            true,
									DataPoints: []*metricspb.NumberDataPoint{{
										StartTimeUnixNano: startNs,
										TimeUnixNano:      endNs,
										Value:             &metricspb.NumberDataPoint_AsInt{AsInt: 99},
									}},
								},
							},
						},
						{
							Name: "http.server.duration",
							Data: &metricspb.Metric_Histogram{
								Histogram: &metricspb.Histogram{
									AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
									DataPoints: []*metricspb.HistogramDataPoint{{
										StartTimeUnixNano: startNs,
										TimeUnixNano:      endNs,
										Count:             4,
										Sum:               &sumVal,
										Min:               &minVal,
										Max:               &maxVal,
										ExplicitBounds:    []float64{5, 10, 25},
										BucketCounts:      []uint64{1, 1, 2, 0},
									}},
								},
							},
						},
						{
							Name: "rpc.client.duration",
							Data: &metricspb.Metric_ExponentialHistogram{
								ExponentialHistogram: &metricspb.ExponentialHistogram{
									AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
									DataPoints: []*metricspb.ExponentialHistogramDataPoint{{
										StartTimeUnixNano: startNs,
										TimeUnixNano:      endNs,
										Count:             5,
										Sum:               &sumVal,
										Scale:             2,
										ZeroCount:         1,
										ZeroThreshold:     0.001,
										Positive:          &metricspb.ExponentialHistogramDataPoint_Buckets{Offset: -1, BucketCounts: []uint64{2, 2}},
										Negative:          &metricspb.ExponentialHistogramDataPoint_Buckets{Offset: 0, BucketCounts: []uint64{0}},
									}},
								},
							},
						},
					},
				}},
			}},
		}

		payload := encodeOTLPRequest(t, reqMsg, wireCases[0])
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		rec := httptest.NewRecorder()
		h.HandleMetrics(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if err := buf.Flush(context.Background()); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if len(flusher.metrics) != 3 {
			t.Fatalf("got %d metrics, want 3", len(flusher.metrics))
		}

		sumPt := flusher.metrics[0]
		if sumPt.AggregationTemporality != "CUMULATIVE" || !sumPt.IsMonotonic || sumPt.StartTime == nil || !sumPt.StartTime.Equal(time.Unix(0, int64(startNs)).UTC()) {
			t.Fatalf("unexpected sum fidelity: %+v", sumPt)
		}
		if sumPt.ScopeName != "runtime-meter" || sumPt.ScopeVersion != "1.2.3" {
			t.Fatalf("unexpected metric scope: %+v", sumPt)
		}

		histPt := flusher.metrics[1]
		if histPt.AggregationTemporality != "DELTA" || histPt.Histogram == nil {
			t.Fatalf("unexpected histogram metadata: %+v", histPt)
		}
		if histPt.Histogram.Count != 4 || *histPt.Histogram.Sum != 45 || *histPt.Histogram.Min != 2 || *histPt.Histogram.Max != 25 ||
			!reflect.DeepEqual(histPt.Histogram.ExplicitBounds, []float64{5, 10, 25}) ||
			!reflect.DeepEqual(histPt.Histogram.BucketCounts, []uint64{1, 1, 2, 0}) {
			t.Fatalf("unexpected histogram buckets: %+v", histPt.Histogram)
		}

		expPt := flusher.metrics[2]
		if expPt.AggregationTemporality != "CUMULATIVE" || expPt.Histogram == nil {
			t.Fatalf("unexpected exp histogram metadata: %+v", expPt)
		}
		if expPt.Histogram.Scale != 2 || expPt.Histogram.ZeroCount != 1 || expPt.Histogram.ZeroThreshold != 0.001 ||
			expPt.Histogram.Positive == nil || expPt.Histogram.Positive.Offset != -1 ||
			!reflect.DeepEqual(expPt.Histogram.Positive.BucketCounts, []uint64{2, 2}) {
			t.Fatalf("unexpected exp histogram data: %+v", expPt.Histogram)
		}
	})

	t.Run("logs severity_number, observed_timestamp, event_name, scope, zero timestamp fallback", func(t *testing.T) {
		h, buf, flusher := newTestHandlerAndFlusher()
		before := time.Now().UTC().Add(-time.Second)
		reqMsg := &collogspb.ExportLogsServiceRequest{
			ResourceLogs: []*logspb.ResourceLogs{{
				Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", "auth")}},
				ScopeLogs: []*logspb.ScopeLogs{{
					Scope: &commonpb.InstrumentationScope{Name: "slog-bridge", Version: "0.2.0"},
					LogRecords: []*logspb.LogRecord{
						{
							TimeUnixNano:         startNs,
							ObservedTimeUnixNano: endNs,
							SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_WARN3,
							SeverityText:         "WARN",
							EventName:            "auth.token.refresh",
							Body:                 &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "refreshed"}},
						},
						{
							// Both TimeUnixNano and ObservedTimeUnixNano zero -> fallback to ingest receive time
							SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO,
							Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "no-ts"}},
						},
					},
				}},
			}},
		}

		payload := encodeOTLPRequest(t, reqMsg, wireCases[0])
		req := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		rec := httptest.NewRecorder()
		h.HandleLogs(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if err := buf.Flush(context.Background()); err != nil {
			t.Fatalf("flush: %v", err)
		}
		if len(flusher.logs) != 2 {
			t.Fatalf("got %d logs, want 2", len(flusher.logs))
		}

		l0 := flusher.logs[0]
		if l0.SeverityNumber != int32(logspb.SeverityNumber_SEVERITY_NUMBER_WARN3) ||
			l0.EventName != "auth.token.refresh" ||
			l0.ScopeName != "slog-bridge" || l0.ScopeVersion != "0.2.0" {
			t.Fatalf("unexpected l0 fields: %+v", l0)
		}
		if l0.ObservedTimestamp == nil || !l0.ObservedTimestamp.Equal(time.Unix(0, int64(endNs)).UTC()) {
			t.Fatalf("unexpected l0.ObservedTimestamp: %v", l0.ObservedTimestamp)
		}

		l1 := flusher.logs[1]
		if l1.Timestamp.IsZero() || l1.Timestamp.Before(before) {
			t.Fatalf("expected ingest fallback timestamp >= %v, got %v", before, l1.Timestamp)
		}
		if l1.ObservedTimestamp != nil {
			t.Fatalf("expected nil ObservedTimestamp when unset, got %v", l1.ObservedTimestamp)
		}
	})
}

func TestHandleOTLPJSONLogsAcceptsCanonicalHexIDs(t *testing.T) {
	h, buf, flusher := newTestHandlerAndFlusher()
	raw := `{"resourceLogs":[{"scopeLogs":[{"logRecords":[{
		"timeUnixNano":"1700000000000000000",
		"traceId":"11112222333344445555666677778888",
		"spanId":"0202020202020202",
		"body":{"stringValue":"hex ids"}
	}]}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/logs", strings.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.HandleLogs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if err := buf.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(flusher.logs) != 1 ||
		flusher.logs[0].TraceID != "11112222333344445555666677778888" ||
		flusher.logs[0].SpanID != "0202020202020202" {
		t.Fatalf("log IDs = %+v", flusher.logs)
	}
}

func TestHandleOTLPDeflateZstdAndBackpressure(t *testing.T) {
	t.Run("deflate (zlib and raw) and zstd encodings succeed", func(t *testing.T) {
		rawJSON := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"comp-svc"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"1700000000000000000","severityText":"INFO","body":{"stringValue":"compressed-ok"}}]}]}]}`)

		cases := []struct {
			name     string
			encoding string
			payload  []byte
		}{
			{name: "deflate-zlib", encoding: "deflate", payload: zlibCompress(t, rawJSON)},
			{name: "deflate-raw", encoding: "deflate", payload: rawDeflateCompress(t, rawJSON)},
			{name: "zstd", encoding: "zstd", payload: zstdCompress(t, rawJSON)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h, buf, flusher := newTestHandlerAndFlusher()
				req := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(tc.payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Content-Encoding", tc.encoding)
				rec := httptest.NewRecorder()
				h.HandleLogs(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
				}
				if err := buf.Flush(context.Background()); err != nil {
					t.Fatalf("flush: %v", err)
				}
				if len(flusher.logs) != 1 || flusher.logs[0].Body != "compressed-ok" {
					t.Fatalf("unexpected logs: %+v", flusher.logs)
				}
			})
		}
	})

	t.Run("corrupt deflate/zstd return 400 and decompression bombs return 413", func(t *testing.T) {
		flusher := &captureFlusher{}
		buf := NewBuffer(100, time.Minute, flusher)
		h := &OTLPHandler{buffer: buf, maxBodyBytes: 256}

		for _, enc := range []string{"deflate", "zstd"} {
			reqBad := httptest.NewRequest(http.MethodPost, "/v1/logs", strings.NewReader("not-valid-compressed"))
			reqBad.Header.Set("Content-Type", "application/json")
			reqBad.Header.Set("Content-Encoding", enc)
			recBad := httptest.NewRecorder()
			h.HandleLogs(recBad, reqBad)
			if recBad.Code != http.StatusBadRequest {
				t.Fatalf("corrupt %s status = %d, want 400", enc, recBad.Code)
			}
		}

		deflateBomb := zlibCompress(t, bytes.Repeat([]byte(" "), 2048))
		if len(deflateBomb) >= 256 {
			t.Fatalf("expected compressed deflate bomb < 256 bytes, got %d", len(deflateBomb))
		}
		reqDefBomb := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(deflateBomb))
		reqDefBomb.Header.Set("Content-Type", "application/json")
		reqDefBomb.Header.Set("Content-Encoding", "deflate")
		recDefBomb := httptest.NewRecorder()
		h.HandleLogs(recDefBomb, reqDefBomb)
		if recDefBomb.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("deflate bomb status = %d, want 413", recDefBomb.Code)
		}

		zstdBomb := zstdCompress(t, bytes.Repeat([]byte(" "), 2048))
		if len(zstdBomb) >= 256 {
			t.Fatalf("expected compressed zstd bomb < 256 bytes, got %d", len(zstdBomb))
		}
		reqZstdBomb := httptest.NewRequest(http.MethodPost, "/v1/logs", bytes.NewReader(zstdBomb))
		reqZstdBomb.Header.Set("Content-Type", "application/json")
		reqZstdBomb.Header.Set("Content-Encoding", "zstd")
		recZstdBomb := httptest.NewRecorder()
		h.HandleLogs(recZstdBomb, reqZstdBomb)
		if recZstdBomb.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("zstd bomb status = %d, want 413", recZstdBomb.Code)
		}
	})

	t.Run("full buffer returns 429 with Retry-After while empty valid batch still returns 200", func(t *testing.T) {
		flusher := &captureFlusher{}
		buf := NewBufferWithMaxRecords(100, 1, 3*time.Second, flusher)
		h := NewOTLPHandler(buf)

		oneTrace := encodeOTLPRequest(t, &coltracepb.ExportTraceServiceRequest{
			ResourceSpans: []*tracepb.ResourceSpans{{
				ScopeSpans: []*tracepb.ScopeSpans{{
					Spans: []*tracepb.Span{{
						TraceId: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
						SpanId:  []byte{1, 2, 3, 4, 5, 6, 7, 8},
						Name:    "s1",
					}},
				}},
			}},
		}, wireCases[0])

		// First trace fills buffer (1/1)
		req1 := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(oneTrace))
		req1.Header.Set("Content-Type", "application/x-protobuf")
		rec1 := httptest.NewRecorder()
		h.HandleTraces(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("first trace status = %d, want 200", rec1.Code)
		}

		// Second trace exceeds buffer -> 429 with Retry-After
		req2 := httptest.NewRequest(http.MethodPost, "/v1/traces", bytes.NewReader(oneTrace))
		req2.Header.Set("Content-Type", "application/x-protobuf")
		rec2 := httptest.NewRecorder()
		h.HandleTraces(rec2, req2)
		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("full buffer status = %d, want 429", rec2.Code)
		}
		if rec2.Header().Get("Retry-After") != "3" {
			t.Fatalf("Retry-After = %q, want 3", rec2.Header().Get("Retry-After"))
		}

		// Empty valid batch still returns 200
		emptyReq := httptest.NewRequest(http.MethodPost, "/v1/traces", strings.NewReader("{}"))
		emptyReq.Header.Set("Content-Type", "application/json")
		emptyRec := httptest.NewRecorder()
		h.HandleTraces(emptyRec, emptyReq)
		if emptyRec.Code != http.StatusOK {
			t.Fatalf("empty batch on full buffer status = %d, want 200", emptyRec.Code)
		}
	})
}
