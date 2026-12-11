package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DataDog/agent-payload/v5/gogen"
)

type flexMetricType string

func (t *flexMetricType) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*t = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*t = flexMetricType(strings.ToLower(strings.TrimSpace(s)))
		return nil
	}
	var code int
	if err := json.Unmarshal(trimmed, &code); err != nil {
		return err
	}
	switch code {
	case 0:
		*t = "unspecified"
	case 1:
		*t = "count"
	case 2:
		*t = "rate"
	case 3:
		*t = "gauge"
	default:
		*t = "unspecified"
	}
	return nil
}

type ddSeriesV2Payload struct {
	Series []ddSeriesV2 `json:"series"`
}

type ddSeriesV2 struct {
	Metric         string         `json:"metric"`
	Type           flexMetricType `json:"type"`
	Points         []ddPointV2    `json:"points"`
	Resources      []ddResourceV2 `json:"resources"`
	Tags           []string       `json:"tags"`
	Unit           string         `json:"unit"`
	Interval       int64          `json:"interval"`
	SourceTypeName string         `json:"source_type_name"`
}

type ddPointV2 struct {
	Timestamp float64 `json:"timestamp"`
	Value     float64 `json:"value"`
}

type ddResourceV2 struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type ddSeriesV1Payload struct {
	Series []ddSeriesV1 `json:"series"`
}

type ddSeriesV1 struct {
	Metric         string         `json:"metric"`
	Type           flexMetricType `json:"type"`
	Points         [][]float64    `json:"points"`
	Host           string         `json:"host"`
	Tags           []string       `json:"tags"`
	Unit           string         `json:"unit"`
	Interval       int64          `json:"interval"`
	SourceTypeName string         `json:"source_type_name"`
}

type ddDistPointsPayload struct {
	Series []ddDistSeries `json:"series"`
}

type ddDistSeries struct {
	Metric string        `json:"metric"`
	Points []ddDistPoint `json:"points"`
	Host   string        `json:"host"`
	Tags   []string      `json:"tags"`
	Unit   string        `json:"unit"`
}

type ddDistPoint struct {
	Timestamp float64
	Values    []float64
}

func (p *ddDistPoint) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) < 2 {
		return errors.New("distribution point must have [timestamp, values]")
	}
	if err := json.Unmarshal(raw[0], &p.Timestamp); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(raw[1])
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return json.Unmarshal(trimmed, &p.Values)
	}
	var single float64
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return err
	}
	p.Values = []float64{single}
	return nil
}

type ddSketchesPayload struct {
	Sketches []ddSketchSeries `json:"sketches"`
}

type ddSketchSeries struct {
	Metric        string           `json:"metric"`
	Host          string           `json:"host"`
	Tags          []string         `json:"tags"`
	Unit          string           `json:"unit"`
	Distributions []ddSketchBucket `json:"distributions"`
	Dogsketches   []ddSketchBucket `json:"dogsketches"`
}

type ddSketchBucket struct {
	TS           float64   `json:"ts"`
	Cnt          uint64    `json:"cnt"`
	Min          *float64  `json:"min,omitempty"`
	Max          *float64  `json:"max,omitempty"`
	Sum          *float64  `json:"sum,omitempty"`
	Avg          *float64  `json:"avg,omitempty"`
	V            []float64 `json:"v,omitempty"`
	G            []uint32  `json:"g,omitempty"`
	Delta        []uint32  `json:"delta,omitempty"`
	Buf          []float64 `json:"buf,omitempty"`
	K            []int32   `json:"k,omitempty"`
	N            []uint32  `json:"n,omitempty"`
	invalidCount bool
}

