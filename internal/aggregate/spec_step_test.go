package aggregate

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestPlanBucketStepCadenceAligned(t *testing.T) {
	now := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		duration time.Duration
		wantStep time.Duration
	}{
		{"1ms", time.Millisecond, time.Second},
		{"10s", 10 * time.Second, time.Second},
		{"100s", 100 * time.Second, time.Second},
		{"101s", 101 * time.Second, 2 * time.Second},
		{"15m", 15 * time.Minute, 10 * time.Second},
		{"30m", 30 * time.Minute, 30 * time.Second},
		{"1h", time.Hour, time.Minute},
		{"1h30s", time.Hour + 30*time.Second, time.Minute},
		{"2h", 2 * time.Hour, 2 * time.Minute},
		{"6h", 6 * time.Hour, 5 * time.Minute},
		{"12h", 12 * time.Hour, 10 * time.Minute},
		{"24h", 24 * time.Hour, 15 * time.Minute},
		{"7d", 7 * 24 * time.Hour, 2 * time.Hour},
		{"30d", 30 * 24 * time.Hour, 12 * time.Hour},
		{"100d", 100 * 24 * time.Hour, 24 * time.Hour},
		{"101d", 101 * 24 * time.Hour, 48 * time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := now.Add(-tc.duration)
			spec := Spec{
				Signal: "logs",
				Agg:    "count",
				Range:  json.RawMessage(fmt.Sprintf(`{"start":%q,"end":%q}`, start.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))),
			}
			plan, err := spec.Plan(now)
			if err != nil {
				t.Fatalf("Plan(%s): %v", tc.name, err)
			}
			if plan.Step != tc.wantStep {
				t.Fatalf("duration %s: step = %s, want %s", tc.duration, plan.Step, tc.wantStep)
			}
			if plan.Step%time.Second != 0 {
				t.Fatalf("duration %s: step %s is not whole seconds", tc.duration, plan.Step)
			}
			ts := plan.Result([]Bucket{{Name: "g", Index: 0, Value: 1}}, false).(Timeseries)
			if len(ts.Timestamps) == 0 || len(ts.Timestamps) > 100 {
				t.Fatalf("duration %s: timestamp count = %d, want in [1, 100]", tc.duration, len(ts.Timestamps))
			}
		})
	}
}
