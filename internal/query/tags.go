package query

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

type serviceDetail struct {
	Name     string            `json:"name"`
	LastSeen *time.Time        `json:"lastSeen"`
	Tags     map[string]string `json:"tags"`
}

func (a *API) HandleTags(w http.ResponseWriter, r *http.Request) {
	reg, err := a.registry.Snapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"axes": reg.Axes()})
}

func (a *API) HandleReplaceTags(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Service string            `json:"service"`
		Tags    map[string]string `json:"tags"`
		Axis    string            `json:"axis"`
		Value   json.RawMessage   `json:"value"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		writeError(w, http.StatusBadRequest, "expected a JSON object with service tags or an atomic axis edit")
		return
	}
	err := error(nil)
	if body.Tags != nil {
		err = a.registry.Replace(r.Context(), body.Service, body.Tags)
	} else {
		if len(body.Value) == 0 {
			writeError(w, http.StatusBadRequest, "atomic tag edit requires an explicit value or null")
			return
		}
		var value *string
		if err := json.Unmarshal(body.Value, &value); err != nil {
			writeError(w, http.StatusBadRequest, "atomic tag value must be a string or null")
			return
		}
		err = a.registry.Update(r.Context(), body.Service, body.Axis, value)
	}
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, tags.ErrInvalid) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseTags(raw []string) (map[string]string, error) {
	filter := map[string]string{}
	for _, tag := range raw {
		if strings.TrimSpace(tag) == "" {
			continue
		}
		a, v, _ := strings.Cut(tag, ":")
		axis, value, err := tags.Normalize(a, v)
		if err != nil {
			return nil, err
		}
		if old, ok := filter[axis]; ok && old != value {
			return nil, fmt.Errorf("conflicting values for tag axis %q", axis)
		}
		filter[axis] = value
	}
	return filter, nil
}

// Only service discovery and requests with active filters need SQLite.
func (a *API) queryParams(w http.ResponseWriter, r *http.Request, includeRegistry bool) (storage.QueryParams, tags.Snapshot, bool) {
	paramsDone := diagnostics.StartStage(r.Context(), diagnostics.StageQueryParams)
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		paramsDone()
		writeTimedError(w, r, http.StatusBadRequest, "invalid query string")
		return storage.QueryParams{}, nil, false
	}
	p, err := parseParams(q)
	if err != nil {
		paramsDone()
		writeTimedError(w, r, http.StatusBadRequest, err.Error())
		return p, nil, false
	}
	filter, err := parseTags(q["tag"])
	if err != nil {
		paramsDone()
		writeTimedError(w, r, http.StatusBadRequest, err.Error())
		return p, nil, false
	}
	if !includeRegistry && len(filter) == 0 {
		paramsDone()
		return p, nil, true
	}
	paramsDone()
	registryDone := diagnostics.StartStage(r.Context(), diagnostics.StageRegistry)
	reg, err := a.registry.Snapshot(r.Context())
	registryDone()
	if err != nil {
		writeTimedError(w, r, http.StatusInternalServerError, err.Error())
		return p, nil, false
	}
	p.TaggedServices = reg.ResolveServices(filter)
	return p, reg, true
}
