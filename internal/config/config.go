package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for the duckparq server, ingest buffer,
// embedded DuckLake storage, authentication store, and S3-compatible object storage.
type Config struct {
	HTTPAddr            string
	StaticDir           string
	DuckDBPath          string
	DuckLakeCatalogPath string
	DuckLakeDataPath    string
	DuckDBExtensionDir  string
	AuthDBPath          string
	AdminPassword       string
	SessionTTL          time.Duration
	IngestAPIKeys       []string
	AgentAPIKeys        []string
	FlushInterval       time.Duration
	FlushMaxBatch       int
	BufferMaxRecords    int
	CORSAllowedOrigins  []string
	Retention           time.Duration
	S3                  S3Config
}

// S3Config configures an S3-compatible object store (Tigris, R2, S3, or MinIO).
type S3Config struct {
	Endpoint        string
	Bucket          string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	Prefix          string
	ForcePathStyle  bool
}

// LoadFromEnv constructs Config from environment variables with sensible defaults.
// For S3 settings, it checks DUCKPARQ_S3_* first, then falls back to AWS_* and
// Railway Storage Bucket variables (ENDPOINT, BUCKET, ACCESS_KEY_ID, etc.).
func LoadFromEnv() Config {
	httpAddr := firstEnv("DUCKPARQ_HTTP_ADDR")
	if httpAddr == "" {
		if port := firstEnv("PORT"); port != "" {
			httpAddr = ":" + strings.TrimPrefix(port, ":")
		} else {
			httpAddr = ":8080"
		}
	}

	duckDBPath := firstEnvDefault("./data/duckparq.duckdb", "DUCKPARQ_DB_PATH")
	authDBPath := firstEnv("DUCKPARQ_AUTH_DB_PATH")
	if authDBPath == "" {
		if duckDBPath == ":memory:" {
			authDBPath = ":memory:"
		} else {
			authDBPath = filepath.Join(filepath.Dir(duckDBPath), "duckparq_auth.db")
		}
	}

	catalogPath := firstEnv("DUCKPARQ_DUCKLAKE_CATALOG_PATH")
	if catalogPath == "" {
		if duckDBPath == ":memory:" {
			catalogPath = ":memory:"
		} else {
			catalogPath = filepath.Join(filepath.Dir(duckDBPath), "catalog.ducklake")
		}
	}

	dataPath := firstEnv("DUCKPARQ_DUCKLAKE_DATA_PATH")
	if dataPath == "" && catalogPath != ":memory:" {
		dataPath = filepath.Join(filepath.Dir(catalogPath), "ducklake_data")
	}

	adminPassword := os.Getenv("DUCKPARQ_ADMIN_PASSWORD")
	if strings.TrimSpace(adminPassword) == "" {
		adminPassword = ""
	}

	return Config{
		HTTPAddr:            httpAddr,
		StaticDir:           firstEnvDefault("./web/dist", "DUCKPARQ_STATIC_DIR"),
		DuckDBPath:          duckDBPath,
		DuckLakeCatalogPath: catalogPath,
		DuckLakeDataPath:    dataPath,
		DuckDBExtensionDir:  firstEnv("DUCKPARQ_DUCKDB_EXTENSION_DIR"),
		AuthDBPath:          authDBPath,
		AdminPassword:       adminPassword,
		SessionTTL:          envDuration("DUCKPARQ_SESSION_TTL", 7*24*time.Hour),
		IngestAPIKeys:       loadAPIKeys("DUCKPARQ_INGEST_TOKEN", "DUCKPARQ_INGEST_API_KEYS"),
		AgentAPIKeys:        loadAPIKeys("DUCKPARQ_AGENT_TOKEN", "DUCKPARQ_AGENT_API_KEYS"),
		FlushInterval:       envDuration("DUCKPARQ_FLUSH_INTERVAL", time.Minute),
		FlushMaxBatch:       envInt("DUCKPARQ_FLUSH_MAX_BATCH", 5000),
		BufferMaxRecords:    envInt("DUCKPARQ_BUFFER_MAX_RECORDS", 100000),
		CORSAllowedOrigins:  loadCORSAllowedOrigins(),
		Retention:           envNonNegativeDuration("DUCKPARQ_RETENTION", 720*time.Hour),
		S3: S3Config{
			Endpoint:        firstEnv("DUCKPARQ_S3_ENDPOINT", "AWS_ENDPOINT_URL", "ENDPOINT"),
			Bucket:          firstEnv("DUCKPARQ_S3_BUCKET", "AWS_S3_BUCKET", "BUCKET"),
			Region:          firstEnvDefault("auto", "DUCKPARQ_S3_REGION", "AWS_REGION", "AWS_DEFAULT_REGION", "REGION"),
			AccessKeyID:     firstEnv("DUCKPARQ_S3_ACCESS_KEY_ID", "AWS_ACCESS_KEY_ID", "ACCESS_KEY_ID"),
			SecretAccessKey: firstEnv("DUCKPARQ_S3_SECRET_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "SECRET_ACCESS_KEY"),
			Prefix:          firstEnvDefault("telemetry", "DUCKPARQ_S3_PREFIX"),
			ForcePathStyle:  envBool("DUCKPARQ_S3_FORCE_PATH_STYLE", false),
		},
	}
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func firstEnvDefault(def string, keys ...string) string {
	if v := firstEnv(keys...); v != "" {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return def
}

func envNonNegativeDuration(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			return d
		}
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

// loadAPIKeys reads a single token env var plus a comma-separated list env var,
// trimming blanks and dropping duplicates while preserving order.
func loadAPIKeys(singleEnv, listEnv string) []string {
	var keys []string
	seen := make(map[string]struct{})
	addKey := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		if _, exists := seen[trimmed]; exists {
			return
		}
		seen[trimmed] = struct{}{}
		keys = append(keys, trimmed)
	}

	if token := os.Getenv(singleEnv); token != "" {
		addKey(token)
	}
	if multi := os.Getenv(listEnv); multi != "" {
		for _, part := range strings.Split(multi, ",") {
			addKey(part)
		}
	}
	return keys
}

func loadCORSAllowedOrigins() []string {
	raw := strings.TrimSpace(os.Getenv("DUCKPARQ_CORS_ALLOWED_ORIGINS"))
	if raw == "" {
		return []string{"*"}
	}
	var origins []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimRight(strings.TrimSpace(part), "/")
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		origins = append(origins, trimmed)
	}
	if len(origins) == 0 {
		return []string{"*"}
	}
	return origins
}
