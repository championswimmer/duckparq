package ingest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DataDog/agent-payload/v5/gogen"
	"github.com/klauspost/compress/zstd"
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
			},
			{
				"metric": "untagged.duration",
				"points": [[1700000005, [2, 2]]]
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

	// A truncated protobuf sketch is rejected rather than silently acknowledged.
	reqSkPB := httptest.NewRequest(http.MethodPost, "/api/v1/sketches", bytes.NewReader([]byte{0x0a, 0x02, 0x08}))
	reqSkPB.Header.Set("Content-Type", "application/x-protobuf")
	recSkPB := httptest.NewRecorder()
	dd.HandleSketches(recSkPB, reqSkPB)
	if recSkPB.Code != http.StatusBadRequest || !strings.Contains(recSkPB.Body.String(), "invalid Datadog sketches protobuf") {
		t.Fatalf("malformed protobuf sketch = %d (%s), want useful 400", recSkPB.Code, recSkPB.Body.String())
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.metrics) != 3 {
		t.Fatalf("got %d metrics, want 3", len(flusher.metrics))
	}

	d0 := flusher.metrics[0]
	if d0.Type != "histogram" || d0.ServiceName != "checkout" || d0.Value != 20.0 || d0.Histogram == nil || d0.Histogram.Count != 3 || *d0.Histogram.Min != 10 || *d0.Histogram.Max != 30 {
		t.Fatalf("unexpected distribution metric: %+v", d0)
	}
	if len(d0.Histogram.BucketKeys) == 0 || len(d0.Histogram.BucketCounts) != len(d0.Histogram.BucketKeys) || d0.Histogram.BucketMapping == "" {
		t.Fatalf("raw distribution bins were not retained: %+v", d0.Histogram)
	}
	if d0.Histogram.Kind != HistogramKindRawBounded {
		t.Fatalf("raw distribution kind = %q, want %q", d0.Histogram.Kind, HistogramKindRawBounded)
	}
	var bucketPopulation uint64
	for _, count := range d0.Histogram.BucketCounts {
		bucketPopulation += count
	}
	if bucketPopulation != 3 {
		t.Fatalf("raw distribution bin population = %d, want 3", bucketPopulation)
	}

	untagged := flusher.metrics[1]
	if untagged.ServiceName != "unknown" || untagged.Histogram == nil || untagged.Histogram.Count != 2 {
		t.Fatalf("unexpected untagged distribution metric: %+v", untagged)
	}

	s0 := flusher.metrics[2]
	if s0.Type != "histogram" || s0.ServiceName != "inventory" || s0.Value != 5.0 || s0.Histogram == nil || s0.Histogram.Count != 4 {
		t.Fatalf("unexpected sketch metric: %+v", s0)
	}
	if s0.Histogram.BucketKeys != nil || s0.Histogram.BucketCounts != nil {
		t.Fatalf("summary-only sketch unexpectedly acquired bins: %+v", s0.Histogram)
	}
	if s0.Histogram.Kind != HistogramKindDatadogSummary {
		t.Fatalf("summary-only sketch kind = %q, want %q", s0.Histogram.Kind, HistogramKindDatadogSummary)
	}
}

