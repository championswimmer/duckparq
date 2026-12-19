package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/demo"
)

func TestDemoGenerationSwapAndReseed(t *testing.T) {
	ctx := t.Context()
	baseDir := t.TempDir()
	cfg := config.Config{
		HTTPAddr:      ":0",
		AdminPassword: "duckparq",
		DemoMode:      true,
		// Even if stray S3 config is present, demo mode must ignore it.
		S3: config.S3Config{
			Endpoint:        "https://example.invalid",
			Bucket:          "prod-bucket-should-not-be-used",
			Region:          "iad",
			AccessKeyID:     "key",
			SecretAccessKey: "secret",
		},
	}

	gen1Dir := filepath.Join(baseDir, "demo-gen-1")
	now1 := time.Now().UTC()
	gen1, report1, err := newDemoGeneration(ctx, cfg, gen1Dir, demo.SeedOptions{
		Now:        now1,
		Window:     2 * time.Hour,
		RandomSeed: 101,
	})
	if err != nil {
		t.Fatalf("newDemoGeneration gen1: %v", err)
	}
	if report1.Dashboards != 4 || report1.Services != 5 {
		t.Fatalf("unexpected gen1 report: %+v", report1)
	}

	swapHandler := newSwappableDemoHandler(gen1)
	srv := httptest.NewServer(swapHandler)
	t.Cleanup(func() {
		srv.Close()
		if cur := swapHandler.Current(); cur != nil {
			_ = cur.Close()
		}
	})

	// 1. Health reports s3Enabled: false.
	healthResp, err := http.Get(srv.URL + "/api/v1/health")
	if err != nil {
		t.Fatalf("GET health: %v", err)
	}
	var healthPayload struct {
		Status    string `json:"status"`
		S3Enabled bool   `json:"s3Enabled"`
	}
	if err := json.NewDecoder(healthResp.Body).Decode(&healthPayload); err != nil {
		_ = healthResp.Body.Close()
		t.Fatalf("decode health: %v", err)
	}
	_ = healthResp.Body.Close()
	if healthPayload.Status != "ok" || healthPayload.S3Enabled {
		t.Fatalf("unexpected health payload: %+v", healthPayload)
	}

	// 2. Login with password "duckparq" and inspect dashboards + query a widget.
	cookie1 := loginDemoCookie(t, srv.URL, "duckparq")
	dashboards1 := listDemoDashboards(t, srv.URL, cookie1)
	if len(dashboards1) != 4 {
		t.Fatalf("expected 4 dashboards in gen1, got %d", len(dashboards1))
	}
	queryDemoOrdersStat(t, srv.URL, cookie1)

	// 3. Build generation 2 and swap it atomically.
	gen2Dir := filepath.Join(baseDir, "demo-gen-2")
	gen2, _, err := newDemoGeneration(ctx, cfg, gen2Dir, demo.SeedOptions{
		Now:        time.Now().UTC(),
		Window:     2 * time.Hour,
		RandomSeed: 202,
	})
	if err != nil {
		t.Fatalf("newDemoGeneration gen2: %v", err)
	}
	prev := swapHandler.Swap(gen2)
	if err := prev.Close(); err != nil {
		t.Fatalf("close gen1: %v", err)
	}

	// Old generation directory must be cleaned up from disk.
	if _, err := os.Stat(gen1Dir); !os.IsNotExist(err) {
		t.Fatalf("expected gen1 dir %s to be deleted after swap, stat err=%v", gen1Dir, err)
	}

	// Old SQLite session cookie must no longer be accepted because SQLite was reseeded fresh.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/dashboards", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie1)
	oldSessResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = oldSessResp.Body.Close()
	if oldSessResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old session to be invalid (401) after SQLite reseed, got %d", oldSessResp.StatusCode)
	}

	// Fresh login works on generation 2 and serves dashboards + queries.
	cookie2 := loginDemoCookie(t, srv.URL, "duckparq")
	dashboards2 := listDemoDashboards(t, srv.URL, cookie2)
	if len(dashboards2) != 4 {
		t.Fatalf("expected 4 dashboards in gen2, got %d", len(dashboards2))
	}
	queryDemoOrdersStat(t, srv.URL, cookie2)
}

func TestRunSeedDemoCLIPath(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	cfg := config.Config{
		AuthDBPath:          filepath.Join(dir, "duckparq_auth.db"),
		DuckLakeCatalogPath: filepath.Join(dir, "catalog.ducklake"),
		DuckLakeDataPath:    filepath.Join(dir, "ducklake_data"),
		AdminPassword:       "duckparq",
	}
	if err := runSeedDemo(ctx, cfg, 2*time.Hour); err != nil {
		t.Fatalf("runSeedDemo: %v", err)
	}
	if _, err := os.Stat(cfg.AuthDBPath); err != nil {
		t.Fatalf("expected auth db at %s: %v", cfg.AuthDBPath, err)
	}
	if _, err := os.Stat(cfg.DuckLakeCatalogPath); err != nil {
		t.Fatalf("expected catalog at %s: %v", cfg.DuckLakeCatalogPath, err)
	}
}

func loginDemoCookie(t *testing.T, baseURL, password string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"password": password})
	resp, err := http.Post(baseURL+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST login: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("login status %d: %s", resp.StatusCode, string(raw))
	}
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			return c
		}
	}
	t.Fatal("expected session cookie from login")
	return nil
}

func listDemoDashboards(t *testing.T, baseURL string, cookie *http.Cookie) []map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/v1/dashboards", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET dashboards: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("dashboards status %d: %s", resp.StatusCode, string(raw))
	}
	var payload struct {
		Dashboards []map[string]any `json:"dashboards"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode dashboards: %v", err)
	}
	return payload.Dashboards
}

func queryDemoOrdersStat(t *testing.T, baseURL string, cookie *http.Cookie) {
	t.Helper()
	payload := `{
		"signal": "metrics",
		"name": "ecommerce.orders.completed",
		"metric_type": "sum",
		"aggregation_temporality": "DELTA",
		"unit": "1",
		"operation": "delta_total",
		"range": "1h",
		"shape": "single"
	}`
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/query", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST query: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("query status %d: %s", resp.StatusCode, string(raw))
	}
	var result struct {
		Value *float64 `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode query result: %v", err)
	}
	if result.Value == nil || *result.Value <= 0 {
		t.Fatalf("expected positive demo orders value, got %+v", result.Value)
	}
}
