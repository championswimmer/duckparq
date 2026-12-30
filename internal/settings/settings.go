// Package settings persists admin-tunable runtime settings (flush cadence,
// buffer limits, retention, compaction, session lifetime) in the shared SQLite
// metadata database. Rows are seeded with built-in defaults on first boot and
// can then be changed from the web UI without restarting the server.
//
// Infrastructure settings (listen address, file paths, S3 credentials, CORS)
// stay in environment variables; see internal/config.
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Settings is the typed view of every admin-tunable runtime setting.
type Settings struct {
	FlushInterval         time.Duration
	FlushMaxBatch         int
	BufferMaxRecords      int
	Retention             time.Duration
	CompactionInterval    time.Duration
	CompactionMinFiles    int
	CompactionMaxFileSize int64
	CompactionMaxFiles    int
	SessionTTL            time.Duration
	DuckDBMemoryLimit     int64
	DuckDBThreads         int
	DuckDBMaxTempSize     int64
	// UI refresh cadence, read by the web app.
	DashboardRefresh  time.Duration // 0 disables dashboard auto-refresh
	LogsFollowRefresh time.Duration
}

// Defaults returns the built-in values used to seed a fresh database.
func Defaults() Settings {
	return Settings{
		FlushInterval:         time.Minute,
		FlushMaxBatch:         5000,
		BufferMaxRecords:      100000,
		Retention:             720 * time.Hour,
		CompactionInterval:    time.Hour,
		CompactionMinFiles:    8,
		CompactionMaxFileSize: 64 << 20,
		CompactionMaxFiles:    64,
		SessionTTL:            7 * 24 * time.Hour,
		DuckDBMemoryLimit:     512 << 20,
		DuckDBThreads:         2,
		DuckDBMaxTempSize:     2 << 30,
		DashboardRefresh:      time.Minute,
		LogsFollowRefresh:     5 * time.Second,
	}
}

type kind int

const (
	kindDuration        kind = iota // must be > 0
	kindDurationZeroOff             // >= 0; 0 disables the feature
	kindInt                         // must be > 0
)

// definition describes one persisted setting.
type definition struct {
	key       string
	legacyEnv string
	kind      kind
	get       func(Settings) string
	set       func(*Settings, string) error
	// staleDefaults are earlier built-in defaults that turned out to be wrong.
	// A stored row still holding one of them was seeded, not chosen, so it is
	// upgraded to the current default on boot.
	staleDefaults []string
}

func durationDef(key, env string, k kind, field func(*Settings) *time.Duration) definition {
	return definition{
		key: key, legacyEnv: env, kind: k,
		get: func(s Settings) string { return formatDuration(*field(&s)) },
		set: func(s *Settings, raw string) error {
			d, err := parseDuration(raw, k == kindDurationZeroOff)
			if err != nil {
				return err
			}
			*field(s) = d
			return nil
		},
	}
}

func withStaleDefaults(def definition, stale ...string) definition {
	def.staleDefaults = stale
	return def
}

func intDef(key, env string, field func(*Settings) *int) definition {
	return definition{
		key: key, legacyEnv: env, kind: kindInt,
		get: func(s Settings) string { return strconv.Itoa(*field(&s)) },
		set: func(s *Settings, raw string) error {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || n <= 0 {
				return fmt.Errorf("must be a positive integer")
			}
			*field(s) = n
			return nil
		},
	}
}

func int64Def(key string, field func(*Settings) *int64) definition {
	return definition{
		key: key, kind: kindInt,
		get: func(s Settings) string { return strconv.FormatInt(*field(&s), 10) },
		set: func(s *Settings, raw string) error {
			n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			if err != nil || n <= 0 {
				return fmt.Errorf("must be a positive integer")
			}
			*field(s) = n
			return nil
		},
	}
}