// HandleSeriesV2 accepts Datadog Metrics v2 JSON and Agent protobuf payloads
// on POST /api/v2/series.
func (h *DatadogHandler) HandleSeriesV2(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, true)
	if !ok {
		return
	}

	now := time.Now().UTC()
	var metrics []MetricPoint
	if isDatadogJSONPayload(mediaType, body) {
		var payload ddSeriesV2Payload
		if len(bytes.TrimSpace(body)) > 0 {
			if err := json.Unmarshal(body, &payload); err != nil {
				http.Error(w, "invalid Datadog series v2 JSON payload", http.StatusBadRequest)
				return
			}
		}
		metrics = normalizeDatadogSeriesV2(payload.Series, now)
	} else {
		var payload gogen.MetricPayload
		if len(bytes.TrimSpace(body)) > 0 {
			if err := payload.Unmarshal(body); err != nil {
				http.Error(w, fmt.Sprintf("invalid Datadog series v2 protobuf payload: %v", err), http.StatusBadRequest)
				return
			}
		} else {
			writeDatadogJSON(w, http.StatusAccepted, map[string]any{"errors": []string{}})
			return
		}
		if len(payload.GetSeries()) == 0 {
			http.Error(w, "unsupported Datadog series v2 protobuf payload: no series", http.StatusBadRequest)
			return
		}
		var err error
		metrics, err = normalizeDatadogProtoSeries(payload.GetSeries(), now)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	h.enqueueMetricsAndRespond(w, metrics)
}

func normalizeDatadogSeriesV2(series []ddSeriesV2, now time.Time) []MetricPoint {
	var metrics []MetricPoint
	for _, s := range series {
		if s.Metric == "" {
			continue
		}
		attrs := make(map[string]string)
		parseDDTagSlice(s.Tags, attrs)

		var host, resService string
		for _, res := range s.Resources {
			resType := strings.TrimSpace(res.Type)
			resName := strings.TrimSpace(res.Name)
			if resName == "" {
				continue
			}
			switch resType {
			case "host":
				host = resName
				attrs["host"] = resName
			case "service":
				resService = resName
				attrs["resource.service"] = resName
			default:
				if resType != "" {
					attrs["resource."+resType] = resName
				}
			}
		}
		if s.SourceTypeName != "" {
			attrs["source_type_name"] = s.SourceTypeName
		}
		if s.Interval > 0 {
			attrs["interval"] = strconv.FormatInt(s.Interval, 10)
		}

		serviceName := firstNonEmpty(attrs["service"], resService, host, "unknown")
		metricType, temporality, monotonic, ddTypeAttr := mapDatadogMetricType(string(s.Type))
		if ddTypeAttr != "" {
			attrs["dd.metric_type"] = ddTypeAttr
		}

		for _, pt := range s.Points {
			ts := now
			if parsed, ok := epochFloatToTime(pt.Timestamp); ok {
				ts = parsed
			}
			metrics = append(metrics, MetricPoint{
				Name:                   s.Metric,
				ServiceName:            serviceName,
				Type:                   metricType,
				Timestamp:              ts,
				Value:                  pt.Value,
				Unit:                   s.Unit,
				AggregationTemporality: temporality,
				IsMonotonic:            monotonic,
				Attributes:             cloneOrNilMap(attrs),
			})
		}
	}

	return metrics
}

func normalizeDatadogProtoSeries(series []*gogen.MetricPayload_MetricSeries, now time.Time) ([]MetricPoint, error) {
	normalized := make([]ddSeriesV2, 0, len(series))
	for _, s := range series {
		if s == nil {
			continue
		}
		switch s.GetType() {
		case gogen.MetricPayload_UNSPECIFIED, gogen.MetricPayload_COUNT, gogen.MetricPayload_RATE, gogen.MetricPayload_GAUGE:
		default:
			return nil, fmt.Errorf("unsupported Datadog series protobuf metric type %d", s.GetType())
		}
		points := make([]ddPointV2, 0, len(s.GetPoints()))
		for _, point := range s.GetPoints() {
			if point != nil {
				if value := point.GetValue(); math.IsNaN(value) || math.IsInf(value, 0) {
					return nil, fmt.Errorf("invalid Datadog series %q: point value is not finite", s.GetMetric())
				}
				points = append(points, ddPointV2{
					Timestamp: float64(point.GetTimestamp()),
					Value:     point.GetValue(),
				})
			}
		}
		resources := make([]ddResourceV2, 0, len(s.GetResources()))
		for _, resource := range s.GetResources() {
			if resource != nil {
				resources = append(resources, ddResourceV2{
					Name: resource.GetName(),
					Type: resource.GetType(),
				})
			}
		}
		normalized = append(normalized, ddSeriesV2{
			Metric:         s.GetMetric(),
			Type:           flexMetricType(strings.ToLower(s.GetType().String())),
			Points:         points,
			Resources:      resources,
			Tags:           s.GetTags(),
			Unit:           s.GetUnit(),
			Interval:       s.GetInterval(),
			SourceTypeName: s.GetSourceTypeName(),
		})
	}
	return normalizeDatadogSeriesV2(normalized, now), nil
}

