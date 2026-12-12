package storage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

const (
	defaultMetricDiscoveryLimit = 100
	maxMetricDiscoveryLimit     = 100
	maxMetricDimensionKeys      = 32
	maxMetricDimensionValues    = 20
	maxMetricServices           = 100
)

var ErrInvalidMetricCursor = errors.New("invalid metric discovery cursor")

type metricIdentity struct {
	Kind        string
	Type        string
	Name        string
	Unit        string
	Temporality string
	Monotonic   bool
}

func (k metricIdentity) less(other metricIdentity) bool {
	left := [...]string{k.Name, k.Kind, k.Type, k.Unit, k.Temporality, fmt.Sprint(k.Monotonic)}
	right := [...]string{other.Name, other.Kind, other.Type, other.Unit, other.Temporality, fmt.Sprint(other.Monotonic)}
	for i := range left {
		if left[i] != right[i] {
			return left[i] < right[i]
		}
	}
	return false
}

type boundedLexSet struct {
	limit     int
	values    map[string]struct{}
	truncated bool
}

func newBoundedLexSet(limit int) *boundedLexSet {
	return &boundedLexSet{limit: limit, values: map[string]struct{}{}}
}

func (s *boundedLexSet) add(value string) (removed string, didRemove bool) {
	if _, ok := s.values[value]; ok {
		return "", false
	}
	if len(s.values) < s.limit {
		s.values[value] = struct{}{}
		return "", false
	}
	s.truncated = true
	largest := ""
	for candidate := range s.values {
		if largest == "" || candidate > largest {
			largest = candidate
		}
	}
	if value >= largest {
		return "", false
	}
	delete(s.values, largest)
	s.values[value] = struct{}{}
	return largest, true
}