var definitions = []definition{
	durationDef("flush_interval", "DUCKPARQ_FLUSH_INTERVAL", kindDuration, func(s *Settings) *time.Duration { return &s.FlushInterval }),
	intDef("flush_max_batch", "DUCKPARQ_FLUSH_MAX_BATCH", func(s *Settings) *int { return &s.FlushMaxBatch }),
	intDef("buffer_max_records", "DUCKPARQ_BUFFER_MAX_RECORDS", func(s *Settings) *int { return &s.BufferMaxRecords }),
	durationDef("retention", "DUCKPARQ_RETENTION", kindDurationZeroOff, func(s *Settings) *time.Duration { return &s.Retention }),
	withStaleDefaults(
		// 6h let a day partition pile up ~360 one-minute flush files per table
		// before a merge, which made every trace query fetch hundreds of objects.
		durationDef("compaction_interval", "DUCKPARQ_COMPACTION_INTERVAL", kindDurationZeroOff, func(s *Settings) *time.Duration { return &s.CompactionInterval }),
		"6h",
	),
	intDef("compaction_min_files", "DUCKPARQ_COMPACTION_MIN_FILES", func(s *Settings) *int { return &s.CompactionMinFiles }),
	{
		key: "compaction_max_file_size", legacyEnv: "DUCKPARQ_COMPACTION_MAX_FILE_SIZE", kind: kindInt,
		get: func(s Settings) string { return strconv.FormatInt(s.CompactionMaxFileSize, 10) },
		set: func(s *Settings, raw string) error {
			n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			if err != nil || n <= 0 {
				return fmt.Errorf("must be a positive integer")
			}
			s.CompactionMaxFileSize = n
			return nil
		},
		// 4096 bytes is smaller than a single one-minute flush file (~5 KB), so
		// ducklake_merge_adjacent_files excluded every file and nothing merged.
		staleDefaults: []string{"4096"},
	},
	intDef("compaction_max_files", "DUCKPARQ_COMPACTION_MAX_FILES", func(s *Settings) *int { return &s.CompactionMaxFiles }),
	durationDef("session_ttl", "DUCKPARQ_SESSION_TTL", kindDuration, func(s *Settings) *time.Duration { return &s.SessionTTL }),
	int64Def("duckdb_memory_limit", func(s *Settings) *int64 { return &s.DuckDBMemoryLimit }),
	intDef("duckdb_threads", "", func(s *Settings) *int { return &s.DuckDBThreads }),
	int64Def("duckdb_max_temp_directory_size", func(s *Settings) *int64 { return &s.DuckDBMaxTempSize }),
	durationDef("dashboard_refresh_interval", "", kindDurationZeroOff, func(s *Settings) *time.Duration { return &s.DashboardRefresh }),
	durationDef("logs_follow_interval", "", kindDuration, func(s *Settings) *time.Duration { return &s.LogsFollowRefresh }),
}

// Keys lists every setting key in display order.
func Keys() []string {
	keys := make([]string, len(definitions))
	for i, d := range definitions {
		keys[i] = d.key
	}
	return keys
}

// ValidationError reports which setting failed validation.
type ValidationError struct {
	Key    string
	Reason string
}

func (e *ValidationError) Error() string { return fmt.Sprintf("%s: %s", e.Key, e.Reason) }

// ErrUnknownKey is wrapped by Update when a key is not a known setting.
var ErrUnknownKey = errors.New("unknown setting")

// Store loads and saves Settings, and notifies subscribers after each change.
type Store struct {
	db *sql.DB

	writeMu     sync.Mutex // serializes Update
	mu          sync.RWMutex
	current     Settings
	updatedAt   time.Time
	subscribers []func(Settings)
	now         func() time.Time
}

// NewStore creates the app_settings table if needed, seeds any missing rows,
// and loads the current values. A missing row is seeded from its legacy
// environment variable when one is set (so upgrades keep their tuning), and
// otherwise from Defaults.
func NewStore(ctx context.Context, db *sql.DB) (*Store, error) {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`); err != nil {
		return nil, fmt.Errorf("create app_settings table: %w", err)
	}
	s := &Store{db: db, now: func() time.Time { return time.Now().UTC() }}
	if err := s.seedAndLoad(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) seedAndLoad(ctx context.Context) error {
	stored := map[string]string{}
	var latest time.Time
	rows, err := s.db.QueryContext(ctx, `SELECT key, value, updated_at FROM app_settings`)
	if err != nil {
		return fmt.Errorf("load app settings: %w", err)
	}
	for rows.Next() {
		var key, value, updated string
		if err := rows.Scan(&key, &value, &updated); err != nil {
			rows.Close()
			return fmt.Errorf("scan app setting: %w", err)
		}
		stored[key] = value
		if t, err := time.Parse(time.RFC3339Nano, updated); err == nil && t.After(latest) {
			latest = t
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	current := Defaults()
	now := s.now().Format(time.RFC3339Nano)
	for _, def := range definitions {
		envValue := ""
		if def.legacyEnv != "" {
			envValue = strings.TrimSpace(os.Getenv(def.legacyEnv))
		}
		if raw, ok := stored[def.key]; ok {
			if slices.Contains(def.staleDefaults, strings.TrimSpace(raw)) {
				upgraded := def.get(current)
				if _, err := s.db.ExecContext(ctx,
					`UPDATE app_settings SET value = ?, updated_at = ? WHERE key = ? AND value = ?`,
					upgraded, now, def.key, raw); err != nil {
					return fmt.Errorf("upgrade stale default for %s: %w", def.key, err)
				}
				log.Printf("upgraded setting %s from former default %s to %s", def.key, raw, upgraded)
				raw = upgraded
			}
			if err := def.set(&current, raw); err != nil {
				log.Printf("WARNING: stored setting %s=%q is invalid (%v); using default %s", def.key, raw, err, def.get(current))
			}
			if envValue != "" {
				probe := current
				if err := def.set(&probe, envValue); err != nil || def.get(probe) != def.get(current) {
					log.Printf("WARNING: %s=%q is ignored; %s is managed in the web UI (Config > Settings) and is currently %s", def.legacyEnv, envValue, def.key, def.get(current))
				}
			}
			continue
		}
		seed := def.get(current)
		if envValue != "" {
			if err := def.set(&current, envValue); err != nil {
				log.Printf("WARNING: ignoring invalid %s=%q (%v); seeding %s with default %s", def.legacyEnv, envValue, err, def.key, seed)
			} else {
				seed = def.get(current)
				log.Printf("seeded setting %s=%s from %s; change it in the web UI (Config > Settings) from now on", def.key, seed, def.legacyEnv)
			}
		}
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO NOTHING`,
			def.key, seed, now); err != nil {
			return fmt.Errorf("seed setting %s: %w", def.key, err)
		}
	}

	s.mu.Lock()
	s.current = current
	s.updatedAt = latest
	s.mu.Unlock()
	return nil
}