// HandleSeriesV1 accepts Datadog Metrics v1 JSON payloads on POST /api/v1/series.
func (h *DatadogHandler) HandleSeriesV1(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, false)
	if !ok {
		return
	}
	if mediaType != "" && mediaType != contentTypeJSON {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	var payload ddSeriesV1Payload
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "invalid Datadog series v1 payload", http.StatusBadRequest)
			return
		}
	}

	now := time.Now().UTC()
	var metrics []MetricPoint
	for _, s := range payload.Series {
		if s.Metric == "" {
			continue
		}
		attrs := make(map[string]string)
		parseDDTagSlice(s.Tags, attrs)
		host := strings.TrimSpace(s.Host)
		if host != "" {
			attrs["host"] = host
		}
		if s.SourceTypeName != "" {
			attrs["source_type_name"] = s.SourceTypeName
		}
		if s.Interval > 0 {
			attrs["interval"] = strconv.FormatInt(s.Interval, 10)
		}

		serviceName := firstNonEmpty(attrs["service"], host, "unknown")
		metricType, temporality, monotonic, ddTypeAttr := mapDatadogMetricType(string(s.Type))
		if ddTypeAttr != "" {
			attrs["dd.metric_type"] = ddTypeAttr
		}

		for _, pt := range s.Points {
			if len(pt) < 2 {
				continue
			}
			ts := now
			if parsed, ok := epochFloatToTime(pt[0]); ok {
				ts = parsed
			}
			metrics = append(metrics, MetricPoint{
				Name:                   s.Metric,
				ServiceName:            serviceName,
				Type:                   metricType,
				Timestamp:              ts,
				Value:                  pt[1],
				Unit:                   s.Unit,
				AggregationTemporality: temporality,
				IsMonotonic:            monotonic,
				Attributes:             cloneOrNilMap(attrs),
			})
		}
	}

	h.enqueueMetricsAndRespond(w, metrics)
}

// HandleDistributionPoints accepts Datadog distribution points on POST /api/v1/distribution_points.
func (h *DatadogHandler) HandleDistributionPoints(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, false)
	if !ok {
		return
	}
	if mediaType != "" && mediaType != contentTypeJSON {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	var payload ddDistPointsPayload
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "invalid Datadog distribution_points payload", http.StatusBadRequest)
			return
		}
	}

	now := time.Now().UTC()
	var metrics []MetricPoint
	for _, s := range payload.Series {
		if s.Metric == "" {
			continue
		}
		baseAttrs := make(map[string]string)
		parseDDTagSlice(s.Tags, baseAttrs)
		host := strings.TrimSpace(s.Host)
		if host != "" {
			baseAttrs["host"] = host
		}
		serviceName := firstNonEmpty(baseAttrs["service"], host, "unknown")

		for _, pt := range s.Points {
			if len(pt.Values) == 0 {
				continue
			}
			ts := now
			if parsed, ok := epochFloatToTime(pt.Timestamp); ok {
				ts = parsed
			}

			var sum float64
			minVal, maxVal := pt.Values[0], pt.Values[0]
			for _, v := range pt.Values {
				sum += v
				if v < minVal {
					minVal = v
				}
				if v > maxVal {
					maxVal = v
				}
			}
			cnt := uint64(len(pt.Values))
			keys, counts := rawDistributionBins(pt.Values)
			hist := &HistogramData{
				Kind:          HistogramKindRawBounded,
				Count:         cnt,
				Sum:           &sum,
				Min:           &minVal,
				Max:           &maxVal,
				BucketKeys:    keys,
				BucketCounts:  counts,
				BucketMapping: rawDistributionBucketMapping,
			}

			attrs := maps.Clone(baseAttrs)
			attrs["histogram.count"] = strconv.FormatUint(cnt, 10)
			attrs["histogram.sum"] = strconv.FormatFloat(sum, 'g', -1, 64)
			attrs["histogram.min"] = strconv.FormatFloat(minVal, 'g', -1, 64)
			attrs["histogram.max"] = strconv.FormatFloat(maxVal, 'g', -1, 64)

			metrics = append(metrics, MetricPoint{
				Name:                   s.Metric,
				ServiceName:            serviceName,
				Type:                   "histogram",
				Timestamp:              ts,
				Value:                  sum / float64(cnt),
				Unit:                   s.Unit,
				AggregationTemporality: "DELTA",
				Attributes:             attrs,
				Histogram:              hist,
			})
		}
	}

	h.enqueueMetricsAndRespond(w, metrics)
}

