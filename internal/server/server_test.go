package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
	"github.com/championswimmer/duckparq/internal/query"
	"github.com/championswimmer/duckparq/internal/storage"
)

func TestServerRoutes(t *testing.T) {
	engine := storage.NewMemoryStubEngine()
	buf := ingest.NewBuffer(100, time.Second, engine)
	otlp := ingest.NewOTLPHandler(buf)
	api := query.NewAPI(engine, false)
	h := NewHandler(otlp, api, "")

	// Healthcheck
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health status = %d, want 200", rec.Code)
	}

	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("invalid health json: %v", err)
	}
	if health["status"] != "ok" {
		t.Fatalf("unexpected health status: %+v", health)
	}

	// OTLP traces ingest
	for _, path := range []string{"/v1/traces", "/v1/metrics", "/v1/logs"} {
		ingReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		ingRec := httptest.NewRecorder()
		h.ServeHTTP(ingRec, ingReq)
		if ingRec.Code != http.StatusAccepted {
			t.Fatalf("POST %s status = %d, want 202", path, ingRec.Code)
		}
	}
}
