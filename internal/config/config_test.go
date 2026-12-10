package config

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	t.Setenv("DUCKPARQ_HTTP_ADDR", "")
	t.Setenv("PORT", "")
	t.Setenv("DUCKPARQ_DB_PATH", "")
	t.Setenv("DUCKPARQ_AUTH_DB_PATH", "")
	t.Setenv("DUCKPARQ_ADMIN_PASSWORD", "")
	t.Setenv("DUCKPARQ_SESSION_TTL", "")
	t.Setenv("DUCKPARQ_INGEST_TOKEN", "")
	t.Setenv("DUCKPARQ_INGEST_API_KEYS", "")
	t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "")
	t.Setenv("DUCKPARQ_S3_BUCKET", "")
	t.Setenv("AWS_S3_BUCKET", "")
	t.Setenv("BUCKET", "")
	t.Setenv("DUCKPARQ_BUFFER_MAX_RECORDS", "")
	t.Setenv("DUCKPARQ_CORS_ALLOWED_ORIGINS", "")
	t.Setenv("DUCKPARQ_PARQUET_FLUSH_INTERVAL", "")
	t.Setenv("DUCKPARQ_PARQUET_EXPORT_GRACE", "")
	t.Setenv("DUCKPARQ_PARQUET_COMPACTION_ENABLED", "")
	t.Setenv("DUCKPARQ_HOT_RETENTION", "")

	cfg := LoadFromEnv()
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("expected :8080, got %q", cfg.HTTPAddr)
	}
	if cfg.AuthDBPath != filepath.Join("data", "duckparq_auth.db") {
		t.Fatalf("expected default AuthDBPath %q, got %q", filepath.Join("data", "duckparq_auth.db"), cfg.AuthDBPath)
	}
	if cfg.AdminPassword != "" {
		t.Fatalf("expected empty AdminPassword, got %q", cfg.AdminPassword)
	}
	if cfg.SessionTTL != 7*24*time.Hour {
		t.Fatalf("expected 168h session TTL, got %v", cfg.SessionTTL)
	}
	if len(cfg.IngestAPIKeys) != 0 {
		t.Fatalf("expected empty IngestAPIKeys, got %v", cfg.IngestAPIKeys)
	}
	if cfg.IngestAuthRequired {
		t.Fatalf("expected IngestAuthRequired false by default")
	}
	if cfg.FlushInterval != 5*time.Second {
		t.Fatalf("expected 5s flush interval, got %v", cfg.FlushInterval)
	}
	if cfg.FlushMaxBatch != 5000 {
		t.Fatalf("expected 5000 max batch, got %d", cfg.FlushMaxBatch)
	}
	if cfg.BufferMaxRecords != 100000 {
		t.Fatalf("expected 100000 buffer max records, got %d", cfg.BufferMaxRecords)
	}
	if !reflect.DeepEqual(cfg.CORSAllowedOrigins, []string{"*"}) {
		t.Fatalf("expected default CORSAllowedOrigins [*], got %v", cfg.CORSAllowedOrigins)
	}
	if cfg.ParquetFlushInterval != 5*time.Minute {
		t.Fatalf("expected 5m parquet flush interval, got %v", cfg.ParquetFlushInterval)
	}
	if cfg.ParquetExportGrace != 5*time.Minute {
		t.Fatalf("expected 5m parquet export grace, got %v", cfg.ParquetExportGrace)
	}
	if !cfg.ParquetCompactionEnabled {
		t.Fatalf("expected ParquetCompactionEnabled true by default")
	}
	if cfg.HotRetention != 24*time.Hour {
		t.Fatalf("expected 24h hot retention, got %v", cfg.HotRetention)
	}
	if cfg.S3.Region != "auto" {
		t.Fatalf("expected default region auto, got %q", cfg.S3.Region)
	}
}

