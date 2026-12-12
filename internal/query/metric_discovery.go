package query

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/storage"
)

func (a *API) HandleMetricDiscovery(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query string")
		return
	}
	params, err := parseMetricDiscoveryParams(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, err := parseTags(q["tag"])
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), storage.QueryTimeout)
	defer cancel()
	if len(filter) > 0 {
		registry, err := a.registry.Snapshot(ctx)
		if err != nil {
			metricDiscoveryError(w, err)
			return
		}
		params.TaggedServices = registry.ResolveServices(filter)
		if len(params.TaggedServices) == 0 {
			writeJSON(w, http.StatusOK, storage.MetricDiscoveryResult{Metrics: []storage.MetricMetadata{}})
			return
		}
	}
	result, err := a.engine.DiscoverMetrics(ctx, params)
	if err != nil {
		metricDiscoveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func metricDiscoveryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrInvalidMetricCursor):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "metric discovery timed out; narrow the time range or selectors")
	case errors.Is(err, storage.ErrQueryRowLimit):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		widgetError(w, err)
	}
}

func parseMetricDiscoveryParams(q url.Values) (storage.MetricDiscoveryParams, error) {
	start, err := parseTimestampParam(q.Get("start"))
	if err != nil {
		return storage.MetricDiscoveryParams{}, fmt.Errorf("invalid start: %w", err)
	}
	end, err := parseTimestampParam(q.Get("end"))
	if err != nil {
		return storage.MetricDiscoveryParams{}, fmt.Errorf("invalid end: %w", err)
	}
	if start.IsZero() || end.IsZero() {
		return storage.MetricDiscoveryParams{}, errors.New("metric discovery requires explicit start and end")
	}
	if !end.After(start) {
		return storage.MetricDiscoveryParams{}, errors.New("invalid time range: end must be after start")
	}

	name := strings.TrimSpace(q.Get("name"))
	if name != "" && !aggregate.ValidName(name) {
		return storage.MetricDiscoveryParams{}, errors.New("invalid name")
	}
	prefix := strings.TrimSpace(q.Get("prefix"))
	prefixAlias := strings.TrimSpace(q.Get("name_prefix"))
	if prefix != "" && prefixAlias != "" && prefix != prefixAlias {
		return storage.MetricDiscoveryParams{}, errors.New("prefix and name_prefix disagree")
	}
	if prefix == "" {
		prefix = prefixAlias
	}
	if prefix != "" && !aggregate.ValidName(prefix) {
		return storage.MetricDiscoveryParams{}, errors.New("invalid prefix")
	}
	if name != "" && prefix != "" {
		return storage.MetricDiscoveryParams{}, errors.New("name and prefix are mutually exclusive")
	}

	search := q.Get("q")
	searchAlias := q.Get("search")
	if q.Has("q") && q.Has("search") && search != searchAlias {
		return storage.MetricDiscoveryParams{}, errors.New("q and search disagree")
	}
	if !q.Has("q") {
		search = searchAlias
	}
	tokens, err := aggregate.SearchTokens(search)
	if err != nil {
		return storage.MetricDiscoveryParams{}, err
	}

	metricType, err := aggregate.CanonicalMetricType(q.Get("metric_type"), q.Get("type"))
	if err != nil {
		return storage.MetricDiscoveryParams{}, err
	}
	temporality, err := aggregate.CanonicalTemporality(q.Get("aggregation_temporality"), q.Get("temporality"))
	if err != nil {
		return storage.MetricDiscoveryParams{}, err
	}
	unit, err := canonicalOptionalParam(q, "unit", "metric_unit")
	if err != nil {
		return storage.MetricDiscoveryParams{}, err
	}
	monotonic, err := parseOptionalBool(q.Get("monotonic"), "monotonic")
	if err != nil {
		return storage.MetricDiscoveryParams{}, err
	}
	if err := validateDiscoveryMetricSelectors(metricType, temporality, monotonic); err != nil {
		return storage.MetricDiscoveryParams{}, err
	}

	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > maxDiscoveryPageSize {
			return storage.MetricDiscoveryParams{}, fmt.Errorf("invalid limit %q: must be between 1 and %d", raw, maxDiscoveryPageSize)
		}
	}
	return storage.MetricDiscoveryParams{
		Name:                   name,
		Prefix:                 prefix,
		Search:                 tokens,
		Service:                q.Get("service"),
		MetricType:             metricType,
		Unit:                   unit,
		AggregationTemporality: temporality,
		Monotonic:              monotonic,
		Start:                  start,
		End:                    end,
		Limit:                  limit,
		Cursor:                 strings.TrimSpace(q.Get("cursor")),
	}, nil
}

const maxDiscoveryPageSize = 100

func canonicalOptionalParam(q url.Values, primary, alias string) (*string, error) {
	var primaryValue, aliasValue *string
	if values, ok := q[primary]; ok {
		value := ""
		if len(values) > 0 {
			value = values[0]
		}
		primaryValue = &value
	}
	if values, ok := q[alias]; ok {
		value := ""
		if len(values) > 0 {
			value = values[0]
		}
		aliasValue = &value
	}
	return aggregate.CanonicalUnit(primaryValue, aliasValue)
}

func validateDiscoveryMetricSelectors(metricType, temporality string, monotonic *bool) error {
	switch metricType {
	case "delta_counter":
		if temporality != "" && temporality != "DELTA" {
			return errors.New("delta_counter requires DELTA temporality")
		}
		if monotonic != nil && !*monotonic {
			return errors.New("delta_counter requires monotonic true")
		}
	case "cumulative_counter":
		if temporality != "" && temporality != "CUMULATIVE" {
			return errors.New("cumulative_counter requires CUMULATIVE temporality")
		}
		if monotonic != nil && !*monotonic {
			return errors.New("cumulative_counter requires monotonic true")
		}
	case "rate":
		if temporality != "" {
			return errors.New("rate does not accept temporality")
		}
		if monotonic != nil && *monotonic {
			return errors.New("rate requires monotonic false")
		}
	case "summary":
		if temporality != "" {
			return errors.New("summary does not accept temporality")
		}
	}
	return nil
}
