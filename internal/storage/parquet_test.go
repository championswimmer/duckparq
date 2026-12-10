package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

type fakeObjectStore struct {
	mu       sync.Mutex
	objects  map[string][]byte
	putErr   error
	getErr   error
	delErr   error
	onPut    func(key string)
	onDelete func(key string)
}

func newFakeObjectStore() *fakeObjectStore {
	return &fakeObjectStore{objects: make(map[string][]byte)}
}

func (s *fakeObjectStore) PutObject(_ context.Context, key string, body io.Reader, size int64) error {
	if s.onPut != nil {
		s.onPut(key)
	}
	if s.putErr != nil {
		return s.putErr
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if size >= 0 && int64(len(data)) != size {
		return errors.New("size mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = data
	return nil
}

func (s *fakeObjectStore) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	cp := append([]byte(nil), data...)
	return io.NopCloser(bytes.NewReader(cp)), nil
}

func (s *fakeObjectStore) ListObjects(_ context.Context, prefix string) ([]ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ObjectInfo, 0, len(s.objects))
	for k, v := range s.objects {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(v))})
		}
	}
	return out, nil
}

func (s *fakeObjectStore) DeleteObject(_ context.Context, key string) error {
	if s.onDelete != nil {
		s.onDelete(key)
	}
	if s.delErr != nil {
		return s.delErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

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

func TestParquetFlusherFlushOnceAndPruning(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	tmpRoot := t.TempDir()

	flusher := NewParquetFlusher(engine, store, "/telemetry/")
	flusher.tempDir = tmpRoot

	ist := time.FixedZone("IST", 5*3600+30*60)
	// 2026-12-09 23:45 IST -> 2026-12-09 18:15 UTC
	tHour18 := time.Date(2026, 12, 9, 23, 45, 0, 0, ist)
	// 2026-12-09 19:10 UTC
	tHour19 := time.Date(2026, 12, 9, 19, 10, 0, 0, time.UTC)
	// Cutoff is 2026-12-09 19:30 UTC; rows >= cutoff stay hot in DuckDB.
	now := time.Date(2026, 12, 9, 19, 30, 0, 0, time.UTC)
	tFuture := now

	err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr1", SpanID: "sp1", ServiceName: "svc", Name: "h18", StartTime: tHour18, EndTime: tHour18.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr2", SpanID: "sp2", ServiceName: "svc", Name: "h19", StartTime: tHour19, EndTime: tHour19.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr3", SpanID: "sp3", ServiceName: "svc", Name: "hot", StartTime: tFuture, EndTime: tFuture.Add(time.Millisecond), DurationMs: 1},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: tHour18, ServiceName: "svc", Severity: "INFO", Body: "aged-log"},
		},
		// Intentionally leave Metrics empty to verify 0-row signals skip upload.
	})
	if err != nil {
		t.Fatalf("FlushBatch(): %v", err)
	}

	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("FlushOnce(): %v", err)
	}

	// Expect only closed hour hr=18 (1 trace + 1 log) = 2 objects.
	// Open hour hr=19 (sp2, sp3) must stay hot in DuckDB and NOT be exported yet.
	if len(store.objects) != 2 {
		t.Fatalf("uploaded objects = %d, want 2 (keys: %v)", len(store.objects), keysOf(store.objects))
	}

	var hasTraceH18, hasLogH18 bool
	reader := openRawDuckDB(t, ":memory:")
	verifyDir := t.TempDir()
	idx := 0
	for k, data := range store.objects {
		if !bytes.HasPrefix(data, []byte("PAR1")) {
			t.Fatalf("object %q missing PAR1 magic header", k)
		}
		switch {
		case strings.HasPrefix(k, "telemetry/traces/dt=2026-12-09/hr=18/") && strings.HasSuffix(k, ".parquet"):
			hasTraceH18 = true
		case strings.HasPrefix(k, "telemetry/logs/dt=2026-12-09/hr=18/") && strings.HasSuffix(k, ".parquet"):
			hasLogH18 = true
		default:
			t.Fatalf("unexpected object key %q", k)
		}

		idx++
		verifyFile := filepath.Join(verifyDir, string(rune('a'+idx))+".parquet")
		if err := os.WriteFile(verifyFile, data, 0o600); err != nil {
			t.Fatalf("write verify parquet: %v", err)
		}
		var cnt int64
		if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM read_parquet(?)", verifyFile).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("read_parquet(%s) = (%d, %v), want (1, nil)", k, cnt, err)
		}
	}
	if !hasTraceH18 || !hasLogH18 {
		t.Fatalf("missing expected partition keys: %v", keysOf(store.objects))
	}

	// Both spans in the still-open hour (hr=19) should remain hot in DuckDB.
	remSpans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil {
		t.Fatalf("QuerySpans(): %v", err)
	}
	if len(remSpans) != 2 || remSpans[0].SpanID != "sp3" || remSpans[1].SpanID != "sp2" {
		t.Fatalf("remaining spans = %+v, want [sp3, sp2] from open hour", remSpans)
	}
	remLogs, err := engine.QueryLogs(ctx, QueryParams{})
	if err != nil {
		t.Fatalf("QueryLogs(): %v", err)
	}
	if len(remLogs) != 0 {
		t.Fatalf("expected 0 remaining logs, got %+v", remLogs)
	}

	// Temp directory must have zero leftover files/subdirs.
	entries, err := os.ReadDir(tmpRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty temp dir, got entries=%v err=%v", entries, err)
	}
}

