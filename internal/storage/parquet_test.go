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
	mu      sync.Mutex
	objects map[string][]byte
	putErr  error
	onPut   func(key string)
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

	// Expect 2 trace partitions (hr=18, hr=19) + 1 log partition (hr=18) = 3 objects.
	if len(store.objects) != 3 {
		t.Fatalf("uploaded objects = %d, want 3 (keys: %v)", len(store.objects), keysOf(store.objects))
	}

	var hasTraceH18, hasTraceH19, hasLogH18 bool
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
		case strings.HasPrefix(k, "telemetry/traces/dt=2026-12-09/hr=19/") && strings.HasSuffix(k, ".parquet"):
			hasTraceH19 = true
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
	if !hasTraceH18 || !hasTraceH19 || !hasLogH18 {
		t.Fatalf("missing expected partition keys: %v", keysOf(store.objects))
	}

	// Only the hot span (>= cutoff) should remain in DuckDB.
	remSpans, err := engine.QuerySpans(ctx, QueryParams{})
	if err != nil {
		t.Fatalf("QuerySpans(): %v", err)
	}
	if len(remSpans) != 1 || remSpans[0].SpanID != "sp3" {
		t.Fatalf("remaining spans = %+v, want only sp3", remSpans)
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

	if err := flusher.FlushOnce(ctx, ts.Add(time.Minute)); err == nil {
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
	if err := flusher.FlushOnce(ctx, ts.Add(time.Minute)); err != nil {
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
	if err := flusher.FlushOnce(ctx, ts.Add(time.Minute)); err != nil {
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

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
