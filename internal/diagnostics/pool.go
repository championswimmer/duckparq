package diagnostics

import (
	"database/sql"
	"time"
)

type PoolGauges struct {
	Open  int `json:"open"`
	InUse int `json:"in_use"`
	Idle  int `json:"idle"`
}

type PoolCumulative struct {
	WaitCount         int64   `json:"wait_count"`
	WaitDurationMS    float64 `json:"wait_duration_ms"`
	MaxIdleClosed     int64   `json:"max_idle_closed"`
	MaxIdleTimeClosed int64   `json:"max_idle_time_closed"`
	MaxLifetimeClosed int64   `json:"max_lifetime_closed"`
}

// PoolSnapshot separates point-in-time gauges from cumulative database/sql
// pool counters and from individual request timings.
type PoolSnapshot struct {
	Gauges     PoolGauges     `json:"gauges"`
	Cumulative PoolCumulative `json:"cumulative"`
}

func SnapshotPool(stats sql.DBStats) PoolSnapshot {
	return PoolSnapshot{
		Gauges: PoolGauges{
			Open:  stats.OpenConnections,
			InUse: stats.InUse,
			Idle:  stats.Idle,
		},
		Cumulative: PoolCumulative{
			WaitCount:         stats.WaitCount,
			WaitDurationMS:    float64(stats.WaitDuration) / float64(time.Millisecond),
			MaxIdleClosed:     stats.MaxIdleClosed,
			MaxIdleTimeClosed: stats.MaxIdleTimeClosed,
			MaxLifetimeClosed: stats.MaxLifetimeClosed,
		},
	}
}