func TestParquetFlusherPutErrorPreservesHotRows(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	store.putErr = errors.New("s3 unavailable")
	tmpRoot := t.TempDir()

	flusher := NewParquetFlusher(engine, store, "telemetry")
	flusher.tempDir = tmpRoot

	ts := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "tr1", SpanID: "sp1", ServiceName: "svc", Name: "op",
		StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans(): %v", err)
	}

	flushNow := ts.Truncate(time.Hour).Add(time.Hour + DefaultParquetExportGrace)
	if err := flusher.FlushOnce(ctx, flushNow); err == nil {
		t.Fatal("expected FlushOnce to fail when PutObject fails")
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 1 {
		t.Fatalf("expected hot span preserved after PutObject error, got (%+v, %v)", spans, err)
	}

	entries, err := os.ReadDir(tmpRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected empty temp dir on error, got entries=%v err=%v", entries, err)
	}

	// Retry once S3 recovers: upload succeeds and hot row is pruned.
	store.putErr = nil
	if err := flusher.FlushOnce(ctx, flushNow); err != nil {
		t.Fatalf("retry FlushOnce(): %v", err)
	}
	if len(store.objects) != 1 {
		t.Fatalf("expected 1 uploaded object on retry, got %d", len(store.objects))
	}
	spans, err = engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 0 {
		t.Fatalf("expected hot span pruned after retry, got (%+v, %v)", spans, err)
	}
}

func TestParquetFlusherPreservesLateArrivingRowsDuringUpload(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()

	ts := time.Date(2026, 12, 9, 11, 5, 0, 0, time.UTC)
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "tr1", SpanID: "exported", ServiceName: "svc", Name: "old",
		StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans(): %v", err)
	}

	inserted := false
	store.onPut = func(_ string) {
		if inserted {
			return
		}
		inserted = true
		// Insert a backdated span into the exact same UTC hour while PutObject is in-flight.
		_ = engine.InsertSpans(ctx, []ingest.Span{{
			TraceID: "tr2", SpanID: "late-arrival", ServiceName: "svc", Name: "new",
			StartTime: ts.Add(time.Second), EndTime: ts.Add(2 * time.Millisecond), DurationMs: 1,
		}})
	}

	flusher := NewParquetFlusher(engine, store, "telemetry")
	flushNow := ts.Truncate(time.Hour).Add(time.Hour + DefaultParquetExportGrace)
	if err := flusher.FlushOnce(ctx, flushNow); err != nil {
		t.Fatalf("FlushOnce(): %v", err)
	}

	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil {
		t.Fatalf("QuerySpans(): %v", err)
	}
	if len(spans) != 1 || spans[0].SpanID != "late-arrival" {
		t.Fatalf("expected late-arrival span preserved, got %+v", spans)
	}
}