func TestLoadFromEnvHotRetention(t *testing.T) {
	t.Run("custom positive duration", func(t *testing.T) {
		t.Setenv("DUCKPARQ_HOT_RETENTION", "1h30m")
		cfg := LoadFromEnv()
		if cfg.HotRetention != 90*time.Minute {
			t.Fatalf("HotRetention = %v, want 1h30m", cfg.HotRetention)
		}
	})

	t.Run("zero allows immediate prune", func(t *testing.T) {
		for _, raw := range []string{"0", "0s", "0h"} {
			t.Setenv("DUCKPARQ_HOT_RETENTION", raw)
			cfg := LoadFromEnv()
			if cfg.HotRetention != 0 {
				t.Fatalf("HotRetention(%q) = %v, want 0", raw, cfg.HotRetention)
			}
		}
	})

	t.Run("negative or invalid falls back to 24h", func(t *testing.T) {
		for _, raw := range []string{"-1h", "not-a-duration"} {
			t.Setenv("DUCKPARQ_HOT_RETENTION", raw)
			cfg := LoadFromEnv()
			if cfg.HotRetention != 24*time.Hour {
				t.Fatalf("HotRetention(%q) = %v, want 24h", raw, cfg.HotRetention)
			}
		}
	})
}

func TestLoadFromEnvParquetExportAndCompaction(t *testing.T) {
	t.Run("custom positive grace", func(t *testing.T) {
		t.Setenv("DUCKPARQ_PARQUET_EXPORT_GRACE", "10m")
		cfg := LoadFromEnv()
		if cfg.ParquetExportGrace != 10*time.Minute {
			t.Fatalf("ParquetExportGrace = %v, want 10m", cfg.ParquetExportGrace)
		}
	})

	t.Run("zero grace allowed", func(t *testing.T) {
		for _, raw := range []string{"0", "0s"} {
			t.Setenv("DUCKPARQ_PARQUET_EXPORT_GRACE", raw)
			cfg := LoadFromEnv()
			if cfg.ParquetExportGrace != 0 {
				t.Fatalf("ParquetExportGrace(%q) = %v, want 0", raw, cfg.ParquetExportGrace)
			}
		}
	})

	t.Run("negative or invalid grace falls back to 5m", func(t *testing.T) {
		for _, raw := range []string{"-5m", "bad"} {
			t.Setenv("DUCKPARQ_PARQUET_EXPORT_GRACE", raw)
			cfg := LoadFromEnv()
			if cfg.ParquetExportGrace != 5*time.Minute {
				t.Fatalf("ParquetExportGrace(%q) = %v, want 5m", raw, cfg.ParquetExportGrace)
			}
		}
	})

	t.Run("compaction can be disabled", func(t *testing.T) {
		t.Setenv("DUCKPARQ_PARQUET_COMPACTION_ENABLED", "false")
		cfg := LoadFromEnv()
		if cfg.ParquetCompactionEnabled {
			t.Fatalf("expected ParquetCompactionEnabled=false")
		}
	})
}

func TestLoadFromEnvBufferAndCORS(t *testing.T) {
	t.Setenv("DUCKPARQ_BUFFER_MAX_RECORDS", "25000")
	t.Setenv("DUCKPARQ_CORS_ALLOWED_ORIGINS", " https://app.example.com/ , http://localhost:5173, https://app.example.com ")

	cfg := LoadFromEnv()
	if cfg.BufferMaxRecords != 25000 {
		t.Fatalf("BufferMaxRecords = %d, want 25000", cfg.BufferMaxRecords)
	}
	wantOrigins := []string{"https://app.example.com", "http://localhost:5173"}
	if !reflect.DeepEqual(cfg.CORSAllowedOrigins, wantOrigins) {
		t.Fatalf("CORSAllowedOrigins = %v, want %v", cfg.CORSAllowedOrigins, wantOrigins)
	}
}

