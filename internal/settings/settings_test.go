package settings

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestNewStoreSeedsDefaults(t *testing.T) {
	db := openDB(t)
	s, err := NewStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Get(); got != Defaults() {
		t.Fatalf("Get() = %+v, want defaults", got)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_settings`).Scan(&n); err != nil || n != len(Keys()) {
		t.Fatalf("seeded rows = %d (%v), want %d", n, err, len(Keys()))
	}
}

func TestLegacyEnvSeedsOnlyOnce(t *testing.T) {
	db := openDB(t)
	t.Setenv("DUCKPARQ_RETENTION", "168h")
	t.Setenv("DUCKPARQ_FLUSH_MAX_BATCH", "not-a-number")
	s, err := NewStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get().Retention != 168*time.Hour || s.Get().FlushMaxBatch != Defaults().FlushMaxBatch {
		t.Fatalf("legacy seed = %+v", s.Get())
	}
	if _, err := s.Update(context.Background(), map[string]string{"retention": "24h"}); err != nil {
		t.Fatal(err)
	}
	// On restart the stored value wins over the still-set env var.
	s2, err := NewStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get().Retention != 24*time.Hour {
		t.Fatalf("retention after restart = %v, want 24h", s2.Get().Retention)
	}
}

func TestUpdateValidatesAndNotifies(t *testing.T) {
	s, err := NewStore(context.Background(), openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	var notified []Settings
	s.Subscribe(func(next Settings) { notified = append(notified, next) })

	cases := []map[string]string{
		{"flush_interval": "0"},
		{"flush_interval": "500ms"},
		{"retention": "-1h"},
		{"compaction_min_files": "0"},
		{"flush_max_batch": "200000"}, // exceeds buffer_max_records
		{"duckdb_threads": "4", "duckdb_memory_limit": "268435456"},
		{"duckdb_memory_limit": "0"},
		{"duckdb_threads": "0"},
		{"duckdb_max_temp_directory_size": "-1"},
	}
	for _, values := range cases {
		var verr *ValidationError
		if _, err := s.Update(context.Background(), values); !errors.As(err, &verr) {
			t.Fatalf("Update(%v) err = %v, want ValidationError", values, err)
		}
	}
	if _, err := s.Update(context.Background(), map[string]string{"bogus": "1"}); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key err = %v", err)
	}
	if len(notified) != 0 {
		t.Fatal("rejected updates must not notify")
	}

	got, err := s.Update(context.Background(), map[string]string{
		"flush_interval":                 "30s",
		"retention":                      "0",
		"compaction_interval":            "90m",
		"session_ttl":                    "24h",
		"duckdb_memory_limit":            "805306368",
		"duckdb_threads":                 "3",
		"duckdb_max_temp_directory_size": "3221225472",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.FlushInterval != 30*time.Second || got.Retention != 0 || got.CompactionInterval != 90*time.Minute || got.SessionTTL != 24*time.Hour {
		t.Fatalf("Update result = %+v", got)
	}
	if got.DuckDBMemoryLimit != 768<<20 || got.DuckDBThreads != 3 || got.DuckDBMaxTempSize != 3<<30 {
		t.Fatalf("DuckDB resource update = %+v", got)
	}
	if len(notified) != 1 || notified[0] != got || s.Get() != got {
		t.Fatalf("subscribers/current not updated: %+v", notified)
	}
	if m := got.Map(); m["compaction_interval"] != "90m" || m["retention"] != "0" || m["duckdb_threads"] != "3" {
		t.Fatalf("Map() = %v", m)
	}
}

func TestStaleSeededDefaultsAreUpgraded(t *testing.T) {
	db := openDB(t)
	if _, err := NewStore(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	// Simulate a database seeded by an older release.
	for key, value := range map[string]string{
		"compaction_max_file_size": "4096",
		"compaction_interval":      "6h",
		"compaction_max_files":     "32", // an admin choice: must survive
	} {
		if _, err := db.Exec(`UPDATE app_settings SET value = ? WHERE key = ?`, value, key); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewStore(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if got.CompactionMaxFileSize != Defaults().CompactionMaxFileSize || got.CompactionInterval != Defaults().CompactionInterval {
		t.Fatalf("stale defaults not upgraded: %+v", got)
	}
	if got.CompactionMaxFiles != 32 {
		t.Fatalf("admin-chosen compaction_max_files = %d, want 32", got.CompactionMaxFiles)
	}
	var stored string
	if err := db.QueryRow(`SELECT value FROM app_settings WHERE key = 'compaction_max_file_size'`).Scan(&stored); err != nil || stored != "67108864" {
		t.Fatalf("stored compaction_max_file_size = %q (%v)", stored, err)
	}
}
