package ingest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDatadogMetricsSeriesV2AndV1(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBuffer(100, time.Minute, flusher)
	dd := NewDatadogHandler(buf)

	v2Payload := `{
		"series": [
			{
				"metric": "http.requests.total",
				"type": 1,
				"points": [{"timestamp": 1700000000, "value": 42}],
				"resources": [{"name": "api-node-1", "type": "host"}],
				"tags": ["service:orders", "env:prod"],
				"unit": "request",
				"interval": 10,
				"source_type_name": "datadog"
			},
			{
				"metric": "system.cpu.idle",
				"type": "gauge",
				"points": [{"timestamp": 1700000010, "value": 78.5}],
				"resources": [{"name": "db-host-2", "type": "host"}],
				"tags": ["env:prod"]
			},
			{
				"metric": "queue.rate",
				"type": 2,
				"points": [{"timestamp": 1700000020, "value": 3.25}]
			}
		]
	}`

	reqV2 := httptest.NewRequest(http.MethodPost, "/api/v2/series", bytes.NewReader(compressGzipBytes(t, []byte(v2Payload))))
	reqV2.Header.Set("Content-Type", "application/json")
	reqV2.Header.Set("Content-Encoding", "gzip")
	recV2 := httptest.NewRecorder()
	dd.HandleSeriesV2(recV2, reqV2)
	if recV2.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v2/series = %d, want 202 (%s)", recV2.Code, recV2.Body.String())
	}
	var respV2 map[string][]string
	if err := json.Unmarshal(recV2.Body.Bytes(), &respV2); err != nil || respV2["errors"] == nil || len(respV2["errors"]) != 0 {
		t.Fatalf("unexpected v2 response: %s", recV2.Body.String())
	}

	v1Payload := `{
		"series": [
			{
				"metric": "legacy.latency",
				"type": "gauge",
				"points": [[1700000030, 12.5], [1700000040, 15.0]],
				"host": "worker-1",
				"tags": ["service:billing", "region:us-east"],
				"unit": "ms"
			}
		]
	}`
	reqV1 := httptest.NewRequest(http.MethodPost, "/api/v1/series", bytes.NewReader(compressZlibBytes(t, []byte(v1Payload))))
	reqV1.Header.Set("Content-Type", "application/json")
	reqV1.Header.Set("Content-Encoding", "deflate")
	recV1 := httptest.NewRecorder()
	dd.HandleSeriesV1(recV1, reqV1)
	if recV1.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/series = %d, want 202 (%s)", recV1.Code, recV1.Body.String())
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.metrics) != 5 {
		t.Fatalf("got %d metrics, want 5", len(flusher.metrics))
	}

	m0 := flusher.metrics[0]
	if m0.Name != "http.requests.total" || m0.ServiceName != "orders" || m0.Type != "sum" || !m0.IsMonotonic || m0.AggregationTemporality != "DELTA" || m0.Unit != "request" {
		t.Fatalf("unexpected metric[0]: %+v", m0)
	}
	if m0.Attributes["host"] != "api-node-1" || m0.Attributes["interval"] != "10" {
		t.Fatalf("unexpected metric[0] attributes: %+v", m0.Attributes)
	}

	// Fallback to host when service tag is missing
	m1 := flusher.metrics[1]
	if m1.ServiceName != "db-host-2" || m1.Type != "gauge" {
		t.Fatalf("unexpected metric[1]: %+v", m1)
	}

	// Fallback to "unknown" when both service and host are missing
	m2 := flusher.metrics[2]
	if m2.ServiceName != "unknown" || m2.Attributes["dd.metric_type"] != "rate" {
		t.Fatalf("unexpected metric[2]: %+v", m2)
	}

	// V1 points
	m3, m4 := flusher.metrics[3], flusher.metrics[4]
	if m3.ServiceName != "billing" || m3.Value != 12.5 || m4.Value != 15.0 || m3.Unit != "ms" {
		t.Fatalf("unexpected v1 metrics: %+v, %+v", m3, m4)
	}
}