func TestDatadogMetricsAgentProtobufSeriesAndSketch(t *testing.T) {
	flusher := &captureFlusher{}
	buf := NewBuffer(100, time.Minute, flusher)
	dd := NewDatadogHandler(buf)

	seriesPayload := &gogen.MetricPayload{Series: []*gogen.MetricPayload_MetricSeries{{
		Metric:    "agent.requests.count",
		Type:      gogen.MetricPayload_COUNT,
		Points:    []*gogen.MetricPayload_MetricPoint{{Timestamp: 1700000100, Value: 7}},
		Tags:      []string{"service:edge", "env:prod"},
		Resources: []*gogen.MetricPayload_Resource{{Type: "host", Name: "edge-1"}},
		Unit:      "request",
		Interval:  10,
	}}}
	seriesBytes, err := seriesPayload.Marshal()
	if err != nil {
		t.Fatalf("marshal series payload: %v", err)
	}
	seriesReq := httptest.NewRequest(http.MethodPost, "/api/v2/series", bytes.NewReader(compressGzipBytes(t, seriesBytes)))
	seriesReq.Header.Set("Content-Type", "application/x-protobuf")
	seriesReq.Header.Set("Content-Encoding", "gzip")
	seriesRec := httptest.NewRecorder()
	dd.HandleSeriesV2(seriesRec, seriesReq)
	if seriesRec.Code != http.StatusAccepted {
		t.Fatalf("protobuf series = %d (%s), want 202", seriesRec.Code, seriesRec.Body.String())
	}

	sketchPayload := &gogen.SketchPayload{Sketches: []gogen.SketchPayload_Sketch{{
		Metric: "agent.request.latency",
		Host:   "edge-1",
		Tags:   []string{"service:edge", "env:prod"},
		Dogsketches: []gogen.SketchPayload_Sketch_Dogsketch{{
			Ts:  1700000110,
			Cnt: 6,
			Min: 3,
			Max: 20,
			Avg: 9,
			Sum: 54,
			K:   []int32{-2, 7, 42},
			N:   []uint32{1, 2, 3},
		}},
	}}}
	sketchBytes, err := sketchPayload.Marshal()
	if err != nil {
		t.Fatalf("marshal sketch payload: %v", err)
	}
	sketchReq := httptest.NewRequest(http.MethodPost, "/api/v1/sketches", bytes.NewReader(compressZstdBytes(t, sketchBytes)))
	sketchReq.Header.Set("Content-Type", "application/x-protobuf")
	sketchReq.Header.Set("Content-Encoding", "zstd")
	sketchRec := httptest.NewRecorder()
	dd.HandleSketches(sketchRec, sketchReq)
	if sketchRec.Code != http.StatusAccepted {
		t.Fatalf("protobuf sketch = %d (%s), want 202", sketchRec.Code, sketchRec.Body.String())
	}

	if err := buf.Flush(t.Context()); err != nil {
		t.Fatalf("buf.Flush: %v", err)
	}
	if len(flusher.metrics) != 2 {
		t.Fatalf("got %d metrics, want 2", len(flusher.metrics))
	}
	series := flusher.metrics[0]
	if series.Name != "agent.requests.count" || series.Type != "sum" || series.Value != 7 || series.ServiceName != "edge" ||
		series.Unit != "request" || series.Attributes["host"] != "edge-1" || series.Attributes["interval"] != "10" {
		t.Fatalf("unexpected Agent series: %+v", series)
	}
	sketch := flusher.metrics[1]
	if sketch.Type != "histogram" || sketch.ServiceName != "edge" || sketch.Value != 9 || sketch.Histogram == nil || sketch.Histogram.Count != 6 {
		t.Fatalf("unexpected Agent sketch: %+v", sketch)
	}
	if sketch.Histogram.BucketMapping != "datadog.ddsketch" ||
		!equalInt32s(sketch.Histogram.BucketKeys, []int32{-2, 7, 42}) ||
		!equalUint64s(sketch.Histogram.BucketCounts, []uint64{1, 2, 3}) ||
		sketch.Histogram.Kind != HistogramKindDatadogDDSketch {
		t.Fatalf("unexpected Agent sketch bins: %+v", sketch.Histogram)
	}
}

func TestDatadogSketchOptionalSummaryFields(t *testing.T) {
	zero := 0.0
	metrics, err := normalizeDatadogSketches([]ddSketchSeries{{
		Metric: "zeroed.summary",
		Distributions: []ddSketchBucket{{
			TS:  1700000000,
			Cnt: 0,
			Sum: &zero,
		}},
	}}, time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 1 || metrics[0].Histogram == nil {
		t.Fatalf("normalizeDatadogSketches = %+v", metrics)
	}
	hist := metrics[0].Histogram
	if hist.Sum == nil || *hist.Sum != 0 {
		t.Fatalf("explicit zero sum was not preserved: %+v", hist)
	}
	if hist.Min != nil || hist.Max != nil {
		t.Fatalf("missing extrema became zero: %+v", hist)
	}
	if metrics[0].Attributes["histogram.sum"] != "0" {
		t.Fatalf("generated zero sum missing from attributes: %+v", metrics[0].Attributes)
	}
	if _, ok := metrics[0].Attributes["histogram.min"]; ok {
		t.Fatalf("missing minimum generated as zero: %+v", metrics[0].Attributes)
	}
}

func compressZstdBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	enc, err := zstd.NewWriter(&out)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	if _, err := enc.Write(raw); err != nil {
		t.Fatalf("zstd.Write: %v", err)
	}
	if err := enc.Close(); err != nil {
		t.Fatalf("zstd.Close: %v", err)
	}
	return out.Bytes()
}

func equalInt32s(got, want []int32) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func equalUint64s(got, want []uint64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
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
