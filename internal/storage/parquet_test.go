package storage

import (
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestPartitionKey(t *testing.T) {
	loc := time.FixedZone("IST", 5*3600+30*60)
	ts := time.Date(2026, 12, 9, 23, 45, 0, 0, loc) // UTC: 2026-12-09 18:15

	got := PartitionKey("/telemetry/", ingest.SignalTraces, ts, "batch01")
	want := "telemetry/traces/dt=2026-12-09/hr=18/batch01.parquet"
	if got != want {
		t.Fatalf("PartitionKey() = %q, want %q", got, want)
	}

	gotNoPrefix := PartitionKey("", ingest.SignalMetrics, ts, "m1.parquet")
	wantNoPrefix := "metrics/dt=2026-12-09/hr=18/m1.parquet"
	if gotNoPrefix != wantNoPrefix {
		t.Fatalf("PartitionKey(no prefix) = %q, want %q", gotNoPrefix, wantNoPrefix)
	}
}
