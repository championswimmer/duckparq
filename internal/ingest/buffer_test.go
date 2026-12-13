package ingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type stubFlusher struct {
	mu      sync.Mutex
	batches []Batch
	fail    bool
}

type deadlineFlusher struct {
	deadline time.Time
}

func (f *deadlineFlusher) FlushBatch(ctx context.Context, _ Batch) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("shutdown flush has no deadline")
	}
	f.deadline = deadline
	return nil
}

func (f *stubFlusher) FlushBatch(_ context.Context, batch Batch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("flush failed")
	}
	f.batches = append(f.batches, batch)
	return nil
}

func TestBufferFlushAndRequeue(t *testing.T) {
	flusher := &stubFlusher{}
	buf := NewBuffer(10, time.Minute, flusher)

	buf.AddSpans(Span{TraceID: "t1", SpanID: "s1", ServiceName: "api"})
	buf.AddMetrics(MetricPoint{Name: "cpu", Value: 0.5, ServiceName: "api"})
	buf.AddLogs(LogRecord{Body: "hello", ServiceName: "api"})

	if buf.Len() != 3 {
		t.Fatalf("expected 3 buffered items, got %d", buf.Len())
	}

	// Simulate flush failure -> items should remain buffered
	flusher.fail = true
	if err := buf.Flush(context.Background()); err == nil {
		t.Fatal("expected error from failing flusher")
	}
	if buf.Len() != 3 {
		t.Fatalf("expected 3 items re-queued after error, got %d", buf.Len())
	}

	// Succeed on retry
	flusher.fail = false
	if err := buf.Flush(context.Background()); err != nil {
		t.Fatalf("unexpected flush error: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected empty buffer after flush, got %d", buf.Len())
	}
	if len(flusher.batches) != 1 || flusher.batches[0].Total() != 3 {
		t.Fatalf("unexpected flushed batches: %+v", flusher.batches)
	}
	stats := buf.Stats()
	if stats.FlushCount != 1 || stats.FlushRecords != 3 || stats.FlushAttempts != 2 || stats.FlushErrors != 1 || stats.FlushInProgress != 0 {
		t.Fatalf("unexpected flush diagnostics: %+v", stats)
	}
	if stats.FlushDurationMS < 0 || stats.LastFlushMS < 0 {
		t.Fatalf("invalid flush durations: %+v", stats)
	}
}

type canceledFlusher struct{}

func (canceledFlusher) FlushBatch(ctx context.Context, _ Batch) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestBufferReportsCanceledFlush(t *testing.T) {
	buf := NewBuffer(10, time.Minute, canceledFlusher{})
	buf.AddLogs(LogRecord{Body: "canceled", ServiceName: "api"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := buf.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush error = %v, want canceled", err)
	}
	stats := buf.Stats()
	if stats.FlushCount != 0 || stats.FlushRecords != 0 || stats.FlushAttempts != 1 || stats.FlushCanceled != 1 || stats.FlushErrors != 1 || stats.BufferedRecords != 1 {
		t.Fatalf("canceled flush diagnostics = %+v", stats)
	}
}

func TestBufferBackpressureAndStats(t *testing.T) {
	flusher := &stubFlusher{}
	buf := NewBufferWithMaxRecords(100, 3, time.Minute, flusher)

	if err := buf.TryAddSpans(
		Span{TraceID: "t1", SpanID: "s1", ServiceName: "api"},
		Span{TraceID: "t1", SpanID: "s2", ServiceName: "api"},
	); err != nil {
		t.Fatalf("TryAddSpans(2) unexpected error: %v", err)
	}
	if err := buf.TryAddMetrics(MetricPoint{Name: "cpu", Value: 0.5, ServiceName: "api"}); err != nil {
		t.Fatalf("TryAddMetrics(1) unexpected error: %v", err)
	}

	// Buffer now at 3/3 -> adding 1 log must be rejected with ErrBufferFull
	err := buf.TryAddLogs(LogRecord{Body: "drop-me", ServiceName: "api"})
	if !errors.Is(err, ErrBufferFull) {
		t.Fatalf("TryAddLogs on full buffer = %v, want ErrBufferFull", err)
	}

	stats := buf.Stats()
	if stats.AcceptedSpans != 2 || stats.AcceptedMetrics != 1 || stats.AcceptedLogs != 0 {
		t.Fatalf("unexpected accepted counters: %+v", stats)
	}
	if stats.DroppedRecords != 1 {
		t.Fatalf("DroppedRecords = %d, want 1", stats.DroppedRecords)
	}
	if stats.BufferedRecords != 3 || stats.MaxRecords != 3 {
		t.Fatalf("unexpected capacity stats: %+v", stats)
	}
	if stats.LastIngestAt == nil || stats.LastIngestAt.IsZero() {
		t.Fatalf("expected non-zero LastIngestAt, got %v", stats.LastIngestAt)
	}

	// Failing flush increments FlushErrors and preserves capacity bound
	flusher.fail = true
	if err := buf.Flush(context.Background()); err == nil {
		t.Fatal("expected flush error")
	}
	stats = buf.Stats()
	if stats.FlushErrors != 1 {
		t.Fatalf("FlushErrors = %d, want 1", stats.FlushErrors)
	}
	if buf.Len() != 3 {
		t.Fatalf("expected 3 records after requeue, got %d", buf.Len())
	}

	// Requeue cap: simulate concurrent arrivals while a batch fails flush
	flusher.fail = false
	batch := Batch{
		Spans: []Span{
			{TraceID: "t2", SpanID: "s3", ServiceName: "api"},
			{TraceID: "t2", SpanID: "s4", ServiceName: "api"},
		},
	}
	buf.requeue(batch)
	if buf.Len() > 3 {
		t.Fatalf("requeue exceeded maxRecords: got %d > 3", buf.Len())
	}
	if buf.Stats().DroppedRecords != 3 {
		t.Fatalf("DroppedRecords after requeue overflow = %d, want 3", buf.Stats().DroppedRecords)
	}
}

func TestBufferStartShutdownFlushIsBounded(t *testing.T) {
	flusher := &deadlineFlusher{}
	buf := NewBuffer(100, time.Hour, flusher)
	buf.AddLogs(LogRecord{Body: "shutdown"})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- buf.Start(ctx) }()
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown flush did not complete")
	}
	remaining := time.Until(flusher.deadline)
	if remaining <= 0 || remaining > 5*time.Second {
		t.Fatalf("shutdown flush deadline remaining = %v", remaining)
	}
}

func TestBufferRuntimeSettings(t *testing.T) {
	f := &stubFlusher{}
	b := NewBufferWithMaxRecords(100, 1000, time.Hour, f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = b.Start(ctx) }()

	b.AddLogs(LogRecord{Body: "a"})
	b.SetFlushInterval(10 * time.Millisecond)
	if b.FlushInterval() != 10*time.Millisecond {
		t.Fatalf("FlushInterval = %v", b.FlushInterval())
	}
	deadline := time.Now().Add(2 * time.Second)
	for b.Len() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("lowered flush interval did not take effect")
		}
		time.Sleep(5 * time.Millisecond)
	}

	b.SetLimits(0, 2)
	if err := b.TryAddLogs(LogRecord{}, LogRecord{}, LogRecord{}); !errors.Is(err, ErrBufferFull) {
		t.Fatalf("TryAddLogs over lowered max = %v, want ErrBufferFull", err)
	}
	if got := b.Stats().MaxRecords; got != 2 {
		t.Fatalf("MaxRecords = %d, want 2", got)
	}
}
