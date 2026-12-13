package ingest

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultBufferMaxRecords is the default upper bound on buffered records before
// backpressure rejects incoming batches with ErrBufferFull.
const DefaultBufferMaxRecords = 100000

// ErrBufferFull indicates that accepting a batch would exceed the buffer's
// configured maximum record capacity.
var ErrBufferFull = errors.New("ingest buffer capacity exceeded")

// Flusher persists a batch of buffered telemetry records (e.g., into DuckDB).
type Flusher interface {
	FlushBatch(ctx context.Context, batch Batch) error
}

// Stats captures atomic ingest and flush counters for observability.
type Stats struct {
	AcceptedSpans   uint64     `json:"accepted_spans"`
	AcceptedMetrics uint64     `json:"accepted_metrics"`
	AcceptedLogs    uint64     `json:"accepted_logs"`
	DroppedRecords  uint64     `json:"dropped_records"`
	FlushErrors     uint64     `json:"flush_errors"`
	FlushAttempts   uint64     `json:"flush_attempts"`
	BufferedRecords int        `json:"buffered_records"`
	MaxRecords      int        `json:"max_records"`
	LastIngestAt    *time.Time `json:"last_ingest_at,omitempty"`
	FlushCount      uint64     `json:"flush_count"`
	FlushRecords    uint64     `json:"flush_records"`
	FlushDurationMS float64    `json:"flush_duration_ms"`
	LastFlushMS     float64    `json:"last_flush_ms"`
	FlushInProgress int64      `json:"flush_in_progress"`
	FlushCanceled   uint64     `json:"flush_canceled"`
}

// Buffer is a thread-safe in-memory staging buffer that absorbs telemetry
// writes and flushes batches on a schedule or when maxBatch is reached.
type Buffer struct {
	mu            sync.Mutex
	spans         []Span
	metrics       []MetricPoint
	logs          []LogRecord
	maxBatch      int
	maxRecords    int
	flushInterval atomic.Int64 // nanoseconds
	flusher       Flusher
	notifyFlush   chan struct{}
	intervalReset chan struct{}

	acceptedSpans      atomic.Uint64
	acceptedMetrics    atomic.Uint64
	acceptedLogs       atomic.Uint64
	droppedRecords     atomic.Uint64
	flushErrors        atomic.Uint64
	flushAttempts      atomic.Uint64
	lastIngestUnixNano atomic.Int64
	flushCount         atomic.Uint64
	flushRecords       atomic.Uint64
	flushDurationNano  atomic.Int64
	lastFlushNano      atomic.Int64
	flushInProgress    atomic.Int64
	flushCanceled      atomic.Uint64
}

// NewBuffer constructs a Buffer that flushes to flusher with DefaultBufferMaxRecords capacity.
func NewBuffer(maxBatch int, flushInterval time.Duration, flusher Flusher) *Buffer {
	return NewBufferWithMaxRecords(maxBatch, DefaultBufferMaxRecords, flushInterval, flusher)
}

// NewBufferWithMaxRecords constructs a Buffer with an explicit maximum record capacity.
func NewBufferWithMaxRecords(maxBatch, maxRecords int, flushInterval time.Duration, flusher Flusher) *Buffer {
	if maxBatch <= 0 {
		maxBatch = 5000
	}
	if maxRecords <= 0 {
		maxRecords = DefaultBufferMaxRecords
	}
	if flushInterval <= 0 {
		flushInterval = 5 * time.Second
	}
	b := &Buffer{
		maxBatch:      maxBatch,
		maxRecords:    maxRecords,
		flusher:       flusher,
		notifyFlush:   make(chan struct{}, 1),
		intervalReset: make(chan struct{}, 1),
	}
	b.flushInterval.Store(int64(flushInterval))
	return b
}

// SetLimits changes the flush batch size and maximum buffered records at
// runtime. Non-positive values leave the corresponding limit unchanged.
// Records already buffered beyond a lowered maxRecords are kept and flushed.
func (b *Buffer) SetLimits(maxBatch, maxRecords int) {
	b.mu.Lock()
	if maxBatch > 0 {
		b.maxBatch = maxBatch
	}
	if maxRecords > 0 {
		b.maxRecords = maxRecords
	}
	shouldTrigger := b.totalLocked() >= b.maxBatch
	b.mu.Unlock()
	if shouldTrigger {
		b.triggerAsyncFlush()
	}
}

// SetFlushInterval changes the periodic flush interval at runtime; a running
// Start loop picks it up immediately. Non-positive values are ignored.
func (b *Buffer) SetFlushInterval(d time.Duration) {
	if d <= 0 || time.Duration(b.flushInterval.Swap(int64(d))) == d {
		return
	}
	select {
	case b.intervalReset <- struct{}{}:
	default:
	}
}

// AddSpans appends spans to the buffer if capacity permits.
func (b *Buffer) AddSpans(spans ...Span) {
	_ = b.TryAddSpans(spans...)
}

// AddMetrics appends metric points to the buffer if capacity permits.
func (b *Buffer) AddMetrics(metrics ...MetricPoint) {
	_ = b.TryAddMetrics(metrics...)
}

// AddLogs appends log records to the buffer if capacity permits.
func (b *Buffer) AddLogs(logs ...LogRecord) {
	_ = b.TryAddLogs(logs...)
}

// TryAddSpans appends spans to the buffer, returning ErrBufferFull if capacity would be exceeded.
func (b *Buffer) TryAddSpans(spans ...Span) error {
	return b.tryAdd(SignalTraces, len(spans), func() {
		b.spans = append(b.spans, spans...)
		b.acceptedSpans.Add(uint64(len(spans)))
	})
}

