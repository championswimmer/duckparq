package storage

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/ingest"
)

const (
	noticePercentileNoBins = "percentile unavailable: summary-only and no-bin populations cannot be merged into a fleet percentile; select a histogram that retains bins"
	noticePercentileOpen   = "percentile unavailable: an open-ended bucket has no min/max evidence"
	noticeWeightedMeanSum  = "weighted_mean unavailable: one or more matching populations did not report sum"
)

type histogramSample struct {
	ts         time.Time
	start      sql.NullTime
	grp        string
	identity   string
	value      float64
	raw        string
	histogram  ingest.HistogramData
	population histogramPopulation
}

type histogramPopulation struct {
	count       float64
	sum         *float64
	bins        []histogramBin
	hasBins     bool
	unsupported bool
}

type histogramBin struct {
	low, high float64
	weight    float64
	linear    bool
}

func isHistogramOperation(operation string) bool {
	switch operation {
	case "observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99":
		return true
	default:
		return false
	}
}

func (e *DuckLakeEngine) aggregateHistograms(ctx context.Context, p aggregate.Plan) (any, error) {
	spec, err := widgetSource(p.Signal)
	if err != nil {
		return nil, err
	}
	start, scanStart := p.Start, p.Start
	if p.Shape == "single" {
		start = start.Add(-p.End.Sub(p.Start))
	}
	cumulative := p.AggregationTemporality == "CUMULATIVE"
	if cumulative {
		scanStart = start.Add(-p.End.Sub(p.Start))
	}
	grp, args := groupExpr(p)
	columns := spec.tsCol + " AS ts, " + grp + ` AS grp, histogram, value,
		service_name, name, CAST(` + metricStreamAttributesSQL("attributes") + ` AS VARCHAR) AS stream_attributes,
		scope_name, scope_version, unit, type, aggregation_temporality, is_monotonic, start_time, attributes`
	where, bindings := widgetWhere(spec, p.Name, p.Filters, p.Services, scanStart, p.End)
	where, bindings = appendMetricSelector(where, bindings, p)
	args = append(args, bindings...)
	q := boundedSource(columns, spec.table, where) + ` SELECT * FROM checked`

	var samples []histogramSample
	err = e.widgetRead(ctx, q, args, func(rows *sql.Rows) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var row histogramSample
		var service, name, attrs, scope, version, unit, metricType, temporality string
		var rawAttributes string
		var monotonic bool
		if err := rows.Scan(
			&row.ts, &row.grp, &row.raw, &row.value,
			&service, &name, &attrs, &scope, &version, &unit, &metricType, &temporality, &monotonic, &row.start, &rawAttributes,
		); err != nil {
			return err
		}
		row.identity = strings.Join([]string{
			service, name, attrs, scope, version, unit, metricType, temporality, fmt.Sprint(monotonic),
		}, "\x00")
		attributes, err := decodeAttributes(rawAttributes)
		if err != nil {
			return err
		}
		histogram, err := decodeHistogram(row.raw, metricType, attributes)
		if err != nil {
			return fmt.Errorf("decode histogram %s: %w", name, err)
		}
		if histogram == nil {
			return nil
		}
		row.histogram = *histogram
		row.population = populationFromHistogram(histogram)
		samples = append(samples, row)
		return nil
	})
	if err != nil {
		return nil, err
	}

	intervals, err := histogramIntervals(ctx, samples, cumulative, scanStart)
	if err != nil {
		return nil, err
	}
	type cellKey struct {
		group string
		index int
	}
	cells := make(map[cellKey][]histogramPopulation)
	for _, sample := range intervals {
		if sample.ts.Before(start) || !sample.ts.Before(p.End) {
			continue
		}
		index := 0
		switch p.Shape {
		case "timeseries":
			index = int(sample.ts.Sub(p.Start) / p.Step)
		case "single":
			if !sample.ts.Before(p.Start) {
				index = 1
			}
		}
		key := cellKey{sample.grp, index}
		cells[key] = append(cells[key], sample.population)
	}

	type weightedBucket struct {
		bucket aggregate.Bucket
		weight float64
	}
	byGroup := make(map[string][]weightedBucket)
	notices := make(map[string]bool)
	for key, populations := range cells {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, weight, notice := histogramCell(p.Operation, key.group, key.index, populations)
		byGroup[key.group] = append(byGroup[key.group], weightedBucket{b, weight})
		if notice != "" {
			notices[notice] = true
		}
	}
	groups := make([]string, 0, len(byGroup))
	scores := make(map[string]float64, len(byGroup))
	for group, values := range byGroup {
		groups = append(groups, group)
		sort.Slice(values, func(i, j int) bool { return values[i].bucket.Index < values[j].bucket.Index })
		byGroup[group] = values
		for _, value := range values {
			if !value.bucket.Missing && p.Shape == "top" {
				scores[group] = value.bucket.Value
			} else if !value.bucket.Missing {
				scores[group] += value.weight
			}
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		if scores[groups[i]] != scores[groups[j]] {
			return scores[groups[i]] > scores[groups[j]]
		}
		return groups[i] < groups[j]
	})
	truncated := len(groups) > 10
	if truncated {
		groups = groups[:10]
	}
	buckets := make([]aggregate.Bucket, 0)
	for _, group := range groups {
		for _, value := range byGroup[group] {
			buckets = append(buckets, value.bucket)
		}
	}
	noticeList := make([]string, 0, len(notices))
	for notice := range notices {
		noticeList = append(noticeList, notice)
	}
	sort.Strings(noticeList)
	return aggregate.WithNotices(p.Result(buckets, truncated), noticeList), nil
}

