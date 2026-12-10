package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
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
	TS  float64 `json:"ts"`
	Cnt uint64  `json:"cnt"`
	Min float64 `json:"min"`
	Max float64 `json:"max"`
	Sum float64 `json:"sum"`
	Avg float64 `json:"avg"`
}

// HandleSeriesV2 accepts Datadog Metrics v2 JSON payloads on POST /api/v2/series.
func (h *DatadogHandler) HandleSeriesV2(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, false)
	if !ok {
		return
	}
	if mediaType != "" && mediaType != contentTypeJSON {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}

	var payload ddSeriesV2Payload
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "invalid Datadog series v2 payload", http.StatusBadRequest)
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

	h.enqueueMetricsAndRespond(w, metrics)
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
			hist := &HistogramData{
				Count: cnt,
				Sum:   &sum,
				Min:   &minVal,
				Max:   &maxVal,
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

// HandleSketches accepts Datadog sketches on POST /api/v1/sketches.
// JSON sketch payloads are normalized into MetricPoints; protobuf sketches from
// Datadog Agents are gracefully accepted with 202 {"errors": []}.
func (h *DatadogHandler) HandleSketches(w http.ResponseWriter, r *http.Request) {
	body, mediaType, ok := h.readDatadogJSONOrProtoBody(w, r, true)
	if !ok {
		return
	}

	if mediaType == contentTypeProtobuf || (mediaType == "" && len(bytes.TrimSpace(body)) > 0 && bytes.TrimSpace(body)[0] != '{') {
		writeDatadogJSON(w, http.StatusAccepted, map[string]any{"errors": []string{}})
		return
	}

	var payload ddSketchesPayload
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, "invalid Datadog sketches payload", http.StatusBadRequest)
			return
		}
	}

	now := time.Now().UTC()
	var metrics []MetricPoint
	for _, s := range payload.Sketches {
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
			ts := now
			if parsed, ok := epochFloatToTime(b.TS); ok {
				ts = parsed
			}
			sum := b.Sum
			minVal := b.Min
			maxVal := b.Max
			val := b.Avg
			if val == 0 && b.Cnt > 0 && sum != 0 {
				val = sum / float64(b.Cnt)
			}
			hist := &HistogramData{
				Count: b.Cnt,
				Sum:   &sum,
				Min:   &minVal,
				Max:   &maxVal,
			}
			attrs := maps.Clone(baseAttrs)
			attrs["histogram.count"] = strconv.FormatUint(b.Cnt, 10)
			attrs["histogram.sum"] = strconv.FormatFloat(sum, 'g', -1, 64)
			attrs["histogram.min"] = strconv.FormatFloat(minVal, 'g', -1, 64)
			attrs["histogram.max"] = strconv.FormatFloat(maxVal, 'g', -1, 64)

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

	h.enqueueMetricsAndRespond(w, metrics)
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
	if mediaType != "" && mediaType != contentTypeJSON && !(allowProtobuf && mediaType == contentTypeProtobuf) {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return nil, "", false
	}

	body, ok := h.readBody(w, r)
	return body, mediaType, ok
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