// Get returns the current settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// UpdatedAt returns when any setting was last written (zero if only seeded on this boot).
func (s *Store) UpdatedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.updatedAt
}

// Subscribe registers fn to be called with the new settings after every
// successful Update. fn runs synchronously and must not block.
func (s *Store) Subscribe(fn func(Settings)) {
	s.mu.Lock()
	s.subscribers = append(s.subscribers, fn)
	s.mu.Unlock()
}

// Update validates and persists the given key/value pairs atomically, then
// notifies subscribers. Unknown keys and invalid values reject the whole update.
func (s *Store) Update(ctx context.Context, values map[string]string) (Settings, error) {
	byKey := make(map[string]definition, len(definitions))
	for _, def := range definitions {
		byKey[def.key] = def
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	next := s.Get()
	for key, raw := range values {
		def, ok := byKey[key]
		if !ok {
			return Settings{}, fmt.Errorf("%w: %s", ErrUnknownKey, key)
		}
		if err := def.set(&next, raw); err != nil {
			return Settings{}, &ValidationError{Key: key, Reason: err.Error()}
		}
	}
	if next.FlushMaxBatch > next.BufferMaxRecords {
		return Settings{}, &ValidationError{Key: "flush_max_batch", Reason: "must not exceed buffer_max_records"}
	}
	minMemoryPerThread := int64(128 << 20)
	if int64(next.DuckDBThreads) > int64(^uint64(0)>>1)/minMemoryPerThread ||
		next.DuckDBMemoryLimit < int64(next.DuckDBThreads)*minMemoryPerThread {
		return Settings{}, &ValidationError{
			Key:    "duckdb_memory_limit",
			Reason: "must provide at least 134217728 bytes per DuckDB thread",
		}
	}

	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Settings{}, err
	}
	defer tx.Rollback()
	for _, def := range definitions {
		if _, ok := values[def.key]; !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			def.key, def.get(next), now.Format(time.RFC3339Nano)); err != nil {
			return Settings{}, fmt.Errorf("save setting %s: %w", def.key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Settings{}, err
	}

	s.mu.Lock()
	s.current = next
	s.updatedAt = now
	subscribers := append([]func(Settings){}, s.subscribers...)
	s.mu.Unlock()
	for _, fn := range subscribers {
		fn(next)
	}
	return next, nil
}

// Map returns settings as key -> canonical string value.
func (st Settings) Map() map[string]string {
	out := make(map[string]string, len(definitions))
	for _, def := range definitions {
		out[def.key] = def.get(st)
	}
	return out
}

func parseDuration(raw string, allowZero bool) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "0" && allowZero {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("must be a duration like 30s, 5m, 6h")
	}
	if d < 0 || (d == 0 && !allowZero) {
		if allowZero {
			return 0, fmt.Errorf("must be zero (off) or a positive duration")
		}
		return 0, fmt.Errorf("must be a positive duration")
	}
	if d < time.Second {
		return 0, fmt.Errorf("must be at least 1s")
	}
	return d, nil
}

// formatDuration renders durations compactly: 1m, 6h, 720h, 90s.
func formatDuration(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	switch {
	case d%time.Hour == 0:
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	case d%time.Second == 0:
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return d.String()
}
