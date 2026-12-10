package storage

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

func TestCompactedDayKeyAndSchedule(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	// 2026-12-10 02:00 IST -> 2026-12-09 20:30 UTC
	ts := time.Date(2026, 12, 10, 2, 0, 0, 0, ist)

	if got, want := DayPartitionPrefix("/telemetry/", ingest.SignalTraces, ts), "telemetry/traces/dt=2026-12-09/"; got != want {
		t.Fatalf("DayPartitionPrefix() = %q, want %q", got, want)
	}
	if got, want := CompactedDayKey("/telemetry/", ingest.SignalLogs, ts), "telemetry/logs/dt=2026-12-09/hr=all/day.parquet"; got != want {
		t.Fatalf("CompactedDayKey() = %q, want %q", got, want)
	}
	if got, want := CompactedDayKey("", ingest.SignalMetrics, ts), "metrics/dt=2026-12-09/hr=all/day.parquet"; got != want {
		t.Fatalf("CompactedDayKey(empty prefix) = %q, want %q", got, want)
	}

	if got, want := CompactionOffset(5*time.Minute, 5*time.Minute), 30*time.Minute; got != want {
		t.Fatalf("CompactionOffset(5m, 5m) = %v, want %v", got, want)
	}
	if got, want := CompactionOffset(45*time.Minute, 10*time.Minute), 60*time.Minute; got != want {
		t.Fatalf("CompactionOffset(45m, 10m) = %v, want %v", got, want)
	}

	before := time.Date(2026, 12, 10, 0, 29, 0, 0, time.UTC)
	if got, want := NextDailyCompactionTime(before, 30*time.Minute), time.Date(2026, 12, 10, 0, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextDailyCompactionTime(before) = %s, want %s", got, want)
	}
	atExact := time.Date(2026, 12, 10, 0, 30, 0, 0, time.UTC)
	if got, want := NextDailyCompactionTime(atExact, 30*time.Minute), time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("NextDailyCompactionTime(exact) = %s, want %s", got, want)
	}
}

