package config

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadFromEnvDefaults(t *testing.T) {
	t.Setenv("DUCKPARQ_HTTP_ADDR", "")
	t.Setenv("PORT", "")
	t.Setenv("DUCKPARQ_DB_PATH", "")
	t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "")
	t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "")
	t.Setenv("DUCKPARQ_DUCKDB_EXTENSION_DIR", "")
	t.Setenv("DUCKPARQ_DUCKDB_READ_CONCURRENCY", "")
	t.Setenv("DUCKPARQ_AUTH_DB_PATH", "")
	t.Setenv("DUCKPARQ_ADMIN_PASSWORD", "")
	t.Setenv("DUCKPARQ_DEMO_MODE", "")
	t.Setenv("DUCKPARQ_INGEST_AUTH_REQUIRED", "")
	t.Setenv("DUCKPARQ_S3_ENDPOINT", "")
	t.Setenv("AWS_ENDPOINT_URL_S3", "")
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("ENDPOINT", "")
	t.Setenv("DUCKPARQ_S3_BUCKET", "")
	t.Setenv("AWS_S3_BUCKET", "")
	t.Setenv("BUCKET_NAME", "")
	t.Setenv("BUCKET", "")
	t.Setenv("DUCKPARQ_S3_REGION", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("REGION", "")
	t.Setenv("DUCKPARQ_CORS_ALLOWED_ORIGINS", "")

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
	if cfg.DuckDBReadConcurrency != 2 {
		t.Fatalf("expected 2 DuckDB read connections, got %d", cfg.DuckDBReadConcurrency)
	}
	if cfg.AdminPassword != "" {
		t.Fatalf("expected empty AdminPassword, got %q", cfg.AdminPassword)
	}
	if cfg.DemoMode {
		t.Fatal("expected DemoMode to default to false")
	}
	if !reflect.DeepEqual(cfg.CORSAllowedOrigins, []string{"*"}) {
		t.Fatalf("expected default CORSAllowedOrigins [*], got %v", cfg.CORSAllowedOrigins)
	}
	if cfg.S3.Region != "auto" {
		t.Fatalf("expected default region auto, got %q", cfg.S3.Region)
	}
}

func TestLoadFromEnvDuckLakePaths(t *testing.T) {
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

	t.Run("explicit ducklake catalog, data path, extension dir", func(t *testing.T) {
		t.Setenv("DUCKPARQ_DUCKLAKE_CATALOG_PATH", "/var/lib/duckparq/meta.ducklake")
		t.Setenv("DUCKPARQ_DUCKLAKE_DATA_PATH", "/mnt/parquet")
		t.Setenv("DUCKPARQ_DUCKDB_EXTENSION_DIR", "/app/extensions")
		t.Setenv("DUCKPARQ_DUCKDB_READ_CONCURRENCY", "4")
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
		if cfg.DuckDBReadConcurrency != 4 {
			t.Fatalf("DuckDBReadConcurrency = %d, want 4", cfg.DuckDBReadConcurrency)
		}
	})
}