// HandleSketches accepts Datadog JSON and Agent protobuf sketches on POST
// /api/v1/sketches.
func (h *DatadogHandler) HandleSketches(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, true)
	if !ok {
		return
	}

	now := time.Now().UTC()
	var payload ddSketchesPayload
	if isDatadogJSONPayload(mediaType, body) {
		if len(bytes.TrimSpace(body)) > 0 {
			if err := json.Unmarshal(body, &payload); err != nil {
				http.Error(w, "invalid Datadog sketches JSON payload", http.StatusBadRequest)
				return
			}
		}
	} else {
		var protobufPayload gogen.SketchPayload
		if len(bytes.TrimSpace(body)) > 0 {
			if err := protobufPayload.Unmarshal(body); err != nil {
				http.Error(w, fmt.Sprintf("invalid Datadog sketches protobuf payload: %v", err), http.StatusBadRequest)
				return
			}
		} else {
			writeDatadogJSON(w, http.StatusAccepted, map[string]any{"errors": []string{}})
			return
		}
		if len(protobufPayload.GetSketches()) == 0 {
			http.Error(w, "unsupported Datadog sketches protobuf payload: no sketches", http.StatusBadRequest)
			return
		}
		payload.Sketches = normalizeDatadogProtoSketches(protobufPayload.GetSketches())
	}

	metrics, err := normalizeDatadogSketches(payload.Sketches, now)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.enqueueMetricsAndRespond(w, metrics)
}

func normalizeDatadogProtoSketches(sketches []gogen.SketchPayload_Sketch) []ddSketchSeries {
	normalized := make([]ddSketchSeries, 0, len(sketches))
	for _, sketch := range sketches {
		distributions := make([]ddSketchBucket, 0, len(sketch.GetDistributions()))
		for _, bucket := range sketch.GetDistributions() {
			cnt := bucket.GetCnt()
			minVal := bucket.GetMin()
			maxVal := bucket.GetMax()
			sum := bucket.GetSum()
			avg := bucket.GetAvg()
			distributions = append(distributions, ddSketchBucket{
				TS:           float64(bucket.GetTs()),
				Cnt:          int64ToUint64(cnt),
				Min:          &minVal,
				Max:          &maxVal,
				Sum:          &sum,
				Avg:          &avg,
				V:            bucket.GetV(),
				G:            bucket.GetG(),
				Delta:        bucket.GetDelta(),
				Buf:          bucket.GetBuf(),
				invalidCount: cnt < 0,
			})
		}
		dogsketches := make([]ddSketchBucket, 0, len(sketch.GetDogsketches()))
		for _, bucket := range sketch.GetDogsketches() {
			minVal := bucket.GetMin()
			maxVal := bucket.GetMax()
			sum := bucket.GetSum()
			avg := bucket.GetAvg()
			dogsketches = append(dogsketches, ddSketchBucket{
				TS:           float64(bucket.GetTs()),
				Cnt:          int64ToUint64(bucket.GetCnt()),
				Min:          &minVal,
				Max:          &maxVal,
				Sum:          &sum,
				Avg:          &avg,
				K:            bucket.GetK(),
				N:            bucket.GetN(),
				invalidCount: bucket.GetCnt() < 0,
			})
		}
		normalized = append(normalized, ddSketchSeries{
			Metric:        sketch.GetMetric(),
			Host:          sketch.GetHost(),
			Tags:          sketch.GetTags(),
			Distributions: distributions,
			Dogsketches:   dogsketches,
		})
	}
	return normalized
}