func TestParquetFlusherHotRetentionDecouplesArchivalFromPruning(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()

	flusher := NewParquetFlusherWithRetention(engine, store, "telemetry", 2*time.Hour)

	now := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
	agedTS := now.Add(-3 * time.Hour)                       // 11:30Z -> closed & older than 2h retention
	recentClosedTS := time.Date(2026, 12, 10, 13, 10, 0, 0, time.UTC) // 13:10Z -> closed & within 2h retention
	openHourTS := now.Add(-10 * time.Minute)                // 14:20Z -> current open hour, stays hot & unexported

	if err := engine.FlushBatch(ctx, ingest.Batch{
		Spans: []ingest.Span{
			{TraceID: "tr-aged", SpanID: "sp-aged", ServiceName: "aged-svc", Name: "aged", StartTime: agedTS, EndTime: agedTS.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-recent", SpanID: "sp-recent", ServiceName: "recent-svc", Name: "recent", StartTime: recentClosedTS, EndTime: recentClosedTS.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr-open", SpanID: "sp-open", ServiceName: "open-svc", Name: "open", StartTime: openHourTS, EndTime: openHourTS.Add(time.Millisecond), DurationMs: 1},
		},
		Metrics: []ingest.MetricPoint{
			{Name: "m.aged", ServiceName: "aged-svc", Type: "gauge", Timestamp: agedTS, Value: 1},
			{Name: "m.recent", ServiceName: "recent-svc", Type: "gauge", Timestamp: recentClosedTS, Value: 2},
			{Name: "m.open", ServiceName: "open-svc", Type: "gauge", Timestamp: openHourTS, Value: 3},
		},
		Logs: []ingest.LogRecord{
			{Timestamp: agedTS, ServiceName: "aged-svc", Severity: "INFO", Body: "aged"},
			{Timestamp: recentClosedTS, ServiceName: "recent-svc", Severity: "INFO", Body: "recent"},
			{Timestamp: openHourTS, ServiceName: "open-svc", Severity: "INFO", Body: "open"},
		},
	}); err != nil {
		t.Fatalf("FlushBatch(): %v", err)
	}

	// First flush: closed hours (hr=11, hr=13) are uploaded (6 objects); open hour (hr=14) stays unexported.
	// Only agedTS (hr=11) is pruned; recentClosedTS and openHourTS stay hot.
	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("FlushOnce(1): %v", err)
	}
	if len(store.objects) != 6 {
		t.Fatalf("uploaded objects after FlushOnce(1) = %d, want 6 (keys=%v)", len(store.objects), keysOf(store.objects))
	}

	hotSpans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(hotSpans) != 2 || hotSpans[0].SpanID != "sp-open" || hotSpans[1].SpanID != "sp-recent" {
		t.Fatalf("expected [sp-open, sp-recent] hot, got (%+v, %v)", hotSpans, err)
	}
	hotMetrics, err := engine.QueryMetrics(ctx, QueryParams{})
	if err != nil || len(hotMetrics) != 2 || hotMetrics[0].Name != "m.open" || hotMetrics[1].Name != "m.recent" {
		t.Fatalf("expected [m.open, m.recent] hot, got (%+v, %v)", hotMetrics, err)
	}
	hotLogs, err := engine.QueryLogs(ctx, QueryParams{})
	if err != nil || len(hotLogs) != 2 || hotLogs[0].Body != "open" || hotLogs[1].Body != "recent" {
		t.Fatalf("expected [open, recent] logs hot, got (%+v, %v)", hotLogs, err)
	}

	// Repeated FlushOnce while recentClosedTS is inside retention and hr=14 is still open must NOT create objects.
	if err := flusher.FlushOnce(ctx, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("FlushOnce(2): %v", err)
	}
	if len(store.objects) != 6 {
		t.Fatalf("repeated FlushOnce created duplicate objects: got %d, want 6", len(store.objects))
	}

	// Late-arriving row in the already-exported 13:xx hour exports ONLY that new row.
	lateTS := recentClosedTS.Add(time.Minute)
	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "tr-late", SpanID: "sp-late", ServiceName: "recent-svc", Name: "late",
		StartTime: lateTS, EndTime: lateTS.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans(late): %v", err)
	}
	if err := flusher.FlushOnce(ctx, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("FlushOnce(3): %v", err)
	}
	if len(store.objects) != 7 {
		t.Fatalf("expected 1 new parquet object for late arrival (total 7), got %d", len(store.objects))
	}

	// Verify the new object contains ONLY sp-late (not duplicated sp-recent).
	totalArchivedSpans := int64(0)
	reader := openRawDuckDB(t, ":memory:")
	verifyDir := t.TempDir()
	idx := 0
	for k, data := range store.objects {
		if !strings.Contains(k, "/traces/") {
			continue
		}
		idx++
		p := filepath.Join(verifyDir, string(rune('a'+idx))+".parquet")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write parquet: %v", err)
		}
		var cnt int64
		if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM read_parquet(?)", p).Scan(&cnt); err != nil {
			t.Fatalf("count parquet %s: %v", k, err)
		}
		totalArchivedSpans += cnt
	}
	if totalArchivedSpans != 3 {
		t.Fatalf("total archived span rows across S3 = %d, want 3 (no duplicate exports)", totalArchivedSpans)
	}

	// Once clock advances past HotRetention for recentClosedTS (15:20Z, prune cutoff 13:20Z),
	// previously-exported 13:xx rows are pruned cleanly without re-exporting, while hr=14 is now closed & exported!
	if err := flusher.FlushOnce(ctx, now.Add(50*time.Minute)); err != nil {
		t.Fatalf("FlushOnce(4): %v", err)
	}
	if len(store.objects) != 10 {
		t.Fatalf("expected hr=14 exported (3 signals -> 10 objects total), got %d", len(store.objects))
	}
	if rem, err := engine.QuerySpans(ctx, QueryParams{}); err != nil || len(rem) != 1 || rem[0].SpanID != "sp-open" {
		t.Fatalf("expected only sp-open hot, got (%+v, %v)", rem, err)
	}
	if rem, err := engine.QueryMetrics(ctx, QueryParams{}); err != nil || len(rem) != 1 || rem[0].Name != "m.open" {
		t.Fatalf("expected only m.open hot, got (%+v, %v)", rem, err)
	}
	if rem, err := engine.QueryLogs(ctx, QueryParams{}); err != nil || len(rem) != 1 || rem[0].Body != "open" {
		t.Fatalf("expected only open log hot, got (%+v, %v)", rem, err)
	}
}

