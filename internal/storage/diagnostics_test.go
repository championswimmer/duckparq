package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestServiceLastSeenIndexBypassesBlockedLakeAndBoundedReadIsCancellable(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:           filepath.Join(t.TempDir(), "data"),
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	trace := diagnostics.NewTrace()
	admitted := make(chan struct{})
	var once sync.Once
	trace.SetObserver(func(stage string) {
		if stage == diagnostics.StageEngineAdmission {
			once.Do(func() { close(admitted) })
		}
	})
	ctx, cancel := context.WithCancel(diagnostics.WithTrace(t.Context(), trace))

	block, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(ctx, QueryParams{Start: timeNow()})
		result <- err
	}()

	<-admitted
	time.Sleep(10 * time.Millisecond)
	cancel()
	err = <-result
	block()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ServiceLastSeen error = %v, want context canceled", err)
	}

	snapshot := trace.Snapshot()
	if snapshot.Stages[diagnostics.StageEngineAdmission].Count != 1 {
		t.Fatalf("admission timing = %+v", snapshot.Stages[diagnostics.StageEngineAdmission])
	}
	for _, stage := range []string{diagnostics.StageConnection, diagnostics.StageSQL, diagnostics.StageRows} {
		if snapshot.Stages[stage].Count != 0 {
			t.Fatalf("%s ran while request was blocked: %+v", stage, snapshot.Stages[stage])
		}
	}
	if engine.db.Stats().WaitCount != 0 {
		t.Fatalf("database pool recorded %d waits for engine-lock queueing", engine.db.Stats().WaitCount)
	}

	operation := engine.Diagnostics().Operations["service_discovery"]
	if operation.Cancellations != 1 || operation.Acquisitions != 0 {
		t.Fatalf("service discovery diagnostics = %+v", operation)
	}
	if operation.WaitDurationMS <= 0 {
		t.Fatalf("service discovery wait duration = %f, want nonzero", operation.WaitDurationMS)
	}
	read := engine.Diagnostics().Operations["read"]
	if read.WaitDurationMS <= 0 || read.Cancellations != 1 || read.Acquisitions != 0 {
		t.Fatalf("read admission diagnostics = %+v", read)
	}
	block, err = engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	indexResult := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
		indexResult <- err
	}()
	select {
	case err := <-indexResult:
		block()
		if err != nil {
			t.Fatalf("unbounded index lookup: %v", err)
		}
	case <-time.After(100 * time.Millisecond):
		block()
		t.Fatal("unbounded index lookup waited for unrelated DuckDB work")
	}
}

func TestMaintenanceReportsBlockedAndInitialAdmissionCancellation(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:           filepath.Join(t.TempDir(), "data"),
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	block, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := engine.RunMaintenance(ctx, timeNow())
		result <- err
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingExclusives == 1
	})
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked maintenance error = %v, want canceled", err)
	}
	block()

	preCanceled, preCancel := context.WithCancel(t.Context())
	preCancel()
	if _, err := engine.RunMaintenance(preCanceled, timeNow()); !errors.Is(err, context.Canceled) {
		t.Fatalf("initial maintenance admission = %v, want canceled", err)
	}

	operation := engine.Diagnostics().Operations["maintenance"]
	if operation.Acquisitions != 0 || operation.Errors != 2 || operation.Cancellations != 2 {
		t.Fatalf("maintenance diagnostics = %+v", operation)
	}
	if operation.WaitDurationMS <= 0 {
		t.Fatalf("maintenance wait duration = %f, want nonzero", operation.WaitDurationMS)
	}

}

func TestDuckLakeReportsFlushAndMaintenanceTiming(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:    filepath.Join(t.TempDir(), "data"),
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	if err := engine.FlushBatch(t.Context(), ingest.Batch{Logs: []ingest.LogRecord{{
		Timestamp:   timeNow(),
		ServiceName: "diagnostic-service",
		Body:        "ok",
	}}}); err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}
	if _, err := engine.RunMaintenance(t.Context(), timeNow()); err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}

	stats := engine.Diagnostics()
	for _, operation := range []string{"flush", "maintenance"} {
		got := stats.Operations[operation]
		if got.Acquisitions != 1 || got.HeldDurationMS < 0 || got.Errors != 0 {
			t.Fatalf("%s diagnostics = %+v", operation, got)
		}
	}
	if stats.Pool.Gauges.Open == 0 {
		t.Fatalf("pool diagnostics = %+v", stats.Pool)
	}
}

func timeNow() time.Time {
	return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
}