func normalizeDatadogSketches(sketches []ddSketchSeries, now time.Time) ([]MetricPoint, error) {
	var metrics []MetricPoint
	for _, s := range sketches {
		if s.Metric == "" {
			continue
		}
		baseAttrs := make(map[string]string)
		parseDDTagSlice(s.Tags, baseAttrs)
		host := strings.TrimSpace(s.Host)
		if host != "" {
			baseAttrs["host"] = host
		}
		serviceName := firstNonEmpty(baseAttrs["service"], host, "unknown")

		buckets := s.Distributions
		if len(buckets) == 0 {
			buckets = s.Dogsketches
		}
		for _, b := range buckets {
			if err := validateSketchBucket(b); err != nil {
				return nil, fmt.Errorf("invalid Datadog sketch %q: %w", s.Metric, err)
			}
			ts := now
			if parsed, ok := epochFloatToTime(b.TS); ok {
				ts = parsed
			}
			sum := float64Value(b.Sum)
			minVal := float64Value(b.Min)
			maxVal := float64Value(b.Max)
			val := float64Value(b.Avg)
			if b.Avg == nil && b.Cnt > 0 && b.Sum != nil {
				val = *b.Sum / float64(b.Cnt)
			}
			hist := &HistogramData{
				Kind:  HistogramKindDatadogSummary,
				Count: b.Cnt,
				Sum:   cloneFloat64Ptr(b.Sum),
				Min:   cloneFloat64Ptr(b.Min),
				Max:   cloneFloat64Ptr(b.Max),
			}
			switch {
			case len(b.K) > 0:
				hist.Kind = HistogramKindDatadogDDSketch
				hist.BucketKeys = append([]int32(nil), b.K...)
				hist.BucketCounts = uint32CountsToUint64(b.N)
				hist.BucketMapping = "datadog.ddsketch"
			case len(b.V) > 0:
				hist.Kind = HistogramKindDatadogGKArray
				hist.BucketValues = append([]float64(nil), b.V...)
				hist.BucketCounts = uint32CountsToUint64(b.G)
				hist.BucketDeltas = append([]uint32(nil), b.Delta...)
				hist.BucketMapping = "datadog.gkarray"
			case len(b.Buf) > 0:
				hist.Kind = HistogramKindRawBounded
				hist.BucketKeys, hist.BucketCounts = rawDistributionBins(b.Buf)
				hist.BucketMapping = rawDistributionBucketMapping
			}
			attrs := maps.Clone(baseAttrs)
			attrs["histogram.count"] = strconv.FormatUint(b.Cnt, 10)
			if b.Sum != nil {
				attrs["histogram.sum"] = strconv.FormatFloat(sum, 'g', -1, 64)
			}
			if b.Min != nil {
				attrs["histogram.min"] = strconv.FormatFloat(minVal, 'g', -1, 64)
			}
			if b.Max != nil {
				attrs["histogram.max"] = strconv.FormatFloat(maxVal, 'g', -1, 64)
			}

			metrics = append(metrics, MetricPoint{
				Name:                   s.Metric,
				ServiceName:            serviceName,
				Type:                   "histogram",
				Timestamp:              ts,
				Value:                  val,
				Unit:                   s.Unit,
				AggregationTemporality: "DELTA",
				Attributes:             attrs,
				Histogram:              hist,
			})
		}
	}

	return metrics, nil
}

