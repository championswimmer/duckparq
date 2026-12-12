package diagnostics

import (
	"database/sql"
	"time"
)

// PoolSnapshot reports cumulative database/sql pool counters separately from
// individual request timings.
type PoolSnapshot struct {
	Scope             string  `json:"scope"`
	Open              int     `json:"open"`
	InUse             int     `json:"in_use"`
	Idle              int     `json:"idle"`
	WaitCount         int64   `json:"wait_count"`
	WaitDurationMS    float64 `json:"wait_duration_ms"`
	MaxIdleClosed     int64   `json:"max_idle_closed"`
	MaxIdleTimeClosed int64   `json:"max_idle_time_closed"`
	MaxLifetimeClosed int64   `json:"max_lifetime_closed"`
}

func SnapshotPool(stats sql.DBStats) PoolSnapshot {
	return PoolSnapshot{
		Scope:             "cumulative",
		Open:              stats.OpenConnections,
		InUse:             stats.InUse,
		Idle:              stats.Idle,
		WaitCount:         stats.WaitCount,
		WaitDurationMS:    float64(stats.WaitDuration) / float64(time.Millisecond),
		MaxIdleClosed:     stats.MaxIdleClosed,
		MaxIdleTimeClosed: stats.MaxIdleTimeClosed,
		MaxLifetimeClosed: stats.MaxLifetimeClosed,
	}
}