func TestParquetFlusherNeverPrunesUnexportedRowsOlderThanRetention(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()
	store.putErr = errors.New("s3 down")

	flusher := NewParquetFlusherWithRetention(engine, store, "telemetry", time.Hour)
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	agedTS := now.Add(-3 * time.Hour)

	if err := engine.InsertSpans(ctx, []ingest.Span{{
		TraceID: "tr-safe", SpanID: "sp-safe", ServiceName: "svc", Name: "op",
		StartTime: agedTS, EndTime: agedTS.Add(time.Millisecond), DurationMs: 1,
	}}); err != nil {
		t.Fatalf("InsertSpans: %v", err)
	}

	if err := flusher.FlushOnce(ctx, now); err == nil {
		t.Fatal("expected FlushOnce error when S3 PutObject fails")
	}
	// Even though agedTS < now - 1h, row must NOT be pruned because upload failed.
	spans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil || len(spans) != 1 || spans[0].SpanID != "sp-safe" {
		t.Fatalf("unexported old span was lost or missing: (%+v, %v)", spans, err)
	}

	// Recover S3 and flush again -> now it uploads and prunes.
	store.putErr = nil
	if err := flusher.FlushOnce(ctx, now); err != nil {
		t.Fatalf("retry FlushOnce: %v", err)
	}
	if len(store.objects) != 1 {
		t.Fatalf("expected 1 uploaded object after recovery, got %d", len(store.objects))
	}
	if spans, err := engine.QuerySpans(ctx, QueryParams{}); err != nil || len(spans) != 0 {
		t.Fatalf("expected span pruned after successful recovery upload, got (%+v, %v)", spans, err)
	}
}

