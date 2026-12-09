package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	t.Setenv("DUCKPARQ_HTTP_ADDR", "")
	t.Setenv("PORT", "")
	t.Setenv("DUCKPARQ_S3_BUCKET", "")
	t.Setenv("AWS_S3_BUCKET", "")
	t.Setenv("BUCKET", "")

	cfg := LoadFromEnv()
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("expected :8080, got %q", cfg.HTTPAddr)
	}
	if cfg.FlushInterval != 5*time.Second {
		t.Fatalf("expected 5s flush interval, got %v", cfg.FlushInterval)
	}
	if cfg.FlushMaxBatch != 5000 {
		t.Fatalf("expected 5000 max batch, got %d", cfg.FlushMaxBatch)
	}
	if cfg.S3.Region != "auto" {
		t.Fatalf("expected default region auto, got %q", cfg.S3.Region)
	}
}

func TestLoadFromEnvRailwayBucketFallback(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("ENDPOINT", "https://t3.storageapi.dev")
	t.Setenv("BUCKET", "my-railway-bucket")
	t.Setenv("ACCESS_KEY_ID", "tid_123")
	t.Setenv("SECRET_ACCESS_KEY", "tsec_456")
	t.Setenv("REGION", "auto")

	cfg := LoadFromEnv()
	if cfg.HTTPAddr != ":9090" {
		t.Fatalf("expected :9090 from PORT, got %q", cfg.HTTPAddr)
	}
	if cfg.S3.Endpoint != "https://t3.storageapi.dev" {
		t.Fatalf("unexpected endpoint: %q", cfg.S3.Endpoint)
	}
	if cfg.S3.Bucket != "my-railway-bucket" {
		t.Fatalf("unexpected bucket: %q", cfg.S3.Bucket)
	}
	if cfg.S3.AccessKeyID != "tid_123" || cfg.S3.SecretAccessKey != "tsec_456" {
		t.Fatalf("unexpected credentials: %+v", cfg.S3)
	}
}
