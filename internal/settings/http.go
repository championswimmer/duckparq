package settings

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

// Response is the body of GET and PUT /api/v1/settings.
type Response struct {
	Settings  map[string]string `json:"settings"`
	Defaults  map[string]string `json:"defaults"`
	UpdatedAt *time.Time        `json:"updated_at,omitempty"`
}

type updateRequest struct {
	Settings map[string]string `json:"settings"`
}

// RegisterRoutes mounts the settings API behind the admin session check.
func (s *Store) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/v1/settings", requireAuth(s.handleGet))
	mux.HandleFunc("PUT /api/v1/settings", requireAuth(s.handlePut))
}

func (s *Store) response() Response {
	resp := Response{Settings: s.Get().Map(), Defaults: Defaults().Map()}
	if t := s.UpdatedAt(); !t.IsZero() {
		resp.UpdatedAt = &t
	}
	return resp
}

func (s *Store) handleGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.response())
}

func (s *Store) handlePut(w http.ResponseWriter, r *http.Request) {
	var req updateRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body: " + err.Error()})
		return
	}
	if len(req.Settings) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "settings must not be empty"})
		return
	}
	if _, err := s.Update(r.Context(), req.Settings); err != nil {
		var verr *ValidationError
		switch {
		case errors.As(err, &verr):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": verr.Error(), "key": verr.Key})
		case errors.Is(err, ErrUnknownKey):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			log.Printf("settings update failed: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save settings"})
		}
		return
	}
	writeJSON(w, http.StatusOK, s.response())
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
