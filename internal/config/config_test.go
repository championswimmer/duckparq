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
	t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "")
	t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "")
	t.Setenv("DUCKPARQ_DUCKDB_EXTENSION_DIR", "")
	t.Setenv("DUCKPARQ_AUTH_DB_PATH", "")
	t.Setenv("DUCKPARQ_ADMIN_PASSWORD", "")
	t.Setenv("DUCKPARQ_SESSION_TTL", "")
	t.Setenv("DUCKPARQ_INGEST_TOKEN", "")
	t.Setenv("DUCKPARQ_INGEST_API_KEYS", "")
	t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "")
	t.Setenv("DUCKPARQ_FLUSH_INTERVAL", "")
	t.Setenv("DUCKPARQ_S3_BUCKET", "")
	t.Setenv("AWS_S3_BUCKET", "")
	t.Setenv("BUCKET", "")
	t.Setenv("DUCKPARQ_BUFFER_MAX_RECORDS", "")
	t.Setenv("DUCKPARQ_CORS_ALLOWED_ORIGINS", "")
	t.Setenv("DUCKPARQ_RETENTION", "")

	cfg := LoadFromEnv()
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("expected :8080, got %q", cfg.HTTPAddr)
	}
	if cfg.AuthDBPath != filepath.Join("data", "duckparq_auth.db") {
		t.Fatalf("expected default AuthDBPath %q, got %q", filepath.Join("data", "duckparq_auth.db"), cfg.AuthDBPath)
	}
	if cfg.DuckLakeCatalogPath != filepath.Join("data", "catalog.ducklake") {
		t.Fatalf("expected default DuckLakeCatalogPath %q, got %q", filepath.Join("data", "catalog.ducklake"), cfg.DuckLakeCatalogPath)
	}
	if cfg.DuckLakeDataPath != filepath.Join("data", "ducklake_data") {
		t.Fatalf("expected default DuckLakeDataPath %q, got %q", filepath.Join("data", "ducklake_data"), cfg.DuckLakeDataPath)
	}
	if cfg.DuckDBExtensionDir != "" {
		t.Fatalf("expected empty DuckDBExtensionDir, got %q", cfg.DuckDBExtensionDir)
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
	if cfg.FlushInterval != time.Minute {
		t.Fatalf("expected 1m flush interval, got %v", cfg.FlushInterval)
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
	if cfg.Retention != 720*time.Hour {
		t.Fatalf("expected 720h retention, got %v", cfg.Retention)
	}
	if cfg.S3.Region != "auto" {
		t.Fatalf("expected default region auto, got %q", cfg.S3.Region)
	}
}

func TestLoadFromEnvRetention(t *testing.T) {
	t.Run("custom positive duration", func(t *testing.T) {
		t.Setenv("DUCKPARQ_RETENTION", "168h")
		cfg := LoadFromEnv()
		if cfg.Retention != 168*time.Hour {
			t.Fatalf("Retention = %v, want 168h", cfg.Retention)
		}
	})

	t.Run("zero disables retention pruning", func(t *testing.T) {
		for _, raw := range []string{"0", "0s", "0h"} {
			t.Setenv("DUCKPARQ_RETENTION", raw)
			cfg := LoadFromEnv()
			if cfg.Retention != 0 {
				t.Fatalf("Retention(%q) = %v, want 0", raw, cfg.Retention)
			}
		}
	})

	t.Run("negative or invalid falls back to 720h", func(t *testing.T) {
		for _, raw := range []string{"-1h", "not-a-duration"} {
			t.Setenv("DUCKPARQ_RETENTION", raw)
			cfg := LoadFromEnv()
			if cfg.Retention != 720*time.Hour {
				t.Fatalf("Retention(%q) = %v, want 720h", raw, cfg.Retention)
			}
		}
	})
}

func TestLoadFromEnvDuckLakePathsAndFlushInterval(t *testing.T) {
	t.Run("derived from custom DUCKPARQ_DB_PATH", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DB_PATH", "/app/data/duckparq.duckdb")
		t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "")
		t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "")
		cfg := LoadFromEnv()
		if cfg.DuckLakeCatalogPath != "/app/data/catalog.ducklake" {
			t.Fatalf("DuckLakeCatalogPath = %q, want /app/data/catalog.ducklake", cfg.DuckLakeCatalogPath)
		}
		if cfg.DuckLakeDataPath != "/app/data/ducklake_data" {
			t.Fatalf("DuckLakeDataPath = %q, want /app/data/ducklake_data", cfg.DuckLakeDataPath)
		}
	})

	t.Run("derived from :memory:", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DB_PATH", ":memory:")
		t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "")
		t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "")
		cfg := LoadFromEnv()
		if cfg.DuckLakeCatalogPath != ":memory:" {
			t.Fatalf("DuckLakeCatalogPath = %q, want :memory:", cfg.DuckLakeCatalogPath)
		}
		if cfg.DuckLakeDataPath != "" {
			t.Fatalf("DuckLakeDataPath = %q, want empty", cfg.DuckLakeDataPath)
		}
	})

	t.Run("explicit ducklake catalog, data path, extension dir, flush interval", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "/var/lib/duckparq/meta.ducklake")
		t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "/mnt/parquet")
		t.Setenv("DUCKPARQ_DUCKDB_EXTENSION_DIR", "/app/extensions")
		t.Setenv("DUCKPARQ_FLUSH_INTERVAL", "5s")
		cfg := LoadFromEnv()
		if cfg.DuckLakeCatalogPath != "/var/lib/duckparq/meta.ducklake" {
			t.Fatalf("DuckLakeCatalogPath = %q", cfg.DuckLakeCatalogPath)
		}
		if cfg.DuckLakeDataPath != "/mnt/parquet" {
			t.Fatalf("DuckLakeDataPath = %q", cfg.DuckLakeDataPath)
		}
		if cfg.DuckDBExtensionDir != "/app/extensions" {
			t.Fatalf("DuckDBExtensionDir = %q", cfg.DuckDBExtensionDir)
		}
		if cfg.FlushInterval != 5*time.Second {
			t.Fatalf("FlushInterval = %v, want 5s", cfg.FlushInterval)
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

		cfg := LoadFromEnv()
		if len(cfg.IngestAPIKeys) != 1 || cfg.IngestAPIKeys[0] != "tok-single" {
			t.Fatalf("expected [tok-single], got %v", cfg.IngestAPIKeys)
		}
	})

	t.Run("DUCKPARQ_INGEST_API_KEYS trimmed and deduplicated", func(t *testing.T) {
		t.Setenv("DUCKPARQ_INGEST_TOKEN", "")
		t.Setenv("DUCKPARQ_INGEST_API_KEYS", " key-a, , key-b , key-a, \t,key-c ")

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
	})

	t.Run("combined DUCKPARQ_INGEST_TOKEN and DUCKPARQ_INGEST_API_KEYS", func(t *testing.T) {
		t.Setenv("DUCKPARQ_INGEST_TOKEN", "shared-tok")
		t.Setenv("DUCKPARQ_INGEST_API_KEYS", "extra-1, shared-tok, extra-2")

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

func TestLoadFromEnvAgentAuthConfig(t *testing.T) {
	t.Setenv("DUCKPARQ_INGEST_TOKEN", "ingest-only")
	t.Setenv("DUCKPARQ_INGEST_API_KEYS", "")
	t.Setenv("DUCKPARQ_AGENT_TOKEN", "  agent-tok  ")
	t.Setenv("DUCKPARQ_AGENT_API_KEYS", " k1, ,k2 , agent-tok, k1")

	cfg := LoadFromEnv()
	want := []string{"agent-tok", "k1", "k2"}
	if len(cfg.AgentAPIKeys) != len(want) {
		t.Fatalf("AgentAPIKeys = %v, want %v", cfg.AgentAPIKeys, want)
	}
	for i := range want {
		if cfg.AgentAPIKeys[i] != want[i] {
			t.Fatalf("AgentAPIKeys = %v, want %v", cfg.AgentAPIKeys, want)
		}
	}
	if len(cfg.IngestAPIKeys) != 1 || cfg.IngestAPIKeys[0] != "ingest-only" {
		t.Fatalf("IngestAPIKeys = %v", cfg.IngestAPIKeys)
	}

	t.Setenv("DUCKPARQ_AGENT_TOKEN", "")
	t.Setenv("DUCKPARQ_AGENT_API_KEYS", "")
	if cfg := LoadFromEnv(); len(cfg.AgentAPIKeys) != 0 {
		t.Fatalf("expected no agent keys, got %v", cfg.AgentAPIKeys)
	}
}
