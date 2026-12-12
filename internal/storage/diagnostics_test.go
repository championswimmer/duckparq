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

func TestServiceLastSeenReportsAdmissionCancellationWithoutSQL(t *testing.T) {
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
		_, err := engine.ServiceLastSeen(ctx, QueryParams{})
		result <- err
	}()

	<-admitted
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
