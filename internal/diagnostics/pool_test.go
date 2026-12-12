package diagnostics

import (
	"database/sql"
	"testing"
	"time"
)

func TestSnapshotPoolSeparatesGaugesAndCumulativeCounters(t *testing.T) {
	stats := sql.DBStats{
		OpenConnections:   4,
		InUse:             2,
		Idle:              2,
		WaitCount:         7,
		WaitDuration:      3 * time.Millisecond,
		MaxIdleClosed:     5,
		MaxIdleTimeClosed: 6,
		MaxLifetimeClosed: 8,
	}
	snapshot := SnapshotPool(stats)
	if snapshot.Gauges.Open != 4 || snapshot.Gauges.InUse != 2 || snapshot.Gauges.Idle != 2 {
		t.Fatalf("gauges = %+v", snapshot.Gauges)
	}
	if snapshot.Cumulative.WaitCount != 7 ||
		snapshot.Cumulative.WaitDurationMS != 3 ||
		snapshot.Cumulative.MaxIdleClosed != 5 ||
		snapshot.Cumulative.MaxIdleTimeClosed != 6 ||
		snapshot.Cumulative.MaxLifetimeClosed != 8 {
		t.Fatalf("cumulative = %+v", snapshot.Cumulative)
	}
}
