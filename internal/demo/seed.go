// Package demo generates realistic e-commerce telemetry, service tags,
// admin credentials, and built-in dashboards for demo.duckparq.com and local
// demo runs.
package demo

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

const (
	// DefaultAdminPassword is the documented demo login password.
	DefaultAdminPassword = "duckparq"
	// DefaultWindow is the default lookback window of seeded telemetry.
	// 12 hours provides full previous-period deltas for both 1h and 6h widgets
	// while keeping total row counts comfortably below query scan limits.
	DefaultWindow = 12 * time.Hour
	// DefaultReseedInterval is the cadence at which demo mode wipes and reseeds.
	DefaultReseedInterval = time.Hour
)

const insertChunkSize = 10_000

// SeedTargets identifies the fresh stores to populate with demo state.
type SeedTargets struct {
	Auth       *auth.Service
	Tags       *tags.Registry
	Dashboards *dashboards.Store
	Engine     *storage.DuckLakeEngine
}

// SeedOptions configures a demo seed run.
type SeedOptions struct {
	Now           time.Time
	Window        time.Duration
	AdminPassword string
	RandomSeed    int64
}

// SeedReport summarizes the records created by Seed.
type SeedReport struct {
	Services   int
	Dashboards int
	Widgets    int
	Metrics    int
	Spans      int
	Logs       int
	Elapsed    time.Duration
}

type serviceSpec struct {
	name string
	tags map[string]string
}

var demoServices = []serviceSpec{
	{
		name: "storefront-gateway",
		tags: map[string]string{"project": "ecommerce", "role": "gateway", "lang": "ts", "tier": "edge"},
	},
	{
		name: "catalog-service",
		tags: map[string]string{"project": "ecommerce", "role": "api", "lang": "go", "tier": "core"},
	},
	{
		name: "checkout-service",
		tags: map[string]string{"project": "ecommerce", "role": "api", "lang": "go", "tier": "core"},
	},
	{
		name: "payments-service",
		tags: map[string]string{"project": "ecommerce", "role": "payments", "lang": "rust", "tier": "critical"},
	},
	{
		name: "inventory-worker",
		tags: map[string]string{"project": "ecommerce", "role": "worker", "lang": "python", "tier": "async"},
	},
}

// Seed populates fresh SQLite stores (auth, service tags, dashboards) and a
// local DuckLake engine with simulated e-commerce telemetry.
func Seed(ctx context.Context, targets SeedTargets, opts SeedOptions) (SeedReport, error) {
	started := time.Now()
	if targets.Auth == nil || targets.Tags == nil || targets.Dashboards == nil || targets.Engine == nil {
		return SeedReport{}, errors.New("demo seed requires non-nil Auth, Tags, Dashboards, and Engine")
	}

	now := opts.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	window := opts.Window
	if window <= 0 {
		window = DefaultWindow
	}
	password := opts.AdminPassword
	if strings.TrimSpace(password) == "" {
		password = DefaultAdminPassword
	}
	seedVal := opts.RandomSeed
	if seedVal == 0 {
		seedVal = time.Now().UnixNano()
	}
	rng := rand.New(rand.NewPCG(uint64(seedVal), uint64(seedVal)^0x9e3779b97f4a7c15))

	// 1. Seed the admin user via Trust-on-First-Use setup (not BootstrapFromEnv)
	// so EnvPasswordActive remains false and the UI does not display an
	// env-password security warning banner to demo visitors.
	_, rawToken, _, err := targets.Auth.SetupInitialAdmin(ctx, password)
	if err != nil {
		return SeedReport{}, fmt.Errorf("seed demo admin user: %w", err)
	}
	if err := targets.Auth.Logout(ctx, rawToken); err != nil {
		return SeedReport{}, fmt.Errorf("revoke initial demo session: %w", err)
	}

	// 2. Seed service tags before dashboards because widgets grouping by tag:*
	// validate axes against the tag registry.
	for _, svc := range demoServices {
		if err := targets.Tags.Replace(ctx, svc.name, svc.tags); err != nil {
			return SeedReport{}, fmt.Errorf("seed service tags for %s: %w", svc.name, err)
		}
	}

	// 3. Seed built-in dashboards and widgets.
	dashCount, widgetCount, err := seedDashboards(ctx, targets.Dashboards)
	if err != nil {
		return SeedReport{}, fmt.Errorf("seed demo dashboards: %w", err)
	}

	// 4. Generate and insert simulated telemetry.
	dataset := generateTelemetry(now, window, rng)

	for i := 0; i < len(dataset.Metrics); i += insertChunkSize {
		end := min(i+insertChunkSize, len(dataset.Metrics))
		if err := targets.Engine.InsertMetrics(ctx, dataset.Metrics[i:end]); err != nil {
			return SeedReport{}, fmt.Errorf("insert demo metrics chunk [%d:%d]: %w", i, end, err)
		}
	}
	for i := 0; i < len(dataset.Spans); i += insertChunkSize {
		end := min(i+insertChunkSize, len(dataset.Spans))
		if err := targets.Engine.InsertSpans(ctx, dataset.Spans[i:end]); err != nil {
			return SeedReport{}, fmt.Errorf("insert demo spans chunk [%d:%d]: %w", i, end, err)
		}
	}
	for i := 0; i < len(dataset.Logs); i += insertChunkSize {
		end := min(i+insertChunkSize, len(dataset.Logs))
		if err := targets.Engine.InsertLogs(ctx, dataset.Logs[i:end]); err != nil {
			return SeedReport{}, fmt.Errorf("insert demo logs chunk [%d:%d]: %w", i, end, err)
		}
	}

	return SeedReport{
		Services:   len(demoServices),
		Dashboards: dashCount,
		Widgets:    widgetCount,
		Metrics:    len(dataset.Metrics),
		Spans:      len(dataset.Spans),
		Logs:       len(dataset.Logs),
		Elapsed:    time.Since(started),
	}, nil
}

// WipeLocalData removes local SQLite auth/metadata files, the DuckLake catalog
// file, and the local Parquet data directory so a standalone -seed-demo run
// starts from a clean slate. It refuses :memory: targets.
func WipeLocalData(authDBPath, catalogPath, dataPath string) error {
	for _, p := range []string{authDBPath, catalogPath, dataPath} {
		trimmed := strings.TrimSpace(p)
		if trimmed == ":memory:" || strings.HasPrefix(trimmed, ":memory:?") {
			return fmt.Errorf("cannot wipe in-memory path %q", p)
		}
	}

	var fileTargets []string
	if strings.TrimSpace(authDBPath) != "" {
		fileTargets = append(fileTargets, authDBPath, authDBPath+"-wal", authDBPath+"-shm")
	}
	if strings.TrimSpace(catalogPath) != "" {
		fileTargets = append(fileTargets, catalogPath, catalogPath+".wal")
	}
	for _, path := range fileTargets {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	if strings.TrimSpace(dataPath) != "" {
		if err := os.RemoveAll(dataPath); err != nil {
			return fmt.Errorf("remove data dir %s: %w", dataPath, err)
		}
	}
	return nil
}

// NextReseedTime returns the next UTC reseed instant strictly after now.
// When interval is 1h (the default hourly cron), it aligns to the top of the
// next UTC hour (0 * * * *).
func NextReseedTime(now time.Time, interval time.Duration) time.Time {
	if interval <= 0 {
		interval = DefaultReseedInterval
	}
	utc := now.UTC()
	if interval == time.Hour {
		return utc.Truncate(time.Hour).Add(time.Hour)
	}
	return utc.Add(interval)
}