func histogramIntervals(ctx context.Context, samples []histogramSample, cumulative bool, scanStart time.Time) ([]histogramSample, error) {
	byStream := make(map[string][]histogramSample)
	for _, sample := range samples {
		byStream[sample.identity] = append(byStream[sample.identity], sample)
	}
	intervals := make([]histogramSample, 0, len(samples))
	for _, stream := range byStream {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sort.Slice(stream, func(i, j int) bool {
			if !stream[i].ts.Equal(stream[j].ts) {
				return stream[i].ts.Before(stream[j].ts)
			}
			if stream[i].start.Valid != stream[j].start.Valid {
				return !stream[i].start.Valid
			}
			if stream[i].start.Valid && !stream[i].start.Time.Equal(stream[j].start.Time) {
				return stream[i].start.Time.Before(stream[j].start.Time)
			}
			if stream[i].value != stream[j].value {
				return stream[i].value > stream[j].value
			}
			return stream[i].raw > stream[j].raw
		})
		deduped := stream[:0]
		for _, sample := range stream {
			n := len(deduped)
			if n > 0 && sample.ts.Equal(deduped[n-1].ts) &&
				sample.start.Valid == deduped[n-1].start.Valid &&
				(!sample.start.Valid || sample.start.Time.Equal(deduped[n-1].start.Time)) {
				continue
			}
			deduped = append(deduped, sample)
		}
		var previous *histogramSample
		for i := range deduped {
			current := deduped[i]
			if !cumulative {
				intervals = append(intervals, current)
				continue
			}
			switch {
			case previous == nil:
				if current.start.Valid && !current.start.Time.Before(scanStart) {
					// The bounded lookback sees the process start, so the first
					// cumulative value is an interval population.
					intervals = append(intervals, current)
				} else {
					current.population = zeroHistogramPopulation()
					intervals = append(intervals, current)
				}
			case startTimesDiffer(previous.start, current.start),
				histogramReset(current.histogram, previous.histogram):
				intervals = append(intervals, current)
			default:
				current.population = subtractHistogramPopulation(current.population, previous.population)
				intervals = append(intervals, current)
			}
			previous = &deduped[i]
		}
	}
	return intervals, nil
}

func startTimesDiffer(a, b sql.NullTime) bool {
	return a.Valid != b.Valid || a.Valid && !a.Time.Equal(b.Time)
}

func histogramReset(current, previous ingest.HistogramData) bool {
	if current.Count < previous.Count {
		return true
	}
	// Explicit counts are cumulative within an unchanged bucket layout. Scale
	// changes are compared later by overlapping ranges.
	if current.Kind != previous.Kind {
		return false
	}
	switch current.Kind {
	case ingest.HistogramKindOTLPExplicit,
		ingest.HistogramKindDatadogDDSketch,
		ingest.HistogramKindRawBounded:
		layoutMatches := len(current.BucketCounts) == len(previous.BucketCounts)
		if current.Kind == ingest.HistogramKindOTLPExplicit {
			layoutMatches = layoutMatches &&
				fmt.Sprint(current.ExplicitBounds) == fmt.Sprint(previous.ExplicitBounds)
		} else {
			layoutMatches = layoutMatches &&
				fmt.Sprint(current.BucketKeys) == fmt.Sprint(previous.BucketKeys)
		}
		if layoutMatches {
			for i := range current.BucketCounts {
				if current.BucketCounts[i] < previous.BucketCounts[i] {
					return true
				}
			}
		}
	case ingest.HistogramKindOTLPExponential:
		if current.Scale == previous.Scale &&
			current.ZeroCount < previous.ZeroCount {
			return true
		}
		return current.Scale == previous.Scale &&
			exponentialBucketDecrease(current.Positive, previous.Positive) ||
			current.Scale == previous.Scale &&
				exponentialBucketDecrease(current.Negative, previous.Negative)
	}
	return false
}

