package ingest

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

func validateOTLPTraceIDs(req *coltracepb.ExportTraceServiceRequest) error {
	for resourceIndex, rs := range req.GetResourceSpans() {
		for scopeIndex, ss := range rs.GetScopeSpans() {
			for spanIndex, span := range ss.GetSpans() {
				location := fmt.Sprintf("resourceSpans[%d].scopeSpans[%d].spans[%d]", resourceIndex, scopeIndex, spanIndex)
				if len(span.GetTraceId()) != 16 {
					return fmt.Errorf("%s.traceId decoded to %d bytes, want 16", location, len(span.GetTraceId()))
				}
				if len(span.GetSpanId()) != 8 {
					return fmt.Errorf("%s.spanId decoded to %d bytes, want 8", location, len(span.GetSpanId()))
				}
				if parent := span.GetParentSpanId(); len(parent) != 0 && len(parent) != 8 {
					return fmt.Errorf("%s.parentSpanId decoded to %d bytes, want 8 or 0", location, len(parent))
				}
				for linkIndex, link := range span.GetLinks() {
					linkLocation := fmt.Sprintf("%s.links[%d]", location, linkIndex)
					if len(link.GetTraceId()) != 16 {
						return fmt.Errorf("%s.traceId decoded to %d bytes, want 16", linkLocation, len(link.GetTraceId()))
					}
					if len(link.GetSpanId()) != 8 {
						return fmt.Errorf("%s.spanId decoded to %d bytes, want 8", linkLocation, len(link.GetSpanId()))
					}
				}
			}
		}
	}
	return nil
}

func convertTraces(req *coltracepb.ExportTraceServiceRequest) []Span {
	var spans []Span
	for _, rs := range req.GetResourceSpans() {
		resKVs := rs.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, ss := range rs.GetScopeSpans() {
			scope := ss.GetScope()
			scopeName := scope.GetName()
			scopeVersion := scope.GetVersion()
			scopeAttrs := mergeAttributes(resAttrs, scope.GetAttributes())

			for _, s := range ss.GetSpans() {
				startNs := s.GetStartTimeUnixNano()
				endNs := s.GetEndTimeUnixNano()
				attrs := mergeAttributes(scopeAttrs, s.GetAttributes())
				statusMessage := s.GetStatus().GetMessage()
				if statusMessage == "" {
					statusMessage = attrs["error.message"]
				}
				if statusMessage == "" {
					statusMessage = attrs["error.msg"]
				}
				var durationMs float64
				if startNs > 0 && endNs >= startNs {
					durationMs = float64(endNs-startNs) / 1e6
				}

				spans = append(spans, Span{
					TraceID:       formatOTLPTraceID(s.GetTraceId(), s.GetAttributes()),
					SpanID:        hex.EncodeToString(s.GetSpanId()),
					ParentSpanID:  hex.EncodeToString(s.GetParentSpanId()),
					TraceState:    s.GetTraceState(),
					ServiceName:   serviceName,
					Name:          s.GetName(),
					Kind:          strings.TrimPrefix(s.GetKind().String(), "SPAN_KIND_"),
					StartTime:     unixNanoToUTC(startNs),
					EndTime:       unixNanoToUTC(endNs),
					DurationMs:    durationMs,
					StatusCode:    strings.TrimPrefix(s.GetStatus().GetCode().String(), "STATUS_CODE_"),
					StatusMessage: statusMessage,
					ScopeName:     scopeName,
					ScopeVersion:  scopeVersion,
					Attributes:    attrs,
					Events:        convertSpanEvents(s.GetEvents()),
					Links:         convertSpanLinks(s.GetLinks()),
				})
			}
		}
	}
	return spans
}

func formatOTLPTraceID(traceID []byte, attrs []*commonpb.KeyValue) string {
	normalized := hex.EncodeToString(traceID)
	if len(traceID) != 16 {
		return normalized
	}
	for _, kv := range attrs {
		if kv.GetKey() != "_dd.p.tid" {
			continue
		}
		upper, ok := normalizeDatadogTraceUpper(anyValueToString(kv.GetValue()))
		if ok && normalized[:16] == "0000000000000000" {
			return upper + normalized[16:]
		}
	}
	return normalized
}

func convertSpanEvents(events []*tracepb.Span_Event) []SpanEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]SpanEvent, 0, len(events))
	for _, ev := range events {
		out = append(out, SpanEvent{
			Timestamp:  unixNanoToUTC(ev.GetTimeUnixNano()),
			Name:       ev.GetName(),
			Attributes: mergeAttributes(nil, ev.GetAttributes()),
		})
	}
	return out
}

func convertSpanLinks(links []*tracepb.Span_Link) []SpanLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]SpanLink, 0, len(links))
	for _, lk := range links {
		out = append(out, SpanLink{
			TraceID:    hex.EncodeToString(lk.GetTraceId()),
			SpanID:     hex.EncodeToString(lk.GetSpanId()),
			TraceState: lk.GetTraceState(),
			Attributes: mergeAttributes(nil, lk.GetAttributes()),
		})
	}
	return out
}