func TestParquetCompactorMergesDaySortedAndDeletesSources(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	tmpRoot := t.TempDir()

	flusher := NewParquetFlusher(engine, store, "telemetry")
	flusher.SetExportGrace(5 * time.Minute)
	flusher.tempDir = tmpRoot

	compactor := NewParquetCompactor(store, "telemetry")
	compactor.SetExportGrace(5 * time.Minute)
	compactor.tempDir = tmpRoot

	// Seed rows on 2026-12-09 across multiple hours, plus a late arrival in hr=13
	// creating a second object in that hour, plus a closed hour on 2026-12-10.
	tH02 := time.Date(2026, 12, 9, 2, 15, 0, 0, time.UTC)
	tH13a := time.Date(2026, 12, 9, 13, 10, 0, 0, time.UTC)
	tH13b := time.Date(2026, 12, 9, 13, 45, 0, 0, time.UTC)
	tH23 := time.Date(2026, 12, 9, 23, 50, 0, 0, time.UTC)
	tNextDay := time.Date(2026, 12, 10, 0, 10, 0, 0, time.UTC)

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-23", SpanID: "sp-23", ServiceName: "svc", Name: "h23", StartTime: tH23, EndTime: tH23.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-02", SpanID: "sp-02", ServiceName: "svc", Name: "h02", StartTime: tH02, EndTime: tH02.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-13a", SpanID: "sp-13a", ServiceName: "svc", Name: "h13a", StartTime: tH13a, EndTime: tH13a.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "m.23", ServiceName: "svc", Type: "gauge", Timestamp: tH23, Value: 23},
			{Name: "m.02", ServiceName: "svc", Type: "gauge", Timestamp: tH02, Value: 2},
			{Name: "m.13a", ServiceName: "svc", Type: "gauge", Timestamp: tH13a, Value: 13},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tH23, ServiceName: "svc", Severity: "INFO", Body: "log-23"},
			{Timestamp: tH02, ServiceName: "svc", Severity: "INFO", Body: "log-02"},
			{Timestamp: tH13a, ServiceName: "svc", Severity: "INFO", Body: "log-13a"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch(initial): %v", err)
	}

	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 0, 15, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce(1): %v", err)
	}

	// Late arrival in hr=13 + row in today's closed hr=00 (2026-12-10).
	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-13b", SpanID: "sp-13b", ServiceName: "svc", Name: "h13b", StartTime: tH13b, EndTime: tH13b.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-next", SpanID: "sp-next", ServiceName: "svc", Name: "next", StartTime: tNextDay, EndTime: tNextDay.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "m.13b", ServiceName: "svc", Type: "gauge", Timestamp: tH13b, Value: 13.5},
			{Name: "m.next", ServiceName: "svc", Type: "gauge", Timestamp: tNextDay, Value: 100},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tH13b, ServiceName: "svc", Severity: "WARN", Body: "log-13b"},
			{Timestamp: tNextDay, ServiceName: "svc", Severity: "INFO", Body: "log-next"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch(late): %v", err)
	}

	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 1, 10, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce(2): %v", err)
	}

	// Before compaction: 4 files per signal for 2026-12-09 (hr=02, 2x hr=13, hr=23) + 1 per signal for 2026-12-10.
	if len(store.objects) != 15 {
		t.Fatalf("expected 15 pre-compaction objects, got %d: %v", len(store.objects), keysOf(store.objects))
	}

	// Run daily compaction at 2026-12-10 01:15 UTC -> compacts only 2026-12-09 (not today 2026-12-10).
	if err := compactor.CompactCompletedDays(ctx, time.Date(2026, 12, 10, 1, 15, 0, 0, time.UTC)); err != nil {
		t.Fatalf("CompactCompletedDays(): %v", err)
	}

	// Expected: 3 compacted day files (one per signal for 2026-12-09) + 3 untouched hourly files for 2026-12-10 = 6.
	if len(store.objects) != 6 {
		t.Fatalf("expected 6 post-compaction objects, got %d: %v", len(store.objects), keysOf(store.objects))
	}

	reader := openRawDuckDB(t, ":memory:")
	verifyDir := t.TempDir()
	for _, sig := range allSignals {
		dayKey := CompactedDayKey("telemetry", sig, tH02)
		data, ok := store.objects[dayKey]
		if !ok {
			t.Fatalf("missing compacted object %q (keys: %v)", dayKey, keysOf(store.objects))
		}
		if !bytes.HasPrefix(data, []byte("PAR1")) {
			t.Fatalf("compacted object %q missing PAR1 header", dayKey)
		}

		// Ensure no uncompacted hourly files remain for 2026-12-09, while 2026-12-10 hr=00 remains untouched.
		var hasNextDay bool
		for k := range store.objects {
			if strings.HasPrefix(k, DayPartitionPrefix("telemetry", sig, tH02)) && k != dayKey {
				t.Fatalf("expected hourly source object %q deleted after compaction", k)
			}
			if strings.HasPrefix(k, DayPartitionPrefix("telemetry", sig, tNextDay)+"hr=00/") {
				hasNextDay = true
			}
		}
		if !hasNextDay {
			t.Fatalf("expected current day 2026-12-10 %s hr=00 untouched", sig)
		}

		p := filepath.Join(verifyDir, string(sig)+".parquet")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write verify file: %v", err)
		}

		// Verify dt/hr partition columns are NOT baked into the Parquet schema itself.
		colRows, err := reader.QueryContext(ctx, "DESCRIBE SELECT * FROM read_parquet(?)", p)
		if err != nil {
			t.Fatalf("describe %s: %v", dayKey, err)
		}
		var colNames []string
		for colRows.Next() {
			var name, colType, null, key, def, extra sql.NullString
			if err := colRows.Scan(&name, &colType, &null, &key, &def, &extra); err != nil {
				_ = colRows.Close()
				t.Fatalf("scan describe %s: %v", dayKey, err)
			}
			colNames = append(colNames, name.String)
		}
		_ = colRows.Close()
		if slices.Contains(colNames, "dt") || slices.Contains(colNames, "hr") {
			t.Fatalf("compacted %s unexpectedly contains dt/hr columns: %v", dayKey, colNames)
		}

		// Verify exact count and ascending timestamp order.
		switch sig {
		case ingest.SignalTraces:
			rows, err := reader.QueryContext(ctx, "SELECT span_id FROM read_parquet(?)", p)
			if err != nil {
				t.Fatalf("read traces: %v", err)
			}
			var got []string
			for rows.Next() {
				var id string
				_ = rows.Scan(&id)
				got = append(got, id)
			}
			_ = rows.Close()
			if !slices.Equal(got, []string{"sp-02", "sp-13a", "sp-13b", "sp-23"}) {
				t.Fatalf("compacted traces order/rows = %v, want [sp-02 sp-13a sp-13b sp-23]", got)
			}
		case ingest.SignalMetrics:
			rows, err := reader.QueryContext(ctx, "SELECT name FROM read_parquet(?)", p)
			if err != nil {
				t.Fatalf("read metrics: %v", err)
			}
			var got []string
			for rows.Next() {
				var name string
				_ = rows.Scan(&name)
				got = append(got, name)
			}
			_ = rows.Close()
			if !slices.Equal(got, []string{"m.02", "m.13a", "m.13b", "m.23"}) {
				t.Fatalf("compacted metrics order/rows = %v, want [m.02 m.13a m.13b m.23]", got)
			}
		case ingest.SignalLogs:
			rows, err := reader.QueryContext(ctx, "SELECT body FROM read_parquet(?)", p)
			if err != nil {
				t.Fatalf("read logs: %v", err)
			}
			var got []string
			for rows.Next() {
				var body string
				_ = rows.Scan(&body)
				got = append(got, body)
			}
			_ = rows.Close()
			if !slices.Equal(got, []string{"log-02", "log-13a", "log-13b", "log-23"}) {
				t.Fatalf("compacted logs order/rows = %v, want [log-02 log-13a log-13b log-23]", got)
			}
		}
	}

	// Verify temp dir is clean.
	if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
		t.Fatalf("expected clean temp dir, got entries=%v err=%v", entries, err)
	}

	// Second compaction run must be an idempotent no-op (no PutObject or DeleteObject calls).
	puts, dels := 0, 0
	store.onPut = func(_ string) { puts++ }
	store.onDelete = func(_ string) { dels++ }
	if err := compactor.CompactCompletedDays(ctx, time.Date(2026, 12, 10, 1, 15, 0, 0, time.UTC)); err != nil {
		t.Fatalf("second CompactCompletedDays(): %v", err)
	}
	if puts != 0 || dels != 0 {
		t.Fatalf("expected idempotent no-op on second compaction, got puts=%d dels=%d", puts, dels)
	}
}