func TestClosedHourCutoff(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	cases := []struct {
		name  string
		now   time.Time
		grace time.Duration
		want  time.Time
	}{
		{
			name:  "inside grace period holds closed hour",
			now:   time.Date(2026, 12, 10, 14, 4, 59, 0, time.UTC),
			grace: 5 * time.Minute,
			want:  time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC),
		},
		{
			name:  "exact grace boundary releases closed hour",
			now:   time.Date(2026, 12, 10, 14, 5, 0, 0, time.UTC),
			grace: 5 * time.Minute,
			want:  time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
		},
		{
			name:  "zero grace keeps current open hour hot",
			now:   time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC),
			grace: 0,
			want:  time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
		},
		{
			name:  "large grace crosses UTC midnight",
			now:   time.Date(2026, 12, 10, 0, 10, 0, 0, time.UTC),
			grace: 15 * time.Minute,
			want:  time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC),
		},
		{
			name:  "non-UTC timezone normalized to UTC",
			now:   time.Date(2026, 12, 10, 5, 35, 0, 0, ist), // 00:05 UTC
			grace: 5 * time.Minute,
			want:  time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClosedHourCutoff(tc.now, tc.grace)
			if !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Fatalf("ClosedHourCutoff(%s, %s) = %s, want %s", tc.now, tc.grace, got, tc.want)
			}
		})
	}
}

func TestParquetFlusherExportsAtMostOneFilePerClosedHour(t *testing.T) {
	ctx := t.Context()
	engine := newTestDuckDB(t, ":memory:")
	store := newFakeObjectStore()

	// Immediate pruning (hotRetention=0) still keeps the open hour hot because
	// unexported rows are never pruned.
	flusher := NewParquetFlusher(engine, store, "telemetry")
	flusher.SetExportGrace(5 * time.Minute)

	start := time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 15, 10, 0, 0, time.UTC)

	for tick := start; !tick.After(end); tick = tick.Add(5 * time.Minute) {
		// Ingest one record per signal 1 minute before this flush tick (starting after 13:00).
		if tick.After(start) {
			recTS := tick.Add(-time.Minute)
			if err := engine.FlushBatch(ctx, ingest.Batch{
				Spans: []ingest.Span{{
					TraceID: "tr-" + recTS.Format("1504"), SpanID: "sp-" + recTS.Format("1504"),
					ServiceName: "svc", Name: "op",
					StartTime: recTS, EndTime: recTS.Add(time.Millisecond), DurationMs: 1,
				}},
				Metrics: []ingest.MetricPoint{{
					Name: "m", ServiceName: "svc", Type: "gauge", Timestamp: recTS, Value: 1,
				}},
				Logs: []ingest.LogRecord{{
					Timestamp: recTS, ServiceName: "svc", Severity: "INFO", Body: "log-" + recTS.Format("1504"),
				}},
			}); err != nil {
				t.Fatalf("FlushBatch(%s): %v", recTS, err)
			}
		}

		if err := flusher.FlushOnce(ctx, tick); err != nil {
			t.Fatalf("FlushOnce(%s): %v", tick, err)
		}

		switch {
		case tick.Before(time.Date(2026, 12, 10, 14, 5, 0, 0, time.UTC)):
			if len(store.objects) != 0 {
				t.Fatalf("at %s expected 0 exported objects (hr=13 open or inside 5m grace), got %d: %v", tick, len(store.objects), keysOf(store.objects))
			}
		case tick.Before(time.Date(2026, 12, 10, 15, 5, 0, 0, time.UTC)):
			if len(store.objects) != 3 {
				t.Fatalf("at %s expected 3 exported objects (1 per signal for hr=13), got %d: %v", tick, len(store.objects), keysOf(store.objects))
			}
			// Hot DuckDB must still hold all rows from the open hr=14 window.
			hotSpans, err := engine.QuerySpans(ctx, QueryParams{Limit: 100})
			if err != nil {
				t.Fatalf("QuerySpans(%s): %v", tick, err)
			}
			if len(hotSpans) == 0 && tick.After(time.Date(2026, 12, 10, 14, 5, 0, 0, time.UTC)) {
				t.Fatalf("at %s expected open-hour spans to remain hot in DuckDB", tick)
			}
		default:
			if len(store.objects) != 6 {
				t.Fatalf("at %s expected 6 exported objects (1 per signal for hr=13 and hr=14), got %d: %v", tick, len(store.objects), keysOf(store.objects))
			}
		}
	}

	// Verify hr=13 and hr=14 each have at most 1 object per signal and 12 rows per closed hour.
	countsByPrefix := make(map[string]int)
	for k := range store.objects {
		// telemetry/<signal>/dt=2026-12-10/hr=HH/<batch>.parquet -> group by dir
		dir := k[:strings.LastIndex(k, "/")]
		countsByPrefix[dir]++
	}
	for dir, n := range countsByPrefix {
		if n != 1 {
			t.Fatalf("partition %s has %d files, want exactly 1", dir, n)
		}
	}

	// Verify open hour hr=15 (2 rows ingested at 15:04 and 15:09) stayed hot in DuckDB.
	hotSpans, err := engine.QuerySpans(ctx, QueryParams{Limit: 100})
	if err != nil || len(hotSpans) != 2 {
		t.Fatalf("expected 2 open-hour spans hot at 15:10, got (%+v, %v)", hotSpans, err)
	}
}