func TestLoadFromEnvCORS(t *testing.T) {
	t.Setenv("DUCKPARQ_CORS_ALLOWED_ORIGINS", " https://app.example.com/ , http://localhost:5173, https://app.example.com ")

	cfg := LoadFromEnv()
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
		cfg := LoadFromEnv()
		if cfg.AdminPassword != "  my-secret!  " {
			t.Fatalf("expected exact AdminPassword preserved, got %q", cfg.AdminPassword)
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

func TestLoadFromEnvFlyTigrisFallback(t *testing.T) {
	t.Run("fly storage create secrets populate S3 config", func(t *testing.T) {
		t.Setenv("DUCKPARQ_S3_ENDPOINT", "")
		t.Setenv("AWS_ENDPOINT_URL", "")
		t.Setenv("ENDPOINT", "")
		t.Setenv("DUCKPARQ_S3_BUCKET", "")
		t.Setenv("AWS_S3_BUCKET", "")
		t.Setenv("BUCKET", "")
		t.Setenv("DUCKPARQ_S3_REGION", "")
		t.Setenv("DUCKPARQ_S3_ACCESS_KEY_ID", "")
		t.Setenv("DUCKPARQ_S3_SECRET_ACCESS_KEY", "")

		t.Setenv("AWS_ENDPOINT_URL_S3", "https://fly.storage.tigris.dev")
		t.Setenv("BUCKET_NAME", "my-tigris-bucket")
		t.Setenv("AWS_REGION", "auto")
		t.Setenv("AWS_ACCESS_KEY_ID", "tid_fly")
		t.Setenv("AWS_SECRET_ACCESS_KEY", "tsec_fly")

		cfg := LoadFromEnv()
		if cfg.S3.Endpoint != "https://fly.storage.tigris.dev" {
			t.Fatalf("unexpected endpoint: %q", cfg.S3.Endpoint)
		}
		if cfg.S3.Bucket != "my-tigris-bucket" {
			t.Fatalf("unexpected bucket: %q", cfg.S3.Bucket)
		}
		if cfg.S3.Region != "auto" {
			t.Fatalf("unexpected region: %q", cfg.S3.Region)
		}
		if cfg.S3.AccessKeyID != "tid_fly" || cfg.S3.SecretAccessKey != "tsec_fly" {
			t.Fatalf("unexpected credentials: %+v", cfg.S3)
		}
	})

	t.Run("endpoint and bucket precedence order", func(t *testing.T) {
		t.Setenv("ENDPOINT", "https://endpoint-fallback.example")
		t.Setenv("AWS_ENDPOINT_URL", "https://aws-endpoint.example")
		t.Setenv("AWS_ENDPOINT_URL_S3", "https://fly.storage.tigris.dev")
		t.Setenv("DUCKPARQ_S3_ENDPOINT", "")

		t.Setenv("BUCKET", "bucket-fallback")
		t.Setenv("BUCKET_NAME", "tigris-bucket-name")
		t.Setenv("AWS_S3_BUCKET", "aws-s3-bucket")
		t.Setenv("DUCKPARQ_S3_BUCKET", "")

		cfg := LoadFromEnv()
		if cfg.S3.Endpoint != "https://fly.storage.tigris.dev" {
			t.Fatalf("expected AWS_ENDPOINT_URL_S3 to precede AWS_ENDPOINT_URL/ENDPOINT, got %q", cfg.S3.Endpoint)
		}
		if cfg.S3.Bucket != "aws-s3-bucket" {
			t.Fatalf("expected AWS_S3_BUCKET to precede BUCKET_NAME/BUCKET, got %q", cfg.S3.Bucket)
		}

		t.Setenv("AWS_S3_BUCKET", "")
		cfg = LoadFromEnv()
		if cfg.S3.Bucket != "tigris-bucket-name" {
			t.Fatalf("expected BUCKET_NAME to precede BUCKET, got %q", cfg.S3.Bucket)
		}

		t.Setenv("DUCKPARQ_S3_ENDPOINT", "https://explicit-duckparq.example")
		t.Setenv("DUCKPARQ_S3_BUCKET", "explicit-duckparq-bucket")
		cfg = LoadFromEnv()
		if cfg.S3.Endpoint != "https://explicit-duckparq.example" {
			t.Fatalf("expected DUCKPARQ_S3_ENDPOINT to take highest precedence, got %q", cfg.S3.Endpoint)
		}
		if cfg.S3.Bucket != "explicit-duckparq-bucket" {
			t.Fatalf("expected DUCKPARQ_S3_BUCKET to take highest precedence, got %q", cfg.S3.Bucket)
		}
	})
}

func TestLoadFromEnvDemoMode(t *testing.T) {
	t.Setenv("DUCKPARQ_DEMO_MODE", "true")
	cfg := LoadFromEnv()
	if !cfg.DemoMode {
		t.Fatal("expected DemoMode=true when DUCKPARQ_DEMO_MODE=true")
	}
}