func (s *boundedLexSet) sorted() []string {
	out := make([]string, 0, len(s.values))
	for value := range s.values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

type metricDiscoveryGroup struct {
	identity              metricIdentity
	services              *boundedLexSet
	dimensionKeys         *boundedLexSet
	dimensionValues       map[string]*boundedLexSet
	lastSeen              time.Time
	hasDistribution       bool
	allDistributionSums   bool
	hasBins               bool
	unsupportedPercentile bool
}

func metricKindForPoint(point ingest.MetricPoint) string {
	switch {
	case point.Type == "sum" && point.AggregationTemporality == "DELTA" && point.IsMonotonic:
		return "delta_counter"
	case point.Type == "sum" && point.AggregationTemporality == "CUMULATIVE" && point.IsMonotonic:
		return "cumulative_counter"
	case point.Type == "gauge" && point.Attributes["dd.metric_type"] == "rate":
		return "rate"
	default:
		return point.Type
	}
}

// metricNameMatchesSearch reports whether every lowercased token is a substring of name (case-insensitive).
func metricNameMatchesSearch(name string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	lowered := strings.ToLower(name)
	for _, token := range tokens {
		if !strings.Contains(lowered, token) {
			return false
		}
	}
	return true
}

func metricMatchesDiscovery(point ingest.MetricPoint, params MetricDiscoveryParams, taggedServices map[string]struct{}) bool {
	if point.Timestamp.Before(params.Start) || !point.Timestamp.Before(params.End) {
		return false
	}
	if params.Service != "" && point.ServiceName != params.Service {
		return false
	}
	switch {
	case params.TaggedServices == nil:
	case len(params.TaggedServices) == 0:
		return false
	default:
		if _, found := taggedServices[point.ServiceName]; !found {
			return false
		}
	}
	kind := metricKindForPoint(point)
	if params.Name != "" && point.Name != params.Name {
		return false
	}
	if params.Prefix != "" && !strings.HasPrefix(point.Name, params.Prefix) {
		return false
	}
	if !metricNameMatchesSearch(point.Name, params.Search) {
		return false
	}
	if params.MetricType != "" {
		switch params.MetricType {
		case "gauge", "rate", "histogram", "exponential_histogram", "summary",
			"delta_counter", "cumulative_counter":
			if kind != params.MetricType {
				return false
			}
		case "sum":
			if point.Type != "sum" {
				return false
			}
		default:
			return false
		}
	}
	if params.Unit != nil && point.Unit != *params.Unit {
		return false
	}
	if params.AggregationTemporality != "" && point.AggregationTemporality != params.AggregationTemporality {
		return false
	}
	return params.Monotonic == nil || point.IsMonotonic == *params.Monotonic
}

func ordinaryMetricAttribute(key string) bool {
	switch key {
	case "histogram.count", "histogram.sum", "histogram.min", "histogram.max",
		"summary.count", "summary.sum", "dd.metric_type":
		return false
	default:
		return !strings.HasPrefix(key, "summary.quantile.")
	}
}

func buildMetricDiscovery(ctx context.Context, points []ingest.MetricPoint, params MetricDiscoveryParams) (MetricDiscoveryResult, error) {
	if err := ctx.Err(); err != nil {
		return MetricDiscoveryResult{}, err
	}
	groups := make(map[metricIdentity]*metricDiscoveryGroup)
	taggedServices := make(map[string]struct{}, len(params.TaggedServices))
	for _, service := range params.TaggedServices {
		taggedServices[service] = struct{}{}
	}
	for _, point := range points {
		if err := ctx.Err(); err != nil {
			return MetricDiscoveryResult{}, err
		}
		if !metricMatchesDiscovery(point, params, taggedServices) {
			continue
		}
		identity := metricIdentity{
			Kind:        metricKindForPoint(point),
			Type:        point.Type,
			Name:        point.Name,
			Unit:        point.Unit,
			Temporality: point.AggregationTemporality,
			Monotonic:   point.IsMonotonic,
		}
		group := groups[identity]
		if group == nil {
			group = &metricDiscoveryGroup{
				identity:            identity,
				services:            newBoundedLexSet(maxMetricServices),
				dimensionKeys:       newBoundedLexSet(maxMetricDimensionKeys),
				dimensionValues:     map[string]*boundedLexSet{},
				allDistributionSums: true,
			}
			groups[identity] = group
		}
		group.services.add(point.ServiceName)
		if point.Timestamp.After(group.lastSeen) {
			group.lastSeen = point.Timestamp.UTC()
		}
		for key, value := range point.Attributes {
			if !ordinaryMetricAttribute(key) {
				continue
			}
			removed, didRemove := group.dimensionKeys.add(key)
			if didRemove {
				delete(group.dimensionValues, removed)
			}
			if _, retained := group.dimensionKeys.values[key]; !retained {
				continue
			}
			values := group.dimensionValues[key]
			if values == nil {
				values = newBoundedLexSet(maxMetricDimensionValues)
				group.dimensionValues[key] = values
			}
			values.add(value)
		}
		switch point.Type {
		case "histogram", "exponential_histogram", "summary":
			histogram := point.Histogram
			if histogram != nil {
				group.hasDistribution = true
				group.allDistributionSums = group.allDistributionSums && histogram.Sum != nil
				population := populationFromHistogram(histogram)
				group.hasBins = group.hasBins || population.hasBins
				group.unsupportedPercentile = group.unsupportedPercentile || population.unsupported
			}
		}
	}

	identities := make([]metricIdentity, 0, len(groups))
	for identity := range groups {
		identities = append(identities, identity)
	}
	sort.Slice(identities, func(i, j int) bool { return identities[i].less(identities[j]) })

	after, err := decodeMetricCursor(params.Cursor)
	if err != nil {
		return MetricDiscoveryResult{}, err
	}
	start := 0
	if after != nil {
		start = sort.Search(len(identities), func(i int) bool { return !identities[i].less(*after) })
		for start < len(identities) && identities[start] == *after {
			start++
		}
	}
	limit := params.Limit
	if limit <= 0 {
		limit = defaultMetricDiscoveryLimit
	}
	if limit > maxMetricDiscoveryLimit {
		limit = maxMetricDiscoveryLimit
	}
	end := min(start+limit, len(identities))
	metadata := make([]MetricMetadata, 0, end-start)
	for _, identity := range identities[start:end] {
		group := groups[identity]
		metadata = append(metadata, group.metadata())
	}
	result := MetricDiscoveryResult{Metrics: metadata}
	if end < len(identities) {
		result.NextCursor = encodeMetricCursor(identities[end-1])
	}
	return result, nil
}

func (g *metricDiscoveryGroup) metadata() MetricMetadata {
	keys := g.dimensionKeys.sorted()
	values := make(map[string][]string, len(keys))
	dimensionsTruncated := g.dimensionKeys.truncated
	for _, key := range keys {
		set := g.dimensionValues[key]
		if set != nil {
			values[key] = set.sorted()
			dimensionsTruncated = dimensionsTruncated || set.truncated
		}
	}
	operations := validMetricOperations(g)
	servicesTruncated := g.services.truncated
	return MetricMetadata{
		Kind:                g.identity.Kind,
		Type:                g.identity.Type,
		Name:                g.identity.Name,
		Unit:                g.identity.Unit,
		Temporality:         g.identity.Temporality,
		Monotonic:           g.identity.Monotonic,
		Services:            g.services.sorted(),
		LastSeen:            g.lastSeen.UTC(),
		DimensionKeys:       keys,
		DimensionValues:     values,
		ValidOperations:     operations,
		Truncated:           servicesTruncated || dimensionsTruncated,
		ServicesTruncated:   servicesTruncated,
		DimensionsTruncated: dimensionsTruncated,
	}
}

func validMetricOperations(group *metricDiscoveryGroup) []string {
	switch group.identity.Kind {
	case "gauge":
		return []string{"gauge_level"}
	case "delta_counter":
		return []string{"delta_total", "throughput"}
	case "cumulative_counter":
		return []string{"cumulative_increase", "throughput"}
	case "rate":
		return []string{"throughput"}
	case "histogram", "exponential_histogram", "summary":
		if !group.hasDistribution {
			return []string{}
		}
		operations := []string{"observation_count"}
		if group.allDistributionSums {
			operations = append(operations, "weighted_mean")
		}
		if group.identity.Kind != "summary" && group.hasBins && !group.unsupportedPercentile {
			operations = append(operations, "histogram_p50", "histogram_p95", "histogram_p99")
		}
		return operations
	default:
		return []string{}
	}
}

func encodeMetricCursor(identity metricIdentity) string {
	payload, err := json.Marshal(struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Type        string `json:"type"`
		Unit        string `json:"unit"`
		Temporality string `json:"temporality,omitempty"`
		Monotonic   bool   `json:"monotonic"`
	}{
		Name: identity.Name, Kind: identity.Kind, Type: identity.Type, Unit: identity.Unit,
		Temporality: identity.Temporality, Monotonic: identity.Monotonic,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeMetricCursor(raw string) (*metricIdentity, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, ErrInvalidMetricCursor
	}
	var cursor struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Type        string `json:"type"`
		Unit        string `json:"unit"`
		Temporality string `json:"temporality"`
		Monotonic   bool   `json:"monotonic"`
	}
	if err := json.Unmarshal(payload, &cursor); err != nil || cursor.Name == "" || cursor.Kind == "" || cursor.Type == "" {
		return nil, ErrInvalidMetricCursor
	}
	return &metricIdentity{
		Name: cursor.Name, Kind: cursor.Kind, Type: cursor.Type, Unit: cursor.Unit,
		Temporality: cursor.Temporality, Monotonic: cursor.Monotonic,
	}, nil
}
