package demo

import (
	"encoding/json"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/storage"
	"github.com/championswimmer/duckparq/internal/tags"
)

func openDemoEnv(t *testing.T, dir string) (*auth.SQLiteStore, *auth.Service, *tags.Registry, *dashboards.Store, *storage.DuckLakeEngine) {
	t.Helper()
	authStore, err := auth.NewSQLiteStore(filepath.Join(dir, "duckparq_auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	authService := auth.NewService(authStore, 24*time.Hour)
	reg, err := tags.NewRegistry(authStore.DB())
	if err != nil {
		_ = authStore.Close()
		t.Fatal(err)
	}
	dashStore, err := dashboards.NewStore(authStore.DB(), reg)
	if err != nil {
		_ = authStore.Close()
		t.Fatal(err)
	}
	engine, err := storage.NewDuckLakeEngine(storage.DuckLakeOptions{
		CatalogPath: filepath.Join(dir, "catalog.ducklake"),
		DataPath:    filepath.Join(dir, "ducklake_data"),
	})
	if err != nil {
		_ = authStore.Close()
		t.Fatal(err)
	}
	return authStore, authService, reg, dashStore, engine
}

func TestSeedLocalParquetAuthTagsDashboardsAndAllWidgets(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	authStore, authSvc, reg, dashStore, engine := openDemoEnv(t, dir)
	defer func() {
		_ = engine.Close()
		_ = authStore.Close()
	}()

	now := time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)
	report, err := Seed(ctx, SeedTargets{
		Auth:       authSvc,
		Tags:       reg,
		Dashboards: dashStore,
		Engine:     engine,
	}, SeedOptions{
		Now:        now,
		RandomSeed: 42,
	})
	if err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	if report.Services != 5 || report.Dashboards != 4 || report.Widgets != 28 {
		t.Fatalf("unexpected report counts: %+v", report)
	}
	if report.Metrics == 0 || report.Spans == 0 || report.Logs == 0 {
		t.Fatalf("expected non-zero telemetry counts, got %+v", report)
	}

	// Verify local-disk Parquet files exist and S3 is disabled.
	if engine.S3Ready() {
		t.Fatal("expected demo DuckLakeEngine to have S3Ready() == false")
	}
	parquetCount := 0
	if err := filepath.WalkDir(filepath.Join(dir, "ducklake_data"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".parquet") {
			parquetCount++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk local ducklake_data: %v", err)
	}
	if parquetCount == 0 {
		t.Fatal("expected local .parquet files on disk, found 0")
	}

	// Verify admin login works with "duckparq" and EnvPasswordActive is false.
	if authSvc.EnvPasswordActive() {
		t.Fatal("expected EnvPasswordActive() == false for seeded demo auth")
	}
	if _, _, _, err := authSvc.Login(ctx, DefaultAdminPassword); err != nil {
		t.Fatalf("expected demo admin login to succeed with %q: %v", DefaultAdminPassword, err)
	}

	// Verify all 5 services exist in storage and tag registry.
	services, err := engine.Services(ctx)
	if err != nil {
		t.Fatalf("engine.Services: %v", err)
	}
	if len(services) != 5 {
		t.Fatalf("services = %v, want 5 services", services)
	}
	snap, err := reg.Snapshot(ctx)
	if err != nil {
		t.Fatalf("reg.Snapshot: %v", err)
	}
	for _, svc := range services {
		if len(snap[svc]) == 0 {
			t.Fatalf("expected tags for service %q", svc)
		}
	}

	// Verify every dashboard and every widget produces non-empty data with zero notices.
	list, err := dashStore.List(ctx)
	if err != nil {
		t.Fatalf("dashStore.List: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("expected 4 dashboards, got %d", len(list))
	}

	for _, d := range list {
		detail, err := dashStore.Get(ctx, d.ID)
		if err != nil {
			t.Fatalf("dashStore.Get(%d): %v", d.ID, err)
		}
		if len(detail.Widgets) == 0 {
			t.Fatalf("dashboard %q has no widgets", detail.Name)
		}
		for _, w := range detail.Widgets {
			spec := w.Query
			spec.Tags = w.EffectiveTags
			spec.Range = json.RawMessage(`"` + detail.DefaultRange + `"`)
			plan, err := spec.Plan(now)
			if err != nil {
				t.Fatalf("plan widget %q (%q): %v", w.Title, detail.Name, err)
			}
			if err := plan.Resolve(snap); err != nil {
				t.Fatalf("resolve widget %q (%q): %v", w.Title, detail.Name, err)
			}
			res, err := engine.Aggregate(ctx, plan)
			if err != nil {
				t.Fatalf("aggregate widget %q (%q): %v", w.Title, detail.Name, err)
			}
			switch v := res.(type) {
			case aggregate.Single:
				if len(v.Notices) > 0 {
					t.Fatalf("widget %q (%q) had notices: %v", w.Title, detail.Name, v.Notices)
				}
				if v.Value == nil {
					t.Fatalf("stat widget %q (%q) returned nil value", w.Title, detail.Name)
				}
			case aggregate.Timeseries:
				if len(v.Notices) > 0 {
					t.Fatalf("widget %q (%q) had notices: %v", w.Title, detail.Name, v.Notices)
				}
				if len(v.Series) == 0 {
					t.Fatalf("line widget %q (%q) returned 0 series", w.Title, detail.Name)
				}
			case aggregate.Top:
				if len(v.Notices) > 0 {
					t.Fatalf("widget %q (%q) had notices: %v", w.Title, detail.Name, v.Notices)
				}
				if len(v.Rows) == 0 {
					t.Fatalf("table widget %q (%q) returned 0 rows", w.Title, detail.Name)
				}
			default:
				t.Fatalf("unexpected widget result type %T for %q", res, w.Title)
			}
		}
	}

	// Verify trace search, trace detail, trace-correlated logs, and metric discovery.
	traces, err := engine.QueryTraces(ctx, storage.QueryParams{Start: now.Add(-6 * time.Hour), End: now, Limit: 50})
	if err != nil {
		t.Fatalf("QueryTraces: %v", err)
	}
	if len(traces.Traces) == 0 {
		t.Fatal("expected seeded traces")
	}
	errFlag := true
	errTraces, err := engine.QueryTraces(ctx, storage.QueryParams{Start: now.Add(-12 * time.Hour), End: now, HasError: &errFlag, Limit: 20})
	if err != nil {
		t.Fatalf("QueryTraces(HasError=true): %v", err)
	}
	if len(errTraces.Traces) == 0 {
		t.Fatal("expected seeded error traces")
	}
	logs, err := engine.SearchLogs(ctx, storage.QueryParams{
		Start:   now.Add(-12 * time.Hour),
		End:     now,
		TraceID: errTraces.Traces[0].TraceID,
		Limit:   20,
	})
	if err != nil {
		t.Fatalf("SearchLogs by trace_id: %v", err)
	}
	if len(logs.Logs) == 0 {
		t.Fatalf("expected correlated logs for error trace %s", errTraces.Traces[0].TraceID)
	}

	discovered, err := engine.DiscoverMetrics(ctx, storage.MetricDiscoveryParams{
		Start: now.Add(-6 * time.Hour),
		End:   now,
		Limit: 100,
	})
	if err != nil {
		t.Fatalf("DiscoverMetrics: %v", err)
	}
	if len(discovered.Metrics) < 14 {
		t.Fatalf("expected at least 14 discovered metrics, got %d", len(discovered.Metrics))
	}
}

func TestNextReseedTime(t *testing.T) {
	now := time.Date(2026, 12, 19, 15, 23, 45, 0, time.UTC)
	if got, want := NextReseedTime(now, time.Hour), time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextReseedTime(1h) = %v, want %v", got, want)
	}
	topOfHour := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	if got, want := NextReseedTime(topOfHour, time.Hour), time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextReseedTime(exact top of hour) = %v, want %v", got, want)
	}
	if got, want := NextReseedTime(now, 5*time.Minute), now.Add(5*time.Minute); !got.Equal(want) {
		t.Fatalf("NextReseedTime(5m) = %v, want %v", got, want)
	}
}

func TestConcurrentDemoEnginesCoexistAndCloseCleanly(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	now := time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)

	auth1, svc1, reg1, dash1, eng1 := openDemoEnv(t, filepath.Join(base, "gen1"))
	if _, err := Seed(ctx, SeedTargets{Auth: svc1, Tags: reg1, Dashboards: dash1, Engine: eng1}, SeedOptions{Now: now, RandomSeed: 1}); err != nil {
		t.Fatalf("seed gen1: %v", err)
	}

	auth2, svc2, reg2, dash2, eng2 := openDemoEnv(t, filepath.Join(base, "gen2"))
	if _, err := Seed(ctx, SeedTargets{Auth: svc2, Tags: reg2, Dashboards: dash2, Engine: eng2}, SeedOptions{Now: now, RandomSeed: 2}); err != nil {
		t.Fatalf("seed gen2: %v", err)
	}

	if err := eng1.Close(); err != nil {
		t.Fatalf("close eng1: %v", err)
	}
	if err := auth1.Close(); err != nil {
		t.Fatalf("close auth1: %v", err)
	}

	services2, err := eng2.Services(ctx)
	if err != nil || len(services2) != 5 {
		t.Fatalf("eng2.Services after closing eng1: %v, %v", services2, err)
	}
	if err := eng2.Close(); err != nil {
		t.Fatalf("close eng2: %v", err)
	}
	if err := auth2.Close(); err != nil {
		t.Fatalf("close auth2: %v", err)
	}
}