func exponentialBucketDecrease(current, previous *ingest.ExponentialBuckets) bool {
	if current == nil || previous == nil {
		return false
	}
	if current.Offset != previous.Offset || len(current.BucketCounts) != len(previous.BucketCounts) {
		return false
	}
	for i := range current.BucketCounts {
		if current.BucketCounts[i] < previous.BucketCounts[i] {
			return true
		}
	}
	return false
}

func zeroHistogramPopulation() histogramPopulation {
	zero := 0.0
	return histogramPopulation{sum: &zero, hasBins: true}
}

func subtractHistogramPopulation(current, previous histogramPopulation) histogramPopulation {
	result := current
	result.count = current.count - previous.count
	if result.count < 0 {
		result.count = 0
	}
	result.sum = nil
	if current.sum != nil && previous.sum != nil {
		difference := *current.sum - *previous.sum
		result.sum = &difference
	}
	result.hasBins = current.hasBins && previous.hasBins
	result.unsupported = current.unsupported || previous.unsupported
	if !result.hasBins {
		result.bins = nil
		return result
	}
	result.bins = make([]histogramBin, 0, len(current.bins))
	for _, bin := range current.bins {
		weight := bin.weight
		for _, old := range previous.bins {
			weight -= binOverlap(bin, old)
		}
		if weight < 0 {
			weight = 0
		}
		bin.weight = weight
		result.bins = append(result.bins, bin)
	}
	total := 0.0
	for _, bin := range result.bins {
		total += bin.weight
	}
	if result.count == 0 {
		for i := range result.bins {
			result.bins[i].weight = 0
		}
	} else if total > 0 {
		scale := result.count / total
		for i := range result.bins {
			result.bins[i].weight *= scale
		}
	} else {
		result.hasBins = false
		result.unsupported = true
	}
	return result
}

func binOverlap(target, source histogramBin) float64 {
	if target.low == target.high && source.low == source.high {
		if target.low == source.low {
			return source.weight
		}
		return 0
	}
	if source.low == source.high {
		if source.low >= target.low && source.low <= target.high {
			return source.weight
		}
		return 0
	}
	low, high := math.Max(target.low, source.low), math.Min(target.high, source.high)
	if low > high {
		return 0
	}
	if target.low == source.low && target.high == source.high {
		return source.weight
	}
	width := source.high - source.low
	if width > 0 && !math.IsInf(width, 0) {
		return source.weight * (high - low) / width
	}
	return 0
}

func populationFromHistogram(hist *ingest.HistogramData) histogramPopulation {
	pop := histogramPopulation{count: float64(hist.Count), sum: hist.Sum}
	var ok bool
	switch hist.Kind {
	case ingest.HistogramKindOTLPExplicit:
		pop.bins, ok = explicitHistogramBins(hist)
	case ingest.HistogramKindOTLPExponential:
		pop.bins, ok = exponentialHistogramBins(hist)
	case ingest.HistogramKindDatadogDDSketch:
		pop.bins, ok = ddSketchBins(hist)
	case ingest.HistogramKindDatadogGKArray:
		pop.bins, ok = gkArrayBins(hist)
	case ingest.HistogramKindRawBounded:
		pop.bins, ok = rawHistogramBins(hist)
	}
	pop.hasBins = ok && len(pop.bins) > 0
	binCount := 0.0
	for _, bin := range pop.bins {
		binCount += bin.weight
	}
	if pop.hasBins && binCount != pop.count {
		pop.hasBins = false
	}
	pop.unsupported = !pop.hasBins && hist.Count > 0
	return pop
}

func explicitHistogramBins(hist *ingest.HistogramData) ([]histogramBin, bool) {
	if len(hist.BucketCounts) != len(hist.ExplicitBounds)+1 {
		return nil, false
	}
	bins := make([]histogramBin, 0, len(hist.BucketCounts))
	for i, count := range hist.BucketCounts {
		if count == 0 {
			continue
		}
		low, high := -math.Inf(1), math.Inf(1)
		if i > 0 {
			low = hist.ExplicitBounds[i-1]
		} else if hist.Min != nil {
			low = *hist.Min
		}
		if i < len(hist.ExplicitBounds) {
			high = hist.ExplicitBounds[i]
		} else if hist.Max != nil {
			high = *hist.Max
		}
		bins = append(bins, histogramBin{low: low, high: high, weight: float64(count), linear: true})
	}
	return bins, true
}