// TryAddMetrics appends metric points to the buffer, returning ErrBufferFull if capacity would be exceeded.
func (b *Buffer) TryAddMetrics(metrics ...MetricPoint) error {
	return b.tryAdd(SignalMetrics, len(metrics), func() {
		b.metrics = append(b.metrics, metrics...)
		b.acceptedMetrics.Add(uint64(len(metrics)))
	})
}

// TryAddLogs appends log records to the buffer, returning ErrBufferFull if capacity would be exceeded.
func (b *Buffer) TryAddLogs(logs ...LogRecord) error {
	return b.tryAdd(SignalLogs, len(logs), func() {
		b.logs = append(b.logs, logs...)
		b.acceptedLogs.Add(uint64(len(logs)))
	})
}

func (b *Buffer) tryAdd(signal Signal, incoming int, appendLocked func()) error {
	if incoming == 0 {
		return nil
	}

	b.mu.Lock()
	current := b.totalLocked()
	if b.maxRecords > 0 && current+incoming > b.maxRecords {
		b.mu.Unlock()
		b.droppedRecords.Add(uint64(incoming))
		slog.Warn("ingest buffer full, rejecting incoming batch",
			"signal", signal,
			"incoming", incoming,
			"buffered", current,
			"max_records", b.maxRecords,
		)
		b.triggerAsyncFlush()
		return ErrBufferFull
	}

	appendLocked()
	b.lastIngestUnixNano.Store(time.Now().UTC().UnixNano())
	shouldTrigger := b.totalLocked() >= b.maxBatch
	b.mu.Unlock()

	if shouldTrigger {
		b.triggerAsyncFlush()
	}
	return nil
}

// Len returns the total number of currently buffered records.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalLocked()
}

// Stats returns a point-in-time snapshot of atomic ingest and flush counters.
func (b *Buffer) Stats() Stats {
	s := Stats{
		AcceptedSpans:   b.acceptedSpans.Load(),
		AcceptedMetrics: b.acceptedMetrics.Load(),
		AcceptedLogs:    b.acceptedLogs.Load(),
		DroppedRecords:  b.droppedRecords.Load(),
		FlushErrors:     b.flushErrors.Load(),
		FlushAttempts:   b.flushAttempts.Load(),
		FlushCount:      b.flushCount.Load(),
		FlushRecords:    b.flushRecords.Load(),
		FlushDurationMS: float64(b.flushDurationNano.Load()) / float64(time.Millisecond),
		LastFlushMS:     float64(b.lastFlushNano.Load()) / float64(time.Millisecond),
		FlushInProgress: b.flushInProgress.Load(),
		FlushCanceled:   b.flushCanceled.Load(),
	}
	b.mu.Lock()
	s.BufferedRecords = b.totalLocked()
	s.MaxRecords = b.maxRecords
	b.mu.Unlock()
	if ns := b.lastIngestUnixNano.Load(); ns > 0 {
		t := time.Unix(0, ns).UTC()
		s.LastIngestAt = &t
	}
	return s
}

// FlushInterval returns the configured periodic flush interval.
func (b *Buffer) FlushInterval() time.Duration {
	return time.Duration(b.flushInterval.Load())
}

// Start runs the periodic flush loop until ctx is cancelled, then performs a final flush.
func (b *Buffer) Start(ctx context.Context) error {
	ticker := time.NewTicker(b.FlushInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return b.Flush(flushCtx)
		case <-ticker.C:
			_ = b.Flush(ctx)
		case <-b.intervalReset:
			ticker.Reset(b.FlushInterval())
		case <-b.notifyFlush:
			_ = b.Flush(ctx)
		}
	}
}

// Flush drains all currently buffered records and forwards them to the Flusher.
// If the Flusher returns an error, the drained records are re-queued up to maxRecords.
func (b *Buffer) Flush(ctx context.Context) (retErr error) {
	batch := b.drain()
	if batch.Total() == 0 || b.flusher == nil {
		return nil
	}

	start := time.Now()
	b.flushInProgress.Add(1)
	b.flushAttempts.Add(1)
	defer func() {
		duration := time.Since(start)
		b.flushInProgress.Add(-1)
		b.flushDurationNano.Add(duration.Nanoseconds())
		b.lastFlushNano.Store(duration.Nanoseconds())
		if retErr != nil && (errors.Is(retErr, context.Canceled) || errors.Is(retErr, context.DeadlineExceeded)) {
			b.flushCanceled.Add(1)
		}
	}()
	if err := b.flusher.FlushBatch(ctx, batch); err != nil {
		b.flushErrors.Add(1)
		slog.Warn("ingest buffer flush failed, requeueing batch",
			"error", err,
			"records", batch.Total(),
		)
		b.requeue(batch)
		return err
	}
	b.flushCount.Add(1)
	b.flushRecords.Add(uint64(batch.Total()))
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

	if b.maxRecords <= 0 {
		return
	}
	excess := b.totalLocked() - b.maxRecords
	if excess <= 0 {
		return
	}

	// Drop oldest re-queued records first so the buffer never grows past maxRecords.
	var dropped int
	if drop := min(excess, len(b.spans)); drop > 0 {
		b.spans = b.spans[drop:]
		excess -= drop
		dropped += drop
	}
	if drop := min(excess, len(b.metrics)); drop > 0 {
		b.metrics = b.metrics[drop:]
		excess -= drop
		dropped += drop
	}
	if drop := min(excess, len(b.logs)); drop > 0 {
		b.logs = b.logs[drop:]
		dropped += drop
	}
	if dropped > 0 {
		b.droppedRecords.Add(uint64(dropped))
		slog.Warn("ingest buffer exceeded max_records during requeue, dropped oldest records",
			"dropped", dropped,
			"max_records", b.maxRecords,
		)
	}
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