func convertMetrics(req *colmetricspb.ExportMetricsServiceRequest) []MetricPoint {
	var points []MetricPoint
	for _, rm := range req.GetResourceMetrics() {
		resKVs := rm.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, sm := range rm.GetScopeMetrics() {
			scope := sm.GetScope()
			scopeName := scope.GetName()
			scopeVersion := scope.GetVersion()
			scopeAttrs := mergeAttributes(resAttrs, scope.GetAttributes())

			for _, m := range sm.GetMetrics() {
				name := m.GetName()
				unit := m.GetUnit()

				switch data := m.GetData().(type) {
				case *metricspb.Metric_Gauge:
					for _, dp := range data.Gauge.GetDataPoints() {
						points = append(points, numberMetricPoint(
							name, serviceName, "gauge", unit, "", false, scopeName, scopeVersion, scopeAttrs, dp,
						))
					}
				case *metricspb.Metric_Sum:
					temporality := temporalityString(data.Sum.GetAggregationTemporality())
					monotonic := data.Sum.GetIsMonotonic()
					for _, dp := range data.Sum.GetDataPoints() {
						points = append(points, numberMetricPoint(
							name, serviceName, "sum", unit, temporality, monotonic, scopeName, scopeVersion, scopeAttrs, dp,
						))
					}
				case *metricspb.Metric_Histogram:
					temporality := temporalityString(data.Histogram.GetAggregationTemporality())
					for _, dp := range data.Histogram.GetDataPoints() {
						hist := &HistogramData{
							Kind:           HistogramKindOTLPExplicit,
							Count:          dp.GetCount(),
							Sum:            cloneFloat64Ptr(dp.Sum),
							Min:            cloneFloat64Ptr(dp.Min),
							Max:            cloneFloat64Ptr(dp.Max),
							ExplicitBounds: slices.Clone(dp.GetExplicitBounds()),
							BucketCounts:   slices.Clone(dp.GetBucketCounts()),
						}
						points = append(points, histogramMetricPoint(
							name, serviceName, "histogram", unit, temporality, scopeName, scopeVersion, scopeAttrs,
							dp.GetStartTimeUnixNano(), dp.GetTimeUnixNano(), dp.GetAttributes(), hist,
						))
					}
				case *metricspb.Metric_ExponentialHistogram:
					temporality := temporalityString(data.ExponentialHistogram.GetAggregationTemporality())
					for _, dp := range data.ExponentialHistogram.GetDataPoints() {
						hist := &HistogramData{
							Kind:          HistogramKindOTLPExponential,
							Count:         dp.GetCount(),
							Sum:           cloneFloat64Ptr(dp.Sum),
							Min:           cloneFloat64Ptr(dp.Min),
							Max:           cloneFloat64Ptr(dp.Max),
							Scale:         dp.GetScale(),
							ZeroCount:     dp.GetZeroCount(),
							ZeroThreshold: dp.GetZeroThreshold(),
							Positive:      convertExpBuckets(dp.GetPositive()),
							Negative:      convertExpBuckets(dp.GetNegative()),
						}
						points = append(points, histogramMetricPoint(
							name, serviceName, "exponential_histogram", unit, temporality, scopeName, scopeVersion, scopeAttrs,
							dp.GetStartTimeUnixNano(), dp.GetTimeUnixNano(), dp.GetAttributes(), hist,
						))
					}
				case *metricspb.Metric_Summary:
					for _, dp := range data.Summary.GetDataPoints() {
						points = append(points, summaryMetricPoint(name, serviceName, unit, scopeName, scopeVersion, scopeAttrs, dp))
					}
				}
			}
		}
	}
	return points
}

func numberMetricPoint(
	name, serviceName, metricType, unit, temporality string,
	isMonotonic bool,
	scopeName, scopeVersion string,
	scopeAttrs map[string]string,
	dp *metricspb.NumberDataPoint,
) MetricPoint {
	return MetricPoint{
		Name:                   name,
		ServiceName:            serviceName,
		Type:                   metricType,
		Timestamp:              unixNanoToUTC(dp.GetTimeUnixNano()),
		StartTime:              unixNanoPtr(dp.GetStartTimeUnixNano()),
		Value:                  numberDataPointValue(dp),
		Unit:                   unit,
		AggregationTemporality: temporality,
		IsMonotonic:            isMonotonic,
		ScopeName:              scopeName,
		ScopeVersion:           scopeVersion,
		Attributes:             mergeAttributes(scopeAttrs, dp.GetAttributes()),
	}
}