func TestDemoCounterThroughputAlignmentAndAccuracy(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	authStore, authSvc, reg, dashStore, engine := openDemoEnv(t, dir)
	defer func() {
		_ = engine.Close()
		_ = authStore.Close()
	}()

	now := time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)
	if _, err := Seed(ctx, SeedTargets{
		Auth:       authSvc,
		Tags:       reg,
		Dashboards: dashStore,
		Engine:     engine,
	}, SeedOptions{
		Now:        now,
		RandomSeed: 42,
	}); err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	unit := "1"
	for _, tc := range []struct {
		name        string
		metric      string
		kind        string
		temporality string
		preset      string
		wantStep    time.Duration
		wantBuckets int
	}{
		{"delta error count 1h", "http.server.error.count", "delta_counter", "DELTA", "1h", time.Minute, 60},
		{"delta error count 6h", "http.server.error.count", "delta_counter", "DELTA", "6h", 5 * time.Minute, 72},
		{"cumulative request count 1h", "http.server.request.count", "cumulative_counter", "CUMULATIVE", "1h", time.Minute, 60},
		{"cumulative request count 6h", "http.server.request.count", "cumulative_counter", "CUMULATIVE", "6h", 5 * time.Minute, 72},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := (aggregate.Spec{
				Signal:                 "metrics",
				Name:                   tc.metric,
				MetricType:             tc.kind,
				AggregationTemporality: tc.temporality,
				Unit:                   &unit,
				Operation:              "throughput",
				Shape:                  "timeseries",
				Range:                  json.RawMessage(`"` + tc.preset + `"`),
			}).Plan(now)
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			if plan.Step != tc.wantStep {
				t.Fatalf("plan.Step = %s, want %s", plan.Step, tc.wantStep)
			}
			res, err := engine.Aggregate(ctx, plan)
			if err != nil {
				t.Fatalf("Aggregate: %v", err)
			}
			ts := res.(aggregate.Timeseries)
			if len(ts.Timestamps) != tc.wantBuckets {
				t.Fatalf("len(Timestamps) = %d, want %d", len(ts.Timestamps), tc.wantBuckets)
			}
			for i := 1; i < len(ts.Timestamps); i++ {
				if diff := ts.Timestamps[i] - ts.Timestamps[i-1]; diff != tc.wantStep.Seconds() {
					t.Fatalf("timestamp spacing[%d] = %v, want %v", i, diff, tc.wantStep.Seconds())
				}
			}
			if len(ts.Series) != 1 {
				t.Fatalf("len(Series) = %d, want 1", len(ts.Series))
			}
			for i, v := range ts.Series[0].Values {
				if v == nil {
					t.Fatalf("bucket %d is nil (gap in %s %s)", i, tc.metric, tc.preset)
				}
			}
		})
	}

	// Verify integrated 1h throughput matches 1h delta_total without 60/36 inflation.
	tpPlan, err := (aggregate.Spec{
		Signal:                 "metrics",
		Name:                   "http.server.error.count",
		MetricType:             "delta_counter",
		AggregationTemporality: "DELTA",
		Unit:                   &unit,
		Operation:              "throughput",
		Shape:                  "timeseries",
		Range:                  json.RawMessage(`"1h"`),
	}).Plan(now)
	if err != nil {
		t.Fatalf("tpPlan: %v", err)
	}
	tpRes, err := engine.Aggregate(ctx, tpPlan)
	if err != nil {
		t.Fatalf("tp Aggregate: %v", err)
	}
	tpSeries := tpRes.(aggregate.Timeseries)
	var integrated float64
	for _, v := range tpSeries.Series[0].Values {
		integrated += *v * tpPlan.Step.Seconds()
	}

	totPlan, err := (aggregate.Spec{
		Signal:                 "metrics",
		Name:                   "http.server.error.count",
		MetricType:             "delta_counter",
		AggregationTemporality: "DELTA",
		Unit:                   &unit,
		Operation:              "delta_total",
		Shape:                  "single",
		Range:                  json.RawMessage(`"1h"`),
	}).Plan(now)
	if err != nil {
		t.Fatalf("totPlan: %v", err)
	}
	totRes, err := engine.Aggregate(ctx, totPlan)
	if err != nil {
		t.Fatalf("tot Aggregate: %v", err)
	}
	totSingle := totRes.(aggregate.Single)
	if totSingle.Value == nil {
		t.Fatal("delta_total returned nil")
	}
	if math.Abs(integrated-*totSingle.Value) > 1e-6 {
		t.Fatalf("integrated throughput = %v, delta_total = %v", integrated, *totSingle.Value)
	}
}