func TestParquetCompactorPreservesSourcesOnPutError(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	flusher := NewParquetFlusher(engine, store, "telemetry")
	compactor := NewParquetCompactor(store, "telemetry")

	t1 := time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
	if err := engine.InsertSpans(ctx, []ingest.Span{
		{TraceID: "t1", SpanID: "s1", ServiceName: "svc", Name: "op1", StartTime: t1, EndTime: t1.Add(time.Millisecond), DurationMs: 1},
		{TraceID: "t2", SpanID: "s2", ServiceName: "svc", Name: "op2", StartTime: t2, EndTime: t2.Add(time.Millisecond), DurationMs: 1},
	}); err != nil {
		t.Fatalf("InsertSpans: %v", err)
	}
	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce: %v", err)
	}
	if len(store.objects) != 2 {
		t.Fatalf("expected 2 hourly trace files, got %d", len(store.objects))
	}

	deleted := 0
	store.onDelete = func(_ string) { deleted++ }
	store.putErr = errors.New("s3 write denied")

	if err := compactor.CompactDay(ctx, t1); err == nil {
		t.Fatal("expected CompactDay to fail on PutObject error")
	}
	if deleted != 0 || len(store.objects) != 2 {
		t.Fatalf("source objects must not be deleted on PutObject failure: deleted=%d remaining=%v", deleted, keysOf(store.objects))
	}

	// Recover S3 and retry: compaction succeeds and deletes the 2 hourly source objects.
	store.putErr = nil
	if err := compactor.CompactDay(ctx, t1); err != nil {
		t.Fatalf("retry CompactDay: %v", err)
	}
	dayKey := CompactedDayKey("telemetry", ingest.SignalTraces, t1)
	if len(store.objects) != 1 {
		t.Fatalf("expected 1 compacted object after recovery, got %v", keysOf(store.objects))
	}
	if _, ok := store.objects[dayKey]; !ok {
		t.Fatalf("missing compacted object %q", dayKey)
	}
}