func histogramMetricPoint(
	name, serviceName, metricType, unit, temporality string,
	scopeName, scopeVersion string,
	scopeAttrs map[string]string,
	startTimeUnixNano, timeUnixNano uint64,
	dpAttrs []*commonpb.KeyValue,
	hist *HistogramData,
) MetricPoint {
	attrs := mergeAttributes(scopeAttrs, dpAttrs)
	if attrs == nil {
		attrs = make(map[string]string)
	}
	attrs["histogram.count"] = strconv.FormatUint(hist.Count, 10)
	if hist.Sum != nil {
		attrs["histogram.sum"] = strconv.FormatFloat(*hist.Sum, 'g', -1, 64)
	}
	if hist.Min != nil {
		attrs["histogram.min"] = strconv.FormatFloat(*hist.Min, 'g', -1, 64)
	}
	if hist.Max != nil {
		attrs["histogram.max"] = strconv.FormatFloat(*hist.Max, 'g', -1, 64)
	}

	return MetricPoint{
		Name:                   name,
		ServiceName:            serviceName,
		Type:                   metricType,
		Timestamp:              unixNanoToUTC(timeUnixNano),
		StartTime:              unixNanoPtr(startTimeUnixNano),
		Value:                  histogramValue(hist.Count, hist.Sum),
		Unit:                   unit,
		AggregationTemporality: temporality,
		ScopeName:              scopeName,
		ScopeVersion:           scopeVersion,
		Attributes:             attrs,
		Histogram:              hist,
	}
}

func summaryMetricPoint(
	name, serviceName, unit, scopeName, scopeVersion string,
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
	quantiles := make([]QuantileValue, 0, len(dp.GetQuantileValues()))
	for _, qv := range dp.GetQuantileValues() {
		quantiles = append(quantiles, QuantileValue{
			Quantile: qv.GetQuantile(),
			Value:    qv.GetValue(),
		})
	}
	return MetricPoint{
		Name:         name,
		ServiceName:  serviceName,
		Type:         "summary",
		Timestamp:    unixNanoToUTC(dp.GetTimeUnixNano()),
		StartTime:    unixNanoPtr(dp.GetStartTimeUnixNano()),
		Value:        val,
		Unit:         unit,
		ScopeName:    scopeName,
		ScopeVersion: scopeVersion,
		Attributes:   attrs,
		Histogram: &HistogramData{
			Kind:           HistogramKindOTLPSummary,
			Count:          count,
			Sum:            &sum,
			QuantileValues: quantiles,
		},
	}
}

func convertExpBuckets(b *metricspb.ExponentialHistogramDataPoint_Buckets) *ExponentialBuckets {
	if b == nil {
		return nil
	}
	if b.GetOffset() == 0 && len(b.GetBucketCounts()) == 0 {
		return nil
	}
	return &ExponentialBuckets{
		Offset:       b.GetOffset(),
		BucketCounts: slices.Clone(b.GetBucketCounts()),
	}
}

func temporalityString(t metricspb.AggregationTemporality) string {
	switch t {
	case metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA:
		return "DELTA"
	case metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE:
		return "CUMULATIVE"
	default:
		return ""
	}
}

func convertLogs(req *collogspb.ExportLogsServiceRequest) []LogRecord {
	var logs []LogRecord
	ingestNow := time.Now().UTC()

	for _, rl := range req.GetResourceLogs() {
		resKVs := rl.GetResource().GetAttributes()
		serviceName := extractServiceName(resKVs)
		resAttrs := mergeAttributes(nil, resKVs)

		for _, sl := range rl.GetScopeLogs() {
			scope := sl.GetScope()
			scopeName := scope.GetName()
			scopeVersion := scope.GetVersion()
			scopeAttrs := mergeAttributes(resAttrs, scope.GetAttributes())

			for _, lr := range sl.GetLogRecords() {
				tsNs := lr.GetTimeUnixNano()
				obsNs := lr.GetObservedTimeUnixNano()
				var ts time.Time
				switch {
				case tsNs != 0:
					ts = unixNanoToUTC(tsNs)
				case obsNs != 0:
					ts = unixNanoToUTC(obsNs)
				default:
					ts = ingestNow
				}

				severityNum := lr.GetSeverityNumber()
				severity := lr.GetSeverityText()
				if severity == "" {
					severity = severityFromNumber(severityNum)
				}
				attrs := mergeAttributes(scopeAttrs, lr.GetAttributes())
				traceID := hex.EncodeToString(lr.GetTraceId())
				if len(lr.GetTraceId()) == 16 && traceID[:16] == "0000000000000000" {
					if upper, ok := normalizeDatadogTraceUpper(attrs["_dd.p.tid"]); ok {
						traceID = upper + traceID[16:]
					}
				}

				logs = append(logs, LogRecord{
					Timestamp:         ts,
					ObservedTimestamp: unixNanoPtr(obsNs),
					ServiceName:       serviceName,
					Severity:          severity,
					SeverityNumber:    int32(severityNum),
					Body:              anyValueToString(lr.GetBody()),
					TraceID:           canonicalTraceIDBytes(traceID),
					SpanID:            canonicalSpanIDHex(hex.EncodeToString(lr.GetSpanId())),
					EventName:         lr.GetEventName(),
					ScopeName:         scopeName,
					ScopeVersion:      scopeVersion,
					Attributes:        attrs,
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

func unixNanoPtr(ns uint64) *time.Time {
	if ns == 0 {
		return nil
	}
	t := unixNanoToUTC(ns)
	return &t
}

func cloneFloat64Ptr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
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