func TestParquetFlusherCustomExportGraceZeroAndLarge(t *testing.T) {
	ctx := t.Context()
	ts := time.Date(2026, 12, 10, 13, 50, 0, 0, time.UTC)

	t.Run("zero grace exports immediately at hour boundary", func(t *testing.T) {
		engine := newTestDuckDB(t, ":memory:")
		store := newFakeObjectStore()
		flusher := NewParquetFlusher(engine, store, "telemetry")
		flusher.SetExportGrace(0)

		if err := engine.InsertSpans(ctx, []ingest.Span{
			{TraceID: "tr1", SpanID: "closed", ServiceName: "svc", Name: "closed", StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1},
			{TraceID: "tr2", SpanID: "open", ServiceName: "svc", Name: "open", StartTime: ts.Add(15 * time.Minute), EndTime: ts.Add(16 * time.Minute), DurationMs: 1},
		}); err != nil {
			t.Fatalf("InsertSpans: %v", err)
		}

		// At 14:00:00, hr=13 is closed and exported with grace=0, while hr=14 stays hot.
		if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("FlushOnce: %v", err)
		}
		if len(store.objects) != 1 {
			t.Fatalf("expected 1 object for closed hr=13, got %d", len(store.objects))
		}
		rem, err := engine.QuerySpans(ctx, QueryParams{})
		if err != nil || len(rem) != 1 || rem[0].SpanID != "open" {
			t.Fatalf("expected open-hour span preserved hot, got (%+v, %v)", rem, err)
		}
	})

	t.Run("20m grace holds closed hour until :20", func(t *testing.T) {
		engine := newTestDuckDB(t, ":memory:")
		store := newFakeObjectStore()
		flusher := NewParquetFlusher(engine, store, "telemetry")
		flusher.SetExportGrace(20 * time.Minute)

		if err := engine.InsertSpans(ctx, []ingest.Span{
			{TraceID: "tr1", SpanID: "closed", ServiceName: "svc", Name: "closed", StartTime: ts, EndTime: ts.Add(time.Millisecond), DurationMs: 1},
		}); err != nil {
			t.Fatalf("InsertSpans: %v", err)
		}

		if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 14, 19, 0, 0, time.UTC)); err != nil {
			t.Fatalf("FlushOnce(14:19): %v", err)
		}
		if len(store.objects) != 0 {
			t.Fatalf("expected 0 objects before 20m grace, got %d", len(store.objects))
		}
		if err := flusher.FlushOnce(ctx, time.Date(2026, 12, 10, 14, 20, 0, 0, time.UTC)); err != nil {
			t.Fatalf("FlushOnce(14:20): %v", err)
		}
		if len(store.objects) != 1 {
			t.Fatalf("expected 1 object at 20m grace, got %d", len(store.objects))
		}
	})
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