func exponentialHistogramBins(hist *ingest.HistogramData) ([]histogramBin, bool) {
	logBase := math.Ldexp(math.Ln2, -int(hist.Scale))
	base := math.Exp(logBase)
	if math.IsInf(base, 0) || math.IsNaN(base) || base <= 1 {
		return nil, false
	}
	bins := make([]histogramBin, 0)
	if hist.ZeroCount > 0 {
		bins = append(bins, histogramBin{low: 0, high: 0, weight: float64(hist.ZeroCount)})
	}
	appendBuckets := func(buckets *ingest.ExponentialBuckets, negative bool) bool {
		if buckets == nil {
			return true
		}
		for i, count := range buckets.BucketCounts {
			if count == 0 {
				continue
			}
			key := float64(int64(buckets.Offset) + int64(i))
			low, high := math.Exp(key*logBase), math.Exp((key+1)*logBase)
			if math.IsInf(low, 0) || math.IsInf(high, 0) || low >= high {
				return false
			}
			if negative {
				low, high = -high, -low
			}
			low, high = clampHistogramRange(low, high, hist.Min, hist.Max)
			bins = append(bins, histogramBin{low: low, high: high, weight: float64(count)})
		}
		return true
	}
	if !appendBuckets(hist.Positive, false) || !appendBuckets(hist.Negative, true) {
		return nil, false
	}
	return bins, true
}

const (
	ddSketchLogGamma = 0.020000666706669785
	rawLogGamma      = 0.01980262729617973
)

func ddSketchBins(hist *ingest.HistogramData) ([]histogramBin, bool) {
	if hist.BucketMapping != "datadog.ddsketch" || len(hist.BucketKeys) != len(hist.BucketCounts) {
		return nil, false
	}
	bins := make([]histogramBin, 0, len(hist.BucketCounts)+1)
	represented := uint64(0)
	for i, count := range hist.BucketCounts {
		represented += count
		if count == 0 {
			continue
		}
		key := float64(hist.BucketKeys[i])
		low, high := math.Exp(key*ddSketchLogGamma), math.Exp((key+1)*ddSketchLogGamma)
		if hist.Max != nil && *hist.Max <= 0 {
			low, high = -high, -low
		} else if hist.Min != nil && hist.Max != nil && *hist.Min < 0 && *hist.Max > 0 && key < 0 {
			low, high = -high, -low
		}
		low, high = clampHistogramRange(low, high, hist.Min, hist.Max)
		bins = append(bins, histogramBin{low: low, high: high, weight: float64(count)})
	}
	if represented < hist.Count &&
		(hist.Min == nil || *hist.Min <= 0) &&
		(hist.Max == nil || *hist.Max >= 0) {
		bins = append(bins, histogramBin{weight: float64(hist.Count - represented)})
	}
	return bins, true
}

func rawHistogramBins(hist *ingest.HistogramData) ([]histogramBin, bool) {
	if hist.BucketMapping != "duckparq.signed-log1.02-clamped-v1" ||
		len(hist.BucketKeys) != len(hist.BucketCounts) {
		return nil, false
	}
	bins := make([]histogramBin, 0, len(hist.BucketCounts))
	for i, count := range hist.BucketCounts {
		if count == 0 {
			continue
		}
		key := hist.BucketKeys[i]
		low, high := 0.0, 0.0
		switch {
		case key > 0:
			magnitude := float64(key - 256)
			low, high = math.Exp(magnitude*rawLogGamma), math.Exp((magnitude+1)*rawLogGamma)
		case key < 0:
			magnitude := float64(-key - 256)
			low, high = -math.Exp((magnitude+1)*rawLogGamma), -math.Exp(magnitude*rawLogGamma)
		}
		low, high = clampHistogramRange(low, high, hist.Min, hist.Max)
		bins = append(bins, histogramBin{low: low, high: high, weight: float64(count)})
	}
	return bins, true
}

func clampHistogramRange(low, high float64, minValue, maxValue *float64) (float64, float64) {
	if minValue != nil && high < *minValue {
		low, high = *minValue, *minValue
	} else if minValue != nil {
		low = math.Max(low, *minValue)
	}
	if maxValue != nil && low > *maxValue {
		low, high = *maxValue, *maxValue
	} else if maxValue != nil {
		high = math.Min(high, *maxValue)
	}
	return low, high
}

