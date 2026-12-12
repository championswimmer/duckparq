package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func newLocalServiceIndexEngine(t *testing.T, retention time.Duration) (*DuckLakeEngine, string) {
	t.Helper()
	dir := t.TempDir()
	catalog := filepath.Join(dir, "catalog.ducklake")
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		DataPath:    filepath.Join(dir, "data"),
		Retention:   retention,
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine, catalog
}

func waitForServiceIndex(t *testing.T, engine *DuckLakeEngine) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		diag := engine.Diagnostics().ServiceIndex
		if diag.Valid && !diag.Rebuilding {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("service index did not become valid: %+v", engine.Diagnostics().ServiceIndex)
}

func TestServiceIndexIncrementalExactFiltersAndReopen(t *testing.T) {
	engine, catalog := newLocalServiceIndexEngine(t, 0)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "old", SpanID: "old", ServiceName: "alpha", Name: "op",
			StartTime: now.Add(-time.Hour), EndTime: now, DurationMs: 1,
		}},
		Metrics: []ingest.MetricPoint{{
			Name: "m", ServiceName: "beta", Timestamp: now.Add(-2 * time.Hour), Value: 1,
		}},
		Logs: []ingest.LogRecord{{
			Timestamp: now, ServiceName: "alpha", Body: "latest",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	// Late, out-of-order telemetry must merge maxima rather than use arrival order.
	if err := engine.InsertMetrics(t.Context(), []ingest.MetricPoint{{
		Name: "m", ServiceName: "alpha", Timestamp: now.Add(-30 * time.Minute), Value: 2,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.InsertLogs(t.Context(), []ingest.LogRecord{{
		Timestamp: now.Add(-4 * time.Hour), ServiceName: "beta", Body: "late old",
	}}); err != nil {
		t.Fatal(err)
	}

	seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !seen["alpha"].Equal(now.Truncate(time.Microsecond)) ||
		!seen["beta"].Equal(now.Add(-2*time.Hour).Truncate(time.Microsecond)) {
		t.Fatalf("incremental maxima = %v", seen)
	}
	filtered, err := engine.ServiceLastSeen(t.Context(), QueryParams{
		Service: "alpha", TaggedServices: []string{"beta", "gamma"},
	})
	if err != nil || len(filtered) != 0 {
		t.Fatalf("contradictory exact filters = %v, %v", filtered, err)
	}
	exact, err := engine.serviceLastSeenExact(t.Context(), QueryParams{})
	if err != nil || !mapsEqualTimes(exact, seen) {
		t.Fatalf("indexed/exact mismatch: indexed=%v exact=%v err=%v", seen, exact, err)
	}

	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got := reopened.Diagnostics().ServiceIndex; !got.Valid || got.Services != 2 {
		t.Fatalf("reopened index = %+v", got)
	}
	// A valid snapshot never queues behind unrelated catalog work.
	release, err := reopened.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := reopened.ServiceLastSeen(t.Context(), QueryParams{})
		result <- err
	}()
	select {
	case err := <-result:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		release()
		t.Fatal("valid index waited for lake lock")
	}
}

func TestServiceIndexZeroTimestampDirectInsertReopenAndRebuild(t *testing.T) {
	engine, catalog := newLocalServiceIndexEngine(t, 0)
	zero := time.Time{}
	if err := engine.InsertSpans(t.Context(), []ingest.Span{{
		TraceID: "zero-span", SpanID: "zero-span", ServiceName: "zero-service",
		Name: "zero", StartTime: zero, EndTime: zero, DurationMs: 0,
	}}); err != nil {
		t.Fatal(err)
	}
	seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(seen) != 1 || !seen["zero-service"].Equal(zero.Truncate(time.Microsecond)) {
		t.Fatalf("direct insert zero timestamp = %v, %v", seen, err)
	}
	exact, err := engine.serviceLastSeenExact(t.Context(), QueryParams{})
	if err != nil || !mapsEqualTimes(exact, seen) {
		t.Fatalf("direct insert indexed/exact mismatch: indexed=%v exact=%v err=%v", seen, exact, err)
	}

	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopen := func() *DuckLakeEngine {
		t.Helper()
		reopened, err := NewDuckLakeEngine(DuckLakeOptions{
			CatalogPath: catalog,
			DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return reopened
	}

	reopened := reopen()
	seen, err = reopened.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(seen) != 1 || !seen["zero-service"].Equal(zero.Truncate(time.Microsecond)) {
		_ = reopened.Close()
		t.Fatalf("reopened zero timestamp = %v, %v", seen, err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(catalog + ".service-index.json"); err != nil {
		t.Fatal(err)
	}
	rebuilt := reopen()
	t.Cleanup(func() { _ = rebuilt.Close() })
	fallback, err := rebuilt.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(fallback) != 1 || !fallback["zero-service"].Equal(zero.Truncate(time.Microsecond)) {
		t.Fatalf("rebuild fallback zero timestamp = %v, %v", fallback, err)
	}
	waitForServiceIndex(t, rebuilt)
	indexed, err := rebuilt.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || !mapsEqualTimes(indexed, fallback) {
		t.Fatalf("rebuilt indexed/exact mismatch: indexed=%v fallback=%v err=%v", indexed, fallback, err)
	}
}

func TestServiceIndexRollbackStaleRebuildAndEmptyTags(t *testing.T) {
	engine, catalog := newLocalServiceIndexEngine(t, 0)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	batch := ingest.Batch{Logs: []ingest.LogRecord{{
		Timestamp: now, ServiceName: "committed", Body: "ok",
	}}}
	if err := engine.FlushBatch(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	generation := engine.Diagnostics().ServiceIndex.Generation

	engine.serviceIndexHook = func() error { return errors.New("forced index update failure") }
	err := engine.FlushBatch(t.Context(), ingest.Batch{Logs: []ingest.LogRecord{{
		Timestamp: now.Add(time.Minute), ServiceName: "rolled-back", Body: "must roll back",
	}}})
	engine.serviceIndexHook = nil
	if err == nil {
		t.Fatal("forced batch flush unexpectedly succeeded")
	}
	if got := engine.Diagnostics().ServiceIndex.Generation; got != generation {
		t.Fatalf("generation advanced after rollback: %d -> %d", generation, got)
	}
	if diag := engine.Diagnostics().ServiceIndex; !diag.Valid {
		t.Fatalf("rollback invalidated valid index: %+v", diag)
	}
	rows, err := engine.QueryLogs(t.Context(), QueryParams{Service: "rolled-back"})
	if err != nil || len(rows) != 0 {
		t.Fatalf("rolled-back telemetry = %v, %v", rows, err)
	}

	release, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(t.Context(), QueryParams{TaggedServices: []string{}})
		done <- err
	}()
	select {
	case err := <-done:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		release()
		t.Fatal("empty tag match touched storage")
	}

	// Corrupt/missing durable state is invalid, but exact discovery remains usable.
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog+".service-index.json", []byte(`{"version":1,"valid":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if reopened.Diagnostics().ServiceIndex.Valid {
		t.Fatal("corrupt index was accepted")
	}
	seen, err := reopened.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(seen) != 1 || seen["committed"].IsZero() {
		t.Fatalf("exact fallback = %v, %v", seen, err)
	}
	waitForServiceIndex(t, reopened)
	seen, err = reopened.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(seen) != 1 {
		t.Fatalf("rebuilt index = %v, %v", seen, err)
	}
}

func TestServiceIndexUncertainCommitInvalidatesAndRebuilds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		insert func(*DuckLakeEngine, time.Time) error
	}{
		{
			name: "flush_batch",
			insert: func(engine *DuckLakeEngine, ts time.Time) error {
				return engine.FlushBatch(t.Context(), ingest.Batch{Logs: []ingest.LogRecord{{
					Timestamp: ts, ServiceName: "uncertain-flush", Body: "persisted",
				}}})
			},
		},
		{
			name: "direct_insert",
			insert: func(engine *DuckLakeEngine, ts time.Time) error {
				return engine.InsertLogs(t.Context(), []ingest.LogRecord{{
					Timestamp: ts, ServiceName: "uncertain-insert", Body: "persisted",
				}})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, catalog := newLocalServiceIndexEngine(t, 0)
			ts := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
			engine.transactionCommit = func(ctx context.Context, conn *sql.Conn) error {
				engine.transactionCommit = nil
				if _, err := conn.ExecContext(ctx, "COMMIT TRANSACTION"); err != nil {
					return err
				}
				return errors.New("forced post-commit uncertainty")
			}

			err := tc.insert(engine, ts)
			if err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
				t.Fatalf("uncertain commit error = %v", err)
			}
			diag := engine.Diagnostics().ServiceIndex
			if diag.Valid {
				t.Fatalf("index remained valid after uncertain commit: %+v", diag)
			}

			seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
			if err != nil || len(seen) != 1 {
				t.Fatalf("exact fallback after uncertain commit = %v, %v", seen, err)
			}
			service := "uncertain-insert"
			if tc.name == "flush_batch" {
				service = "uncertain-flush"
			}
			_, persisted := seen[service]
			if !persisted {
				t.Fatalf("persisted uncertain service missing: %v", seen)
			}
			waitForServiceIndex(t, engine)
			indexed, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
			if err != nil || !mapsEqualTimes(indexed, seen) {
				t.Fatalf("rebuilt index differs from fallback: indexed=%v fallback=%v err=%v", indexed, seen, err)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewDuckLakeEngine(DuckLakeOptions{
				CatalogPath: catalog,
				DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			after, err := reopened.ServiceLastSeen(t.Context(), QueryParams{})
			if err != nil || !mapsEqualTimes(after, seen) {
				t.Fatalf("reopened rebuilt index = %v, %v; want %v", after, err, seen)
			}
		})
	}
}

func TestServiceIndexRebuildReadLeaseCoexistsWithExactFallback(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{Logs: []ingest.LogRecord{
		{Timestamp: now, ServiceName: "fallback", Body: "present"},
		{Timestamp: now, ServiceName: "other", Body: "present"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.invalidateServiceIndexLocked(t.Context()); err != nil {
		t.Fatal(err)
	}

	rebuildStarted := make(chan struct{})
	releaseRebuild := make(chan struct{})
	engine.serviceIndexRebuildHook = func(ctx context.Context) error {
		close(rebuildStarted)
		select {
		case <-releaseRebuild:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var rebuildScans atomic.Int64
	engine.serviceIndexScanHook = func() error {
		rebuildScans.Add(1)
		return nil
	}
	var discoveryScans atomic.Int64
	engine.serviceDiscoveryHook = func(context.Context) error {
		discoveryScans.Add(1)
		return nil
	}
	result := make(chan struct {
		seen map[string]time.Time
		err  error
	}, 1)
	go func() {
		seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{Service: "fallback"})
		result <- struct {
			seen map[string]time.Time
			err  error
		}{seen, err}
	}()

	select {
	case <-rebuildStarted:
	case <-time.After(time.Second):
		t.Fatal("rebuild did not acquire a read lease")
	}
	select {
	case got := <-result:
		if got.err != nil || len(got.seen) != 1 || !got.seen["fallback"].Equal(now) {
			t.Fatalf("exact fallback while rebuild blocked = %v, %v", got.seen, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("exact fallback waited for blocked rebuild")
	}
	if diag := engine.Diagnostics().ServiceIndex; !diag.Rebuilding || diag.Valid {
		t.Fatalf("blocked rebuild state = %+v", diag)
	}

	allResult := make(chan struct {
		seen map[string]time.Time
		err  error
	}, 1)
	go func() {
		seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
		allResult <- struct {
			seen map[string]time.Time
			err  error
		}{seen, err}
	}()
	time.Sleep(20 * time.Millisecond)
	if got := rebuildScans.Load(); got != 0 {
		t.Fatalf("background scan started before release: %d", got)
	}
	if got := discoveryScans.Load(); got != 1 {
		t.Fatalf("filtered exact scans = %d, want 1", got)
	}
	close(releaseRebuild)
	select {
	case got := <-allResult:
		if got.err != nil || len(got.seen) != 2 ||
			!got.seen["fallback"].Equal(now) || !got.seen["other"].Equal(now) {
			t.Fatalf("coalesced unfiltered result = %v, %v", got.seen, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("coalesced unfiltered request did not finish")
	}
	waitForServiceIndex(t, engine)
	diag := engine.Diagnostics().ServiceIndex
	if diag.Rebuilds != 1 || diag.RebuildErrs != 0 || diag.Fallbacks != 2 {
		t.Fatalf("fallback/rebuild coalescing = %+v", diag)
	}
	if rebuildScans.Load() != 1 || discoveryScans.Load() != 1 {
		t.Fatalf("duplicate scans: rebuild=%d discovery=%d", rebuildScans.Load(), discoveryScans.Load())
	}
}

func TestServiceIndexRetentionDisabledMaintenanceSurvivesLocalReopen(t *testing.T) {
	engine, catalog := newLocalServiceIndexEngine(t, 0)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{
		Spans: []ingest.Span{{
			TraceID: "keep", SpanID: "keep", ServiceName: "local", Name: "op",
			StartTime: now, EndTime: now.Add(time.Millisecond),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RunMaintenance(t.Context(), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	before := engine.Diagnostics().ServiceIndex
	if !before.Valid || before.Services != 1 || before.Rebuilds != 0 {
		t.Fatalf("post-maintenance index = %+v", before)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
		Retention:   0,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	after := reopened.Diagnostics().ServiceIndex
	if !after.Valid || after.Services != 1 || after.Rebuilds != 0 || after.Generation != before.Generation {
		t.Fatalf("reopened maintenance index: before=%+v after=%+v", before, after)
	}
	seen, err := reopened.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || len(seen) != 1 || !seen["local"].Equal(now) {
		t.Fatalf("reopened retention-disabled service = %v, %v", seen, err)
	}
}

func TestServiceIndexInterruptedRebuildAndMaintenance(t *testing.T) {
	engine, catalog := newLocalServiceIndexEngine(t, 24*time.Hour)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := engine.FlushBatch(t.Context(), ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "old", SpanID: "old", ServiceName: "expired", Name: "old",
				StartTime: now.Add(-48 * time.Hour), EndTime: now.Add(-48*time.Hour + time.Millisecond)},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: now, ServiceName: "active", Body: "keep"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if err := engine.invalidateServiceIndexLocked(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		engine.startServiceIndexRebuild()
	}
	waitForServiceIndex(t, engine)
	if got := engine.Diagnostics().ServiceIndex.Rebuilds; got != 1 {
		t.Fatalf("concurrent rebuild starts = %d, want 1", got)
	}
	if err := engine.invalidateServiceIndexLocked(t.Context()); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := engine.rebuildServiceIndexLocked(canceled); err == nil {
		t.Fatal("canceled rebuild unexpectedly succeeded")
	}
	if engine.Diagnostics().ServiceIndex.Valid {
		t.Fatal("interrupted rebuild published a snapshot")
	}

	seen, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil {
		t.Fatal(err)
	}
	names := sortedKeys(seen)
	if !slices.Equal(names, []string{"active", "expired"}) {
		t.Fatalf("fallback before maintenance = %v", names)
	}
	if _, err := engine.RunMaintenance(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	seen, err = engine.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || !slices.Equal(sortedKeys(seen), []string{"active"}) {
		t.Fatalf("post-maintenance index = %v, %v", seen, err)
	}

	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: catalog,
		DataPath:    filepath.Join(filepath.Dir(catalog), "data"),
		Retention:   24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	seen, err = reopened.ServiceLastSeen(t.Context(), QueryParams{})
	if err != nil || !slices.Equal(sortedKeys(seen), []string{"active"}) {
		t.Fatalf("reopened maintenance index = %v, %v", seen, err)
	}
}

func mapsEqualTimes(a, b map[string]time.Time) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !v.Equal(b[k]) {
			return false
		}
	}
	return true
}

func mapsKeys(m map[string]time.Time) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sortedKeys(m map[string]time.Time) []string {
	out := mapsKeys(m)
	slices.Sort(out)
	return out
}