func TestLoadFromEnvAuthConfig(t *testing.T) {
	t.Run("derived from custom DUCKPARQ_DB_PATH", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DB_PATH", "/app/data/duckparq.duckdb")
		t.Setenv("DUCKPARQ_AUTH_DB_PATH", "")
		cfg := LoadFromEnv()
		if cfg.AuthDBPath != "/app/data/duckparq_auth.db" {
			t.Fatalf("expected /app/data/duckparq_auth.db, got %q", cfg.AuthDBPath)
		}
	})

	t.Run("derived from :memory:", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DB_PATH", ":memory:")
		t.Setenv("DUCKPARQ_AUTH_DB_PATH", "")
		cfg := LoadFromEnv()
		if cfg.AuthDBPath != ":memory:" {
			t.Fatalf("expected :memory:, got %q", cfg.AuthDBPath)
		}
	})

	t.Run("explicit DUCKPARQ_AUTH_DB_PATH", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DB_PATH", "/app/data/duckparq.duckdb")
		t.Setenv("DUCKPARQ_AUTH_DB_PATH", "/var/lib/duckparq/auth.db")
		cfg := LoadFromEnv()
		if cfg.AuthDBPath != "/var/lib/duckparq/auth.db" {
			t.Fatalf("expected /var/lib/duckparq/auth.db, got %q", cfg.AuthDBPath)
		}
	})

	t.Run("admin password preserves exact non-whitespace string", func(t *testing.T) {
		t.Setenv("DUCKPARQ_ADMIN_PASSWORD", "  my-secret!  ")
		t.Setenv("DUCKPARQ_SESSION_TTL", "24h")
		cfg := LoadFromEnv()
		if cfg.AdminPassword != "  my-secret!  " {
			t.Fatalf("expected exact AdminPassword preserved, got %q", cfg.AdminPassword)
		}
		if cfg.SessionTTL != 24*time.Hour {
			t.Fatalf("expected 24h session TTL, got %v", cfg.SessionTTL)
		}
	})

	t.Run("whitespace-only admin password treated as empty", func(t *testing.T) {
		t.Setenv("DUCKPARQ_ADMIN_PASSWORD", "   \t\n  ")
		cfg := LoadFromEnv()
		if cfg.AdminPassword != "" {
			t.Fatalf("expected empty AdminPassword for whitespace-only value, got %q", cfg.AdminPassword)
		}
	})
}

func TestLoadFromEnvIngestAuthConfig(t *testing.T) {
	t.Run("DUCKPARQ_INGEST_TOKEN alone", func(t *testing.T) {
		t.Setenv("DUCKPARQ_INGEST_TOKEN", "  tok-single  ")
		t.Setenv("DUCKPARQ_INGEST_API_KEYS", "")
		t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "")

		cfg := LoadFromEnv()
		if len(cfg.IngestAPIKeys) != 1 || cfg.IngestAPIKeys[0] != "tok-single" {
			t.Fatalf("expected [tok-single], got %v", cfg.IngestAPIKeys)
		}
		if cfg.IngestAuthRequired {
			t.Fatalf("expected IngestAuthRequired=false")
		}
	})

	t.Run("DUCKPARQ_INGEST_API_KEYS trimmed and deduplicated", func(t *testing.T) {
		t.Setenv("DUCKPARQ_INGEST_TOKEN", "")
		t.Setenv("DUCKPARQ_INGEST_API_KEYS", " key-a, , key-b , key-a, \t,key-c ")
		t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "true")

		cfg := LoadFromEnv()
		want := []string{"key-a", "key-b", "key-c"}
		if len(cfg.IngestAPIKeys) != len(want) {
			t.Fatalf("expected %v, got %v", want, cfg.IngestAPIKeys)
		}
		for i := range want {
			if cfg.IngestAPIKeys[i] != want[i] {
				t.Fatalf("expected[%d]=%q, got %q (all=%v)", i, want[i], cfg.IngestAPIKeys[i], cfg.IngestAPIKeys)
			}
		}
		if !cfg.IngestAuthRequired {
			t.Fatalf("expected IngestAuthRequired=true")
		}
	})

	t.Run("combined DUCKPARQ_INGEST_TOKEN and DUCKPARQ_INGEST_API_KEYS", func(t *testing.T) {
		t.Setenv("DUCKPARQ_INGEST_TOKEN", "shared-tok")
		t.Setenv("DUCKPARQ_INGEST_API_KEYS", "extra-1, shared-tok, extra-2")
		t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "false")

		cfg := LoadFromEnv()
		want := []string{"shared-tok", "extra-1", "extra-2"}
		if len(cfg.IngestAPIKeys) != len(want) {
			t.Fatalf("expected %v, got %v", want, cfg.IngestAPIKeys)
		}
		for i := range want {
			if cfg.IngestAPIKeys[i] != want[i] {
				t.Fatalf("expected[%d]=%q, got %q (all=%v)", i, want[i], cfg.IngestAPIKeys[i], cfg.IngestAPIKeys)
			}
		}
		if cfg.IngestAuthRequired {
			t.Fatalf("expected IngestAuthRequired=false")
		}
	})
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