func gkArrayBins(hist *ingest.HistogramData) ([]histogramBin, bool) {
	if hist.BucketMapping != "datadog.gkarray" || len(hist.BucketValues) != len(hist.BucketCounts) {
		return nil, false
	}
	bins := make([]histogramBin, 0, len(hist.BucketValues))
	for i, value := range hist.BucketValues {
		count := hist.BucketCounts[i]
		if count == 0 {
			continue
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, false
		}
		bins = append(bins, histogramBin{low: value, high: value, weight: float64(count)})
	}
	return bins, true
}

func histogramCell(operation, group string, index int, populations []histogramPopulation) (aggregate.Bucket, float64, string) {
	totalCount, totalSum := 0.0, 0.0
	allSums := true
	allBins := true
	allFinite := true
	bins := make([]histogramBin, 0)
	for _, population := range populations {
		totalCount += population.count
		switch {
		case population.sum == nil:
			if population.count > 0 {
				allSums = false
			}
		case math.IsNaN(*population.sum) || math.IsInf(*population.sum, 0):
			allFinite = false
		default:
			totalSum += *population.sum
		}
		if population.count > 0 && (!population.hasBins || population.unsupported) {
			allBins = false
		}
		bins = append(bins, population.bins...)
	}
	switch operation {
	case "observation_count":
		return aggregate.Bucket{Name: group, Index: index, Value: totalCount}, math.Abs(totalCount), ""
	case "weighted_mean":
		if totalCount == 0 {
			return aggregate.Bucket{Name: group, Index: index, Missing: true}, 0, ""
		}
		if !allSums || !allFinite {
			return aggregate.Bucket{Name: group, Index: index, Missing: true}, float64(len(populations)), noticeWeightedMeanSum
		}
		return aggregate.Bucket{Name: group, Index: index, Value: totalSum / totalCount}, math.Abs(totalCount * (totalSum / totalCount)), ""
	default:
		q := map[string]float64{
			"histogram_p50": 0.50,
			"histogram_p95": 0.95,
			"histogram_p99": 0.99,
		}[operation]
		if totalCount == 0 {
			return aggregate.Bucket{Name: group, Index: index, Missing: true}, 0, ""
		}
		if !allBins {
			return aggregate.Bucket{Name: group, Index: index, Missing: true}, totalCount, noticePercentileNoBins
		}
		value, ok := estimateHistogramQuantile(bins, q)
		notice := ""
		if !ok {
			notice = noticePercentileOpen
		}
		return aggregate.Bucket{Name: group, Index: index, Value: value, Missing: !ok}, totalCount, notice
	}
}

func estimateHistogramQuantile(bins []histogramBin, q float64) (float64, bool) {
	ordered := append([]histogramBin(nil), bins...)
	total := 0.0
	for _, bin := range ordered {
		if bin.weight > 0 {
			total += bin.weight
		}
	}
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return 0, false
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].low != ordered[j].low {
			return ordered[i].low < ordered[j].low
		}
		if ordered[i].high != ordered[j].high {
			return ordered[i].high < ordered[j].high
		}
		if ordered[i].linear != ordered[j].linear {
			return !ordered[i].linear
		}
		return ordered[i].weight < ordered[j].weight
	})
	merged := make([]histogramBin, 0, len(ordered))
	for _, bin := range ordered {
		if bin.weight <= 0 {
			continue
		}
		n := len(merged)
		if n > 0 && bin.low == merged[n-1].low && bin.high == merged[n-1].high &&
			bin.linear == merged[n-1].linear {
			merged[n-1].weight += bin.weight
		} else {
			merged = append(merged, bin)
		}
	}
	target, accumulated := q*total, 0.0
	for _, bin := range merged {
		next := accumulated + bin.weight
		if target > next {
			accumulated = next
			continue
		}
		if math.IsInf(bin.low, 0) || math.IsInf(bin.high, 0) {
			return 0, false
		}
		if bin.linear && bin.high != bin.low {
			fraction := (target - accumulated) / bin.weight
			value := bin.low + math.Max(0, math.Min(1, fraction))*(bin.high-bin.low)
			return value, !math.IsNaN(value) && !math.IsInf(value, 0)
		}
		value := bin.low
		if bin.low != bin.high && bin.low > 0 && bin.high > 0 {
			value = math.Sqrt(bin.low * bin.high)
		} else if bin.low != bin.high && bin.low < 0 && bin.high < 0 {
			value = -math.Sqrt(math.Abs(bin.low * bin.high))
		} else if bin.low <= 0 || bin.high <= 0 {
			value = (bin.low + bin.high) / 2
		}
		return value, !math.IsNaN(value) && !math.IsInf(value, 0)
	}
	return 0, false
}
