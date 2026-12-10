package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
)

func TestWidgetQueryLimits(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{CatalogPath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	now := time.Now().UTC().Truncate(time.Second)
	plan, err := (aggregate.Spec{Signal: "logs", Agg: "count", Range: []byte(`"1h"`)}).Plan(now)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the production limit against real rows without allocating a
	// large Go slice or depending on wall-clock query performance.
	_, err = engine.db.ExecContext(t.Context(), `INSERT INTO lake.logs
		(timestamp, service_name, severity, body, trace_id, span_id, attributes)
		SELECT ?, 'api', 'INFO', 'hello', '', '', '{}' FROM range(?)`, now.Add(-time.Minute), maxQueryRows+1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Aggregate(t.Context(), plan); !errors.Is(err, ErrQueryRowLimit) {
		t.Fatalf("row limit: %v", err)
	}
	if _, err := engine.QuerySuggestions(t.Context(), "logs", "", false, nil, plan.Start, plan.End); !errors.Is(err, ErrQueryRowLimit) {
		t.Fatalf("suggestions row limit: %v", err)
	}

	engine.mu.Lock()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err = engine.Aggregate(ctx, plan)
	engine.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued widget deadline: %v", err)
	}
	plan.Name = "absent"
	if _, err := engine.Aggregate(t.Context(), plan); err != nil {
		t.Fatalf("next query: %v", err)
	}
}
