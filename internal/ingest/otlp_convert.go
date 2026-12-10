package ingest

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
)

func convertTraces(req *coltracepb.ExportTraceServiceRequest) []Span {
	var spans []Span
	for _, rs := range req.GetResourceSpans() {
		resKVs := rs.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, ss := range rs.GetScopeSpans() {
			scopeAttrs := mergeAttributes(resAttrs, ss.GetScope().GetAttributes())
			for _, s := range ss.GetSpans() {
				startNs := s.GetStartTimeUnixNano()
				endNs := s.GetEndTimeUnixNano()
				var durationMs float64
				if startNs > 0 && endNs >= startNs {
					durationMs = float64(endNs-startNs) / 1e6
				}

				spans = append(spans, Span{
					TraceID:      hex.EncodeToString(s.GetTraceId()),
					SpanID:       hex.EncodeToString(s.GetSpanId()),
					ParentSpanID: hex.EncodeToString(s.GetParentSpanId()),
					ServiceName:  serviceName,
					Name:         s.GetName(),
					Kind:         strings.TrimPrefix(s.GetKind().String(), "SPAN_KIND_"),
					StartTime:    unixNanoToUTC(startNs),
					EndTime:      unixNanoToUTC(endNs),
					DurationMs:   durationMs,
					StatusCode:   strings.TrimPrefix(s.GetStatus().GetCode().String(), "STATUS_CODE_"),
					Attributes:   mergeAttributes(scopeAttrs, s.GetAttributes()),
				})
			}
		}
	}
	return spans
}

func convertMetrics(req *colmetricspb.ExportMetricsServiceRequest) []MetricPoint {
	var points []MetricPoint
	for _, rm := range req.GetResourceMetrics() {
		resKVs := rm.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, sm := range rm.GetScopeMetrics() {
			scopeAttrs := mergeAttributes(resAttrs, sm.GetScope().GetAttributes())
			for _, m := range sm.GetMetrics() {
				name := m.GetName()
				unit := m.GetUnit()

				switch data := m.GetData().(type) {
				case *metricspb.Metric_Gauge:
					for _, dp := range data.Gauge.GetDataPoints() {
						points = append(points, numberMetricPoint(name, serviceName, "gauge", unit, scopeAttrs, dp))
					}
				case *metricspb.Metric_Sum:
					for _, dp := range data.Sum.GetDataPoints() {
						points = append(points, numberMetricPoint(name, serviceName, "sum", unit, scopeAttrs, dp))
					}
				case *metricspb.Metric_Histogram:
					for _, dp := range data.Histogram.GetDataPoints() {
						points = append(points, histogramMetricPoint(
							name, serviceName, "histogram", unit, scopeAttrs,
							dp.GetTimeUnixNano(), dp.GetCount(), dp.Sum, dp.Min, dp.Max, dp.GetAttributes(),
						))
					}
				case *metricspb.Metric_ExponentialHistogram:
					for _, dp := range data.ExponentialHistogram.GetDataPoints() {
						points = append(points, histogramMetricPoint(
							name, serviceName, "exponential_histogram", unit, scopeAttrs,
							dp.GetTimeUnixNano(), dp.GetCount(), dp.Sum, dp.Min, dp.Max, dp.GetAttributes(),
						))
					}
				case *metricspb.Metric_Summary:
					for _, dp := range data.Summary.GetDataPoints() {
						points = append(points, summaryMetricPoint(name, serviceName, unit, scopeAttrs, dp))
					}
				}
			}
		}
	}
	return points
}

func numberMetricPoint(
	name, serviceName, metricType, unit string,
	scopeAttrs map[string]string,
	dp *metricspb.NumberDataPoint,
) MetricPoint {
	return MetricPoint{
		Name:        name,
		ServiceName: serviceName,
		Type:        metricType,
		Timestamp:   unixNanoToUTC(dp.GetTimeUnixNano()),
		Value:       numberDataPointValue(dp),
		Unit:        unit,
		Attributes:  mergeAttributes(scopeAttrs, dp.GetAttributes()),
	}
}

func histogramMetricPoint(
	name, serviceName, metricType, unit string,
	scopeAttrs map[string]string,
	timeUnixNano, count uint64,
	sum, minVal, maxVal *float64,
	dpAttrs []*commonpb.KeyValue,
) MetricPoint {
	attrs := mergeAttributes(scopeAttrs, dpAttrs)
	if attrs == nil {
		attrs = make(map[string]string)
	}
	attrs["histogram.count"] = strconv.FormatUint(count, 10)
	if sum != nil {
		attrs["histogram.sum"] = strconv.FormatFloat(*sum, 'g', -1, 64)
	}
	if minVal != nil {
		attrs["histogram.min"] = strconv.FormatFloat(*minVal, 'g', -1, 64)
	}
	if maxVal != nil {
		attrs["histogram.max"] = strconv.FormatFloat(*maxVal, 'g', -1, 64)
	}

	return MetricPoint{
		Name:        name,
		ServiceName: serviceName,
		Type:        metricType,
		Timestamp:   unixNanoToUTC(timeUnixNano),
		Value:       histogramValue(count, sum),
		Unit:        unit,
		Attributes:  attrs,
	}
}

