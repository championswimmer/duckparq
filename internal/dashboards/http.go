package dashboards

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

// RegisterRoutes mounts the dashboard API behind the same session check as the query API.
func (s *Store) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/v1/dashboards", requireAuth(s.list))
	mux.HandleFunc("POST /api/v1/dashboards", requireAuth(s.saveDashboard))
	mux.HandleFunc("GET /api/v1/dashboards/{id}", requireAuth(s.detail))
	mux.HandleFunc("PUT /api/v1/dashboards/{id}", requireAuth(s.saveDashboard))
	mux.HandleFunc("DELETE /api/v1/dashboards/{id}", requireAuth(s.deleteDashboard))
	mux.HandleFunc("POST /api/v1/dashboards/{id}/widgets", requireAuth(s.saveWidget))
	mux.HandleFunc("PUT /api/v1/widgets/{id}", requireAuth(s.saveWidget))
	mux.HandleFunc("DELETE /api/v1/widgets/{id}", requireAuth(s.deleteWidget))
	mux.HandleFunc("PUT /api/v1/dashboards/{id}/order", requireAuth(s.reorder))
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func sendResult(w http.ResponseWriter, status int, body any, err error) {
	switch {
	case err == nil:
		respond(w, status, body)
	case errors.Is(err, sql.ErrNoRows):
		respond(w, http.StatusNotFound, map[string]string{"error": "dashboard or widget not found"})
	case errors.Is(err, ErrInvalid):
		respond(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		respond(w, http.StatusInternalServerError, map[string]string{"error": "unable to access dashboard data"})
	}
}

func readBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil && dec.Decode(new(json.RawMessage)) != io.EOF {
		err = errors.New("expected one JSON value")
	}
	if err != nil {
		respond(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		respond(w, http.StatusBadRequest, map[string]string{"error": "id must be a positive integer"})
		return 0, false
	}
	return id, true
}

func (s *Store) list(w http.ResponseWriter, r *http.Request) {
	items, err := s.List(r.Context())
	sendResult(w, http.StatusOK, map[string]any{"dashboards": items}, err)
}

func (s *Store) detail(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, err := s.Get(r.Context(), id)
	sendResult(w, http.StatusOK, d, err)
}

func (s *Store) saveDashboard(w http.ResponseWriter, r *http.Request) {
	var id int64
	status := http.StatusCreated
	if r.Method == http.MethodPut {
		var ok bool
		id, ok = pathID(w, r)
		if !ok {
			return
		}
		status = http.StatusOK
	}
	var in DashboardInput
	if !readBody(w, r, &in) {
		return
	}
	d, err := s.SaveDashboard(r.Context(), id, in)
	sendResult(w, status, d, err)
}

func (s *Store) deleteDashboard(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	sendResult(w, http.StatusNoContent, nil, s.DeleteDashboard(r.Context(), id))
}

func (s *Store) saveWidget(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in WidgetInput
	if !readBody(w, r, &in) {
		return
	}
	if r.Method == http.MethodPost {
		widget, err := s.SaveWidget(r.Context(), id, 0, in)
		sendResult(w, http.StatusCreated, widget, err)
	} else {
		widget, err := s.SaveWidget(r.Context(), 0, id, in)
		sendResult(w, http.StatusOK, widget, err)
	}
}

func (s *Store) deleteWidget(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	sendResult(w, http.StatusNoContent, nil, s.DeleteWidget(r.Context(), id))
}

func (s *Store) reorder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var order []int64
	if !readBody(w, r, &order) {
		return
	}
	if order == nil {
		respond(w, http.StatusBadRequest, map[string]string{"error": "expected an array of widget ids"})
		return
	}
	sendResult(w, http.StatusNoContent, nil, s.Reorder(r.Context(), id, order))
}