func (h *DatadogHandler) readDatadogJSONOrProtoBody(w http.ResponseWriter, r *http.Request, allowProtobuf bool) ([]byte, string, bool) {
	mediaType := ""
	if rawCT := strings.TrimSpace(r.Header.Get("Content-Type")); rawCT != "" {
		parsed, _, err := mime.ParseMediaType(rawCT)
		if err != nil {
			http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
			return nil, "", false
		}
		mediaType = parsed
	}
	if mediaType != "" && mediaType != contentTypeJSON && !(allowProtobuf && isDatadogProtobufMediaType(mediaType)) {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return nil, "", false
	}

	body, ok := h.readBody(w, r)
	return body, mediaType, ok
}

func isDatadogJSONPayload(mediaType string, body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return mediaType == contentTypeJSON || (mediaType == "" && (len(trimmed) == 0 || trimmed[0] == '{'))
}

func isDatadogProtobufMediaType(mediaType string) bool {
	switch mediaType {
	case contentTypeProtobuf, "application/protobuf", "application/vnd.google.protobuf":
		return true
	default:
		return false
	}
}

func (h *DatadogHandler) enqueueMetricsAndRespond(w http.ResponseWriter, metrics []MetricPoint) {
	if h.buffer != nil && len(metrics) > 0 {
		if err := h.buffer.TryAddMetrics(metrics...); err != nil {
			h.writeEnqueueError(w, err)
			return
		}
	}
	writeDatadogJSON(w, http.StatusAccepted, map[string]any{"errors": []string{}})
}

func mapDatadogMetricType(raw string) (metricType, temporality string, isMonotonic bool, ddTypeAttr string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "count":
		return "sum", "DELTA", true, "count"
	case "rate":
		return "gauge", "", false, "rate"
	case "gauge":
		return "gauge", "", false, ""
	case "unspecified":
		return "gauge", "", false, "unspecified"
	default:
		return "gauge", "", false, ""
	}
}

func cloneOrNilMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func int64ToUint64(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

func float64Value(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func uint32CountsToUint64(counts []uint32) []uint64 {
	out := make([]uint64, len(counts))
	for i, count := range counts {
		out[i] = uint64(count)
	}
	return out
}

func validateSketchBucket(bucket ddSketchBucket) error {
	if bucket.invalidCount {
		return errors.New("distribution count cannot be negative")
	}
	for _, summaryValue := range []*float64{bucket.Min, bucket.Max, bucket.Sum, bucket.Avg} {
		if summaryValue != nil && (math.IsNaN(*summaryValue) || math.IsInf(*summaryValue, 0)) {
			return errors.New("distribution summary contains a non-finite value")
		}
	}
	if len(bucket.K) != len(bucket.N) {
		return fmt.Errorf("dogsketch bin keys and counts have different lengths")
	}
	if len(bucket.V) != len(bucket.G) {
		return fmt.Errorf("distribution bin values and counts have different lengths")
	}
	if len(bucket.Delta) > 0 && len(bucket.Delta) != len(bucket.V) {
		return fmt.Errorf("distribution bin values and deltas have different lengths")
	}
	for _, value := range append(append([]float64(nil), bucket.V...), bucket.Buf...) {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("distribution contains a non-finite value")
		}
	}
	return nil
}

const rawDistributionBucketMapping = "duckparq.signed-log1.02-clamped-v1"

func rawDistributionBins(values []float64) ([]int32, []uint64) {
	bins := make(map[int32]uint64)
	const logGamma = 0.01980262729617973
	for _, value := range values {
		var key int32
		if value != 0 {
			magnitudeKey := int64(math.Floor(math.Log(math.Abs(value)) / logGamma))
			magnitudeKey = max(-255, min(254, magnitudeKey))
			key = int32(magnitudeKey) + 256
			if value < 0 {
				key = -key
			}
		}
		bins[key]++
	}
	keys := make([]int32, 0, len(bins))
	for key := range bins {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	counts := make([]uint64, len(keys))
	for i, key := range keys {
		counts[i] = bins[key]
	}
	return keys, counts
}