func TestDatadogMetricsDistributionPointsAndSketches(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBuffer(100, time.Minute, flusher)
	dd := NewDatadogHandler(buf)

	distPayload := `{
		"series": [
			{
				"metric": "request.duration",
				"points": [[1700000000, [10, 20, 30]]],
				"host": "web-1",
				"tags": ["service:checkout"],
				"unit": "ms"
			}
		]
	}`
	reqDist := httptest.NewRequest(http.MethodPost, "/api/v1/distribution_points", strings.NewReader(distPayload))
	reqDist.Header.Set("Content-Type", "application/json")
	recDist := httptest.NewRecorder()
	dd.HandleDistributionPoints(recDist, reqDist)
	if recDist.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/distribution_points = %d, want 202 (%s)", recDist.Code, recDist.Body.String())
	}

	sketchesJSON := `{
		"sketches": [
			{
				"metric": "db.query.time",
				"host": "db-1",
				"tags": ["service:inventory"],
				"distributions": [
					{"ts": 1700000010, "cnt": 4, "min": 2.0, "max": 10.0, "sum": 20.0, "avg": 5.0}
				]
			}
		]
	}`
	reqSkJSON := httptest.NewRequest(http.MethodPost, "/api/v1/sketches", strings.NewReader(sketchesJSON))
	reqSkJSON.Header.Set("Content-Type", "application/json")
	recSkJSON := httptest.NewRecorder()
	dd.HandleSketches(recSkJSON, reqSkJSON)
	if recSkJSON.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/sketches json = %d, want 202 (%s)", recSkJSON.Code, recSkJSON.Body.String())
	}

	// Protobuf sketches from Datadog Agent are accepted gracefully with 202.
	reqSkPB := httptest.NewRequest(http.MethodPost, "/api/v1/sketches", bytes.NewReader([]byte{0x0a, 0x02, 0x08, 0x01}))
	reqSkPB.Header.Set("Content-Type", "application/x-protobuf")
	recSkPB := httptest.NewRecorder()
	dd.HandleSketches(recSkPB, reqSkPB)
	if recSkPB.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/sketches protobuf = %d, want 202", recSkPB.Code)
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.metrics) != 2 {
		t.Fatalf("got %d metrics, want 2", len(flusher.metrics))
	}

	d0 := flusher.metrics[0]
	if d0.Type != "histogram" || d0.ServiceName != "checkout" || d0.Value != 20.0 || d0.Histogram == nil || d0.Histogram.Count != 3 || *d0.Histogram.Min != 10 || *d0.Histogram.Max != 30 {
		t.Fatalf("unexpected distribution metric: %+v", d0)
	}

	s0 := flusher.metrics[1]
	if s0.Type != "histogram" || s0.ServiceName != "inventory" || s0.Value != 5.0 || s0.Histogram == nil || s0.Histogram.Count != 4 {
		t.Fatalf("unexpected sketch metric: %+v", s0)
	}
}

func TestDatadogMetricsErrorsAndBackpressure(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBufferWithMaxRecords(100, 1, 4*time.Second, flusher)
	dd := NewDatadogHandler(buf)

	badReq := httptest.NewRequest(http.MethodPost, "/api/v2/series", strings.NewReader("{bad"))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	dd.HandleSeriesV2(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("malformed v2 series = %d, want 400", badRec.Code)
	}

	mReq := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/series", strings.NewReader(`{"series":[{"metric":"m1","points":[[1700000000,1]]}]}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		dd.HandleSeriesV1(rec, req)
		return rec
	}
	if rec1 := mReq(); rec1.Code != http.StatusAccepted {
		t.Fatalf("first series = %d, want 202", rec1.Code)
	}
	rec2 := mReq()
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("full buffer = %d, want 429", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") != "4" {
		t.Fatalf("Retry-After = %q, want 4", rec2.Header().Get("Retry-After"))
	}
}
