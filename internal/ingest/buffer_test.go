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
}
