package query

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/storage"
)

// The lightweight memory stub serves raw rows. Production widget reads run on DuckLake.
type widgetEngine interface {
	Aggregate(context.Context, aggregate.Plan) (any, error)
	QuerySuggestions(context.Context, string, string, bool, []string, time.Time, time.Time) ([]string, error)
}

func widgetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "query timed out")
	case errors.Is(err, context.Canceled):
		writeError(w, http.StatusServiceUnavailable, "query canceled")
	case errors.Is(err, storage.ErrQueryRowLimit):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "unable to query telemetry")
	}
}

func (a *API) HandleAggregate(w http.ResponseWriter, r *http.Request) {
	var spec aggregate.Spec
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, aggregate.MaxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid widget query JSON or unsupported field")
		return
	}
	p, err := spec.Plan(time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), storage.QueryTimeout)
	defer cancel()
	if len(p.Tags) > 0 || strings.HasPrefix(p.GroupBy, "tag:") {
		reg, err := a.registry.Snapshot(ctx)
		if err != nil {
			widgetError(w, err)
			return
		}
		if err := p.Resolve(reg); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if p.Services != nil && len(p.Services) == 0 {
			writeJSON(w, http.StatusOK, p.Result(nil, false))
			return
		}
	}
	engine, ok := a.engine.(widgetEngine)
	if !ok {
		writeError(w, http.StatusNotImplemented, "widget queries require DuckLake")
		return
	}
	result, err := engine.Aggregate(ctx, p)
	if err != nil {
		widgetError(w, err)
		return
	}
	// A rate or period difference outside float64 range cannot be JSON encoded.
	encoded, err := json.Marshal(result)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "result exceeds the supported numeric range")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encoded)
}

func (a *API) HandleQueryNames(w http.ResponseWriter, r *http.Request) {
	a.querySuggestions(w, r, false)
}
func (a *API) HandleQueryAttributes(w http.ResponseWriter, r *http.Request) {
	a.querySuggestions(w, r, true)
}

func (a *API) querySuggestions(w http.ResponseWriter, r *http.Request, attributes bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query string")
		return
	}
	signals := []string{q.Get("signal")}
	name := q.Get("name")
	key := "names"
	if attributes {
		key = "attributes"
		if signals[0] == "" && name != "" {
			signals = []string{"metrics", "spans", "logs"}
		}
	}
	for _, signal := range signals {
		if err := aggregate.ValidateSource(signal, name); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	filter, err := parseTags(q["tag"])
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), storage.QueryTimeout)
	defer cancel()
	var services []string
	if len(filter) > 0 {
		reg, err := a.registry.Snapshot(ctx)
		if err != nil {
			widgetError(w, err)
			return
		}
		services = reg.ResolveServices(filter)
		if len(services) == 0 {
			writeJSON(w, http.StatusOK, map[string][]string{key: {}})
			return
		}
	}
	engine, ok := a.engine.(widgetEngine)
	if !ok {
		writeError(w, http.StatusNotImplemented, "widget queries require DuckLake")
		return
	}
	end := time.Now().UTC()
	valid := aggregate.ValidName
	if attributes {
		valid = aggregate.ValidAttributeKey
	}
	values := map[string]bool{}
	windows := []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, 6 * time.Hour, time.Hour, 15 * time.Minute}
	for _, signal := range signals {
		var (
			items []string
			err   error
		)
		for _, w := range windows {
			items, err = engine.QuerySuggestions(ctx, signal, name, attributes, services, end.Add(-w), end)
			if !errors.Is(err, storage.ErrQueryRowLimit) {
				break
			}
		}
		if err != nil {
			widgetError(w, err)
			return
		}
		for _, item := range items {
			if valid(item) {
				values[item] = true
			}
		}
	}
	out := slices.Sorted(maps.Keys(values))
	if out == nil {
		out = []string{}
	}
	writeJSON(w, http.StatusOK, map[string][]string{key: out[:min(100, len(out))]})
}