func TestParquetCompactorRecompactsLateArrivalAndPartialDeleteRecovery(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	flusher := NewParquetFlusher(engine, store, "telemetry")
	compactor := NewParquetCompactor(store, "telemetry")

	tH05 := time.Date(2026, 12, 9, 5, 10, 0, 0, time.UTC)
	tH23 := time.Date(2026, 12, 9, 23, 55, 0, 0, time.UTC)

	if err := engine.InsertSpans(ctx, []ingest.Span{
		{TraceID: "t5", SpanID: "s5", ServiceName: "svc", Name: "h05", StartTime: tH05, EndTime: tH05.Add(time.Millisecond), DurationMs: 1},
	}); err != nil {
		t.Fatalf("InsertSpans(1): %v", err)
	}
	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 0, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce(1): %v", err)
	}

	// Save a copy of the hr=05 object to re-inject after compaction (simulating interrupted delete).
	var leftoverKey string
	var leftoverBytes []byte
	for k, v := range store.objects {
		leftoverKey = k
		leftoverBytes = append([]byte(nil), v...)
	}

	if err := compactor.CompactDay(ctx, tH05); err != nil {
		t.Fatalf("CompactDay(1): %v", err)
	}

	// Simulate interrupted prior delete + late-arriving hr=23 row.
	store.objects[leftoverKey] = leftoverBytes
	if err := engine.InsertSpans(ctx, []ingest.Span{
		{TraceID: "t23", SpanID: "s23", ServiceName: "svc", Name: "late23", StartTime: tH23, EndTime: tH23.Add(time.Millisecond), DurationMs: 1},
	}); err != nil {
		t.Fatalf("InsertSpans(2): %v", err)
	}
	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce(2): %v", err)
	}

	if err := compactor.CompactDay(ctx, tH05); err != nil {
		t.Fatalf("CompactDay(2): %v", err)
	}

	dayKey := CompactedDayKey("telemetry", ingest.SignalTraces, tH05)
	if len(store.objects) != 1 {
		t.Fatalf("expected 1 compacted object, got %v", keysOf(store.objects))
	}

	tmp := filepath.Join(t.TempDir(), "day.parquet")
	if err := os.WriteFile(tmp, store.objects[dayKey], 0o600); err != nil {
		t.Fatalf("write day.parquet: %v", err)
	}
	reader := openRawDuckDB(t, ":memory:")
	rows, err := reader.QueryContext(ctx, "SELECT span_id FROM read_parquet(?)", tmp)
	if err != nil {
		t.Fatalf("read day.parquet: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var got []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		got = append(got, id)
	}
	if !slices.Equal(got, []string{"s5", "s23"}) {
		t.Fatalf("re-compacted span_ids = %v, want [s5 s23] (no duplicate s5)", got)
	}
}

func TestParquetCompactorRespectsExportGrace(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	flusher := NewParquetFlusher(engine, store, "telemetry")
	flusher.SetExportGrace(0)
	compactor := NewParquetCompactor(store, "telemetry")
	compactor.SetExportGrace(5 * time.Minute)

	tH23 := time.Date(2026, 12, 9, 23, 50, 0, 0, time.UTC)
	if err := engine.InsertSpans(ctx, []ingest.Span{
		{TraceID: "t23", SpanID: "s23", ServiceName: "svc", Name: "h23", StartTime: tH23, EndTime: tH23.Add(time.Millisecond), DurationMs: 1},
	}); err != nil {
		t.Fatalf("InsertSpans: %v", err)
	}
	if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("FlushOnce: %v", err)
	}

	// At 00:04 UTC with 5m grace, 2026-12-09 must NOT be compacted yet.
	if err := compactor.CompactCompletedDays(ctx, time.Date(2026, 12, 10, 0, 4, 0, 0, time.UTC)); err != nil {
		t.Fatalf("CompactCompletedDays(00:04): %v", err)
	}
	dayKey := CompactedDayKey("telemetry", ingest.SignalTraces, tH23)
	if _, ok := store.objects[dayKey]; ok {
		t.Fatalf("day %q compacted prematurely inside export grace", dayKey)
	}

	// At 00:05 UTC, 2026-12-09 is compacted.
	if err := compactor.CompactCompletedDays(ctx, time.Date(2026, 12, 10, 0, 5, 0, 0, time.UTC)); err != nil {
		t.Fatalf("CompactCompletedDays(00:05): %v", err)
	}
	if _, ok := store.objects[dayKey]; !ok {
		t.Fatalf("expected compacted object %q at 00:05 UTC", dayKey)
	}
}