func summaryMetricPoint(
	name, serviceName, unit string,
	scopeAttrs map[string]string,
	dp *metricspb.SummaryDataPoint,
) MetricPoint {
	count := dp.GetCount()
	sum := dp.GetSum()
	val := sum
	if count > 0 {
		val = sum / float64(count)
	}
	attrs := mergeAttributes(scopeAttrs, dp.GetAttributes())
	if attrs == nil {
		attrs = make(map[string]string)
	}
	attrs["summary.count"] = strconv.FormatUint(count, 10)
	attrs["summary.sum"] = strconv.FormatFloat(sum, 'g', -1, 64)
	for _, qv := range dp.GetQuantileValues() {
		qKey := "summary.quantile." + strconv.FormatFloat(qv.GetQuantile(), 'g', -1, 64)
		attrs[qKey] = strconv.FormatFloat(qv.GetValue(), 'g', -1, 64)
	}
	return MetricPoint{
		Name:        name,
		ServiceName: serviceName,
		Type:        "summary",
		Timestamp:   unixNanoToUTC(dp.GetTimeUnixNano()),
		Value:       val,
		Unit:        unit,
		Attributes:  attrs,
	}
}

func convertLogs(req *collogspb.ExportLogsServiceRequest) []LogRecord {
	var logs []LogRecord
	for _, rl := range req.GetResourceLogs() {
		resKVs := rl.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, sl := range rl.GetScopeLogs() {
			scopeAttrs := mergeAttributes(resAttrs, sl.GetScope().GetAttributes())
			for _, lr := range sl.GetLogRecords() {
				tsNs := lr.GetTimeUnixNano()
				if tsNs == 0 {
					tsNs = lr.GetObservedTimeUnixNano()
				}

				severity := lr.GetSeverityText()
				if severity == "" {
					severity = severityFromNumber(lr.GetSeverityNumber())
				}

				logs = append(logs, LogRecord{
					Timestamp:   unixNanoToUTC(tsNs),
					ServiceName: serviceName,
					Severity:    severity,
					Body:        anyValueToString(lr.GetBody()),
					TraceID:     hex.EncodeToString(lr.GetTraceId()),
					SpanID:      hex.EncodeToString(lr.GetSpanId()),
					Attributes:  mergeAttributes(scopeAttrs, lr.GetAttributes()),
				})
			}
		}
	}
	return logs
}

func extractServiceName(attrs []*commonpb.KeyValue) string {
	serviceName := "unknown"
	for _, kv := range attrs {
		if kv.GetKey() == "service.name" {
			if s := anyValueToString(kv.GetValue()); s != "" {
				serviceName = s
			}
		}
	}
	return serviceName
}

func mergeAttributes(base map[string]string, kvs []*commonpb.KeyValue) map[string]string {
	if len(base) == 0 && len(kvs) == 0 {
		return nil
	}
	out := maps.Clone(base)
	if out == nil {
		out = make(map[string]string, len(kvs))
	}
	for _, kv := range kvs {
		out[kv.GetKey()] = anyValueToString(kv.GetValue())
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func anyValueToString(v *commonpb.AnyValue) string {
	if v == nil {
		return ""
	}
	switch val := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(val.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(val.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(val.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(val.BytesValue)
	case *commonpb.AnyValue_ArrayValue, *commonpb.AnyValue_KvlistValue:
		b, err := json.Marshal(anyValueToGo(v))
		if err != nil {
			return ""
		}
		return string(b)
	default:
		return ""
	}
}

func anyValueToGo(v *commonpb.AnyValue) any {
	if v == nil {
		return nil
	}
	switch val := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return val.StringValue
	case *commonpb.AnyValue_BoolValue:
		return val.BoolValue
	case *commonpb.AnyValue_IntValue:
		return val.IntValue
	case *commonpb.AnyValue_DoubleValue:
		if math.IsNaN(val.DoubleValue) || math.IsInf(val.DoubleValue, 0) {
			return strconv.FormatFloat(val.DoubleValue, 'g', -1, 64)
		}
		return val.DoubleValue
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(val.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		vals := val.ArrayValue.GetValues()
		out := make([]any, len(vals))
		for i, item := range vals {
			out[i] = anyValueToGo(item)
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		kvs := val.KvlistValue.GetValues()
		out := make(map[string]any, len(kvs))
		for _, kv := range kvs {
			out[kv.GetKey()] = anyValueToGo(kv.GetValue())
		}
		return out
	default:
		return nil
	}
}

func numberDataPointValue(dp *metricspb.NumberDataPoint) float64 {
	switch v := dp.GetValue().(type) {
	case *metricspb.NumberDataPoint_AsDouble:
		return v.AsDouble
	case *metricspb.NumberDataPoint_AsInt:
		return float64(v.AsInt)
	default:
		return 0
	}
}

func histogramValue(count uint64, sum *float64) float64 {
	if sum != nil {
		if count > 0 {
			return *sum / float64(count)
		}
		return *sum
	}
	return float64(count)
}

func unixNanoToUTC(ns uint64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(ns)).UTC()
}

func severityFromNumber(num logspb.SeverityNumber) string {
	switch {
	case num >= 1 && num <= 4:
		return "TRACE"
	case num >= 5 && num <= 8:
		return "DEBUG"
	case num >= 9 && num <= 12:
		return "INFO"
	case num >= 13 && num <= 16:
		return "WARN"
	case num >= 17 && num <= 20:
		return "ERROR"
	case num >= 21 && num <= 24:
		return "FATAL"
	default:
		return "UNSPECIFIED"
	}
}
