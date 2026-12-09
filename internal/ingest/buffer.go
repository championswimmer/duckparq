package ingest

import (
	"context"
	"sync"
	"time"
)

// Flusher persists a batch of buffered telemetry records (e.g., into DuckDB).
type Flusher interface {
	FlushBatch(ctx context.Context, batch Batch) error
}

// Buffer is a thread-safe in-memory staging buffer that absorbs telemetry
// writes and flushes batches on a schedule or when maxBatch is reached.
type Buffer struct {
	mu            sync.Mutex
	spans         []Span
	metrics       []MetricPoint
	logs          []LogRecord
	maxBatch      int
	flushInterval time.Duration
	flusher       Flusher
	notifyFlush   chan struct{}
}

// NewBuffer constructs a Buffer that flushes to flusher.
func NewBuffer(maxBatch int, flushInterval time.Duration, flusher Flusher) *Buffer {
	if maxBatch <= 0 {
		maxBatch = 5000
	}
	if flushInterval <= 0 {
		flushInterval = 5 * time.Second
	}
	return &Buffer{
		maxBatch:      maxBatch,
		flushInterval: flushInterval,
		flusher:       flusher,
		notifyFlush:   make(chan struct{}, 1),
	}
}

// AddSpans appends spans to the buffer and triggers a flush if the batch limit is reached.
func (b *Buffer) AddSpans(spans ...Span) {
	b.mu.Lock()
	b.spans = append(b.spans, spans...)
	shouldTrigger := b.totalLocked() >= b.maxBatch
	b.mu.Unlock()

	if shouldTrigger {
		b.triggerAsyncFlush()
	}
}

// AddMetrics appends metric points to the buffer.
func (b *Buffer) AddMetrics(metrics ...MetricPoint) {
	b.mu.Lock()
	b.metrics = append(b.metrics, metrics...)
	shouldTrigger := b.totalLocked() >= b.maxBatch
	b.mu.Unlock()

	if shouldTrigger {
		b.triggerAsyncFlush()
	}
}

// AddLogs appends log records to the buffer.
func (b *Buffer) AddLogs(logs ...LogRecord) {
	b.mu.Lock()
	b.logs = append(b.logs, logs...)
	shouldTrigger := b.totalLocked() >= b.maxBatch
	b.mu.Unlock()

	if shouldTrigger {
		b.triggerAsyncFlush()
	}
}

// Len returns the total number of currently buffered records.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalLocked()
}

// Start runs the periodic flush loop until ctx is cancelled, then performs a final flush.
func (b *Buffer) Start(ctx context.Context) error {
	ticker := time.NewTicker(b.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return b.Flush(flushCtx)
		case <-ticker.C:
			_ = b.Flush(ctx)
		case <-b.notifyFlush:
			_ = b.Flush(ctx)
		}
	}
}

// Flush drains all currently buffered records and forwards them to the Flusher.
// If the Flusher returns an error, the drained records are re-queued.
func (b *Buffer) Flush(ctx context.Context) error {
	batch := b.drain()
	if batch.Total() == 0 || b.flusher == nil {
		return nil
	}

	if err := b.flusher.FlushBatch(ctx, batch); err != nil {
		b.requeue(batch)
		return err
	}
	return nil
}

func (b *Buffer) drain() Batch {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.totalLocked() == 0 {
		return Batch{}
	}
	batch := Batch{
		Spans:   b.spans,
		Metrics: b.metrics,
		Logs:    b.logs,
	}
	b.spans = nil
	b.metrics = nil
	b.logs = nil
	return batch
}

func (b *Buffer) requeue(batch Batch) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.spans = append(batch.Spans, b.spans...)
	b.metrics = append(batch.Metrics, b.metrics...)
	b.logs = append(batch.Logs, b.logs...)
}

func (b *Buffer) totalLocked() int {
	return len(b.spans) + len(b.metrics) + len(b.logs)
}

func (b *Buffer) triggerAsyncFlush() {
	select {
	case b.notifyFlush <- struct{}{}:
	default:
	}
}
