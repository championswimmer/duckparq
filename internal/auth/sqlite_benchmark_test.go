package auth_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/auth"
	"github.com/championswimmer/duckparq/internal/dashboards"
	"github.com/championswimmer/duckparq/internal/tags"
)

type metadataBenchmarkFixture struct {
	db             *sql.DB
	service        *auth.Service
	registry       *tags.Registry
	dashboards     *dashboards.Store
	session        string
	ingestKey      string
	agentKey       string
	dashboardIDs   []int64
	widgetIDs      []int64
	serviceNames   []string
	widgetInput    dashboards.WidgetInput
	dashboardInput dashboards.DashboardInput
}

func newMetadataBenchmarkFixture(tb testing.TB) metadataBenchmarkFixture {
	tb.Helper()
	store, err := auth.NewSQLiteStore(filepath.Join(tb.TempDir(), "metadata.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	service := auth.NewService(store, time.Hour)
	_, session, _, err := service.SetupInitialAdmin(tb.Context(), "benchmark-password-123")
	if err != nil {
		tb.Fatal(err)
	}
	_, ingestKey, err := service.CreateIngestKey(tb.Context(), "benchmark-ingest")
	if err != nil {
		tb.Fatal(err)
	}
	_, agentKey, err := service.CreateAgentKey(tb.Context(), "benchmark-agent")
	if err != nil {
		tb.Fatal(err)
	}
	registry, err := tags.NewRegistry(store.DB())
	if err != nil {
		tb.Fatal(err)
	}
	fixture := metadataBenchmarkFixture{
		db: store.DB(), service: service, registry: registry, session: session,
		ingestKey: ingestKey, agentKey: agentKey,
		widgetInput: dashboards.WidgetInput{
			Title: "Request count", Kind: "stat", Width: "third",
			Query: aggregate.Spec{
				Signal: "spans", Agg: "count", Range: []byte(`"1h"`),
			},
		},
		dashboardInput: dashboards.DashboardInput{
			Name: "Overview", DefaultRange: "1h",
			Tags: map[string]string{"project": "project-0"},
		},
	}
	for i := 0; i < 50; i++ {
		name := fmt.Sprintf("service-%02d", i)
		if err := registry.Replace(tb.Context(), name, map[string]string{
			"project": fmt.Sprintf("project-%d", i%10),
			"role":    fmt.Sprintf("role-%d", i%4),
		}); err != nil {
			tb.Fatal(err)
		}
		fixture.serviceNames = append(fixture.serviceNames, name)
	}
	fixture.dashboards, err = dashboards.NewStore(store.DB(), registry)
	if err != nil {
		tb.Fatal(err)
	}
	for board := 0; board < 8; board++ {
		input := fixture.dashboardInput
		input.Name = fmt.Sprintf("Dashboard %d", board)
		input.Tags = map[string]string{"project": fmt.Sprintf("project-%d", board)}
		dashboard, err := fixture.dashboards.SaveDashboard(tb.Context(), 0, input)
		if err != nil {
			tb.Fatal(err)
		}
		fixture.dashboardIDs = append(fixture.dashboardIDs, dashboard.ID)
		for widget := 0; widget < 10; widget++ {
			input := fixture.widgetInput
			input.Title = fmt.Sprintf("Widget %d", widget)
			saved, err := fixture.dashboards.SaveWidget(tb.Context(), dashboard.ID, 0, input)
			if err != nil {
				tb.Fatal(err)
			}
			fixture.widgetIDs = append(fixture.widgetIDs, saved.ID)
		}
	}
	return fixture
}

// BenchmarkSQLiteMixedMetadata models a dashboard load together with auth key
// validation and concurrent registry/dashboard edits. Pool sizes of 1, 2 and 4
// are compared with the same deterministic fixture and operation mix. Reproduce
// with: go test ./internal/auth -run '^$' -bench BenchmarkSQLiteMixedMetadata
// -benchmem -benchtime=1s -count=3.
func BenchmarkSQLiteMixedMetadata(b *testing.B) {
	for _, readers := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("%d-readers", readers), func(b *testing.B) {
			fixture := newMetadataBenchmarkFixture(b)
			store := fixture.db
			store.SetMaxOpenConns(readers)
			store.SetMaxIdleConns(readers)

			before := store.Stats()
			var next atomic.Int64
			var readMu, writeMu sync.Mutex
			readLatencies := make([]time.Duration, 0, b.N)
			writeLatencies := make([]time.Duration, 0, max(1, b.N/10))
			errs := make(chan error, readers+1)
			ctx, cancel := context.WithTimeout(b.Context(), 30*time.Second)
			defer cancel()

			b.ResetTimer()
			start := make(chan struct{})
			var wg sync.WaitGroup
			for reader := 0; reader < readers; reader++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for {
						n := int(next.Add(1)) - 1
						if n >= b.N {
							return
						}
						opStart := time.Now()
						if _, err := fixture.service.Authenticate(ctx, fixture.session); err != nil {
							errs <- fmt.Errorf("authenticate: %w", err)
							return
						}
						if err := fixture.service.VerifyIngestToken(ctx, fixture.ingestKey); err != nil {
							errs <- fmt.Errorf("verify ingest key: %w", err)
							return
						}
						if err := fixture.service.VerifyAgentToken(ctx, fixture.agentKey); err != nil {
							errs <- fmt.Errorf("verify agent key: %w", err)
							return
						}
						snapshot, err := fixture.registry.Snapshot(ctx)
						if err != nil {
							errs <- fmt.Errorf("registry snapshot: %w", err)
							return
						}
						snapshot.ResolveServices(map[string]string{"project": fixtureProject(n)})
						if _, err := fixture.dashboards.List(ctx); err != nil {
							errs <- fmt.Errorf("list dashboards: %w", err)
							return
						}
						if _, err := fixture.dashboards.Get(ctx, fixture.dashboardIDs[n%len(fixture.dashboardIDs)]); err != nil {
							errs <- fmt.Errorf("get dashboard: %w", err)
							return
						}
						elapsed := time.Since(opStart)
						readMu.Lock()
						readLatencies = append(readLatencies, elapsed)
						readMu.Unlock()
					}
				}()
			}

			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				writes := max(1, b.N/10)
				for n := 0; n < writes; n++ {
					opStart := time.Now()
					var err error
					switch n % 3 {
					case 0:
						err = fixture.registry.Replace(ctx, fixture.serviceNames[n%len(fixture.serviceNames)], map[string]string{
							"project": fixtureProject(n + 1),
							"role":    fmt.Sprintf("role-%d", n%4),
						})
					case 1:
						input := fixture.dashboardInput
						input.Name = fmt.Sprintf("Dashboard edited %d", n)
						_, err = fixture.dashboards.SaveDashboard(ctx, fixture.dashboardIDs[n%len(fixture.dashboardIDs)], input)
					case 2:
						input := fixture.widgetInput
						input.Title = fmt.Sprintf("Widget edited %d", n)
						_, err = fixture.dashboards.SaveWidget(ctx, 0, fixture.widgetIDs[n%len(fixture.widgetIDs)], input)
					}
					if err != nil {
						errs <- fmt.Errorf("metadata write: %w", err)
						return
					}
					elapsed := time.Since(opStart)
					writeMu.Lock()
					writeLatencies = append(writeLatencies, elapsed)
					writeMu.Unlock()
				}
			}()
			close(start)
			wg.Wait()
			b.StopTimer()
			close(errs)
			for err := range errs {
				b.Fatal(err)
			}
			after := store.Stats()
			b.ReportMetric(durationPercentile(readLatencies, 0.95).Seconds()*1e6, "read-p95-us")
			b.ReportMetric(durationPercentile(readLatencies, 0.99).Seconds()*1e6, "read-p99-us")
			b.ReportMetric(durationPercentile(writeLatencies, 0.95).Seconds()*1e6, "write-p95-us")
			b.ReportMetric(durationPercentile(writeLatencies, 0.99).Seconds()*1e6, "write-p99-us")
			b.ReportMetric(float64(len(writeLatencies)), "writes")
			b.ReportMetric(float64(after.WaitCount-before.WaitCount), "sqlite-waits")
			b.ReportMetric(float64((after.WaitDuration - before.WaitDuration).Nanoseconds()), "sqlite-wait-ns")
		})
	}
}

func fixtureProject(n int) string {
	return fmt.Sprintf("project-%d", n%10)
}

func durationPercentile(values []time.Duration, percentile float64) time.Duration {
	values = slices.Clone(values)
	slices.Sort(values)
	if len(values) == 0 {
		return 0
	}
	index := int(float64(len(values)-1) * percentile)
	return values[index]
}
