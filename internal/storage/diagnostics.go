package storage

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/championswimmer/duckparq/internal/diagnostics"
)

type OperationDiagnostics struct {
	Acquisitions   uint64     `json:"acquisitions"`
	WaitDurationMS float64    `json:"wait_duration_ms"`
	HeldDurationMS float64    `json:"held_duration_ms"`
	InProgress     int        `json:"in_progress"`
	Errors         uint64     `json:"errors"`
	Cancellations  uint64     `json:"cancellations"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
}

type EngineDiagnostics struct {
	Pool         diagnostics.PoolSnapshot        `json:"pool"`
	Operations   map[string]OperationDiagnostics `json:"operations"`
	ServiceIndex ServiceIndexDiagnostics         `json:"service_index"`
}

type operationTotals struct {
	acquisitions  uint64
	wait          time.Duration
	held          time.Duration
	inProgress    int
	errors        uint64
	cancellations uint64
	lastSuccessAt time.Time
}

type engineDiagnosticState struct {
	mu         sync.Mutex
	operations map[string]*operationTotals
}

func newEngineDiagnosticState() engineDiagnosticState {
	return engineDiagnosticState{operations: make(map[string]*operationTotals, 3)}
}

func (s *engineDiagnosticState) acquired(operation string, waited time.Duration) {
	s.mu.Lock()
	t := s.operationLocked(operation)
	t.acquisitions++
	t.wait += waited
	t.inProgress++
	s.mu.Unlock()
}

func (s *engineDiagnosticState) finished(operation string, held time.Duration, err error) {
	s.mu.Lock()
	t := s.operationLocked(operation)
	t.held += held
	t.inProgress--
	if err != nil {
		t.errors++
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.cancellations++
		}
	}
	s.mu.Unlock()
}

func (s *engineDiagnosticState) recordSuccess(operation string) {
	s.mu.Lock()
	s.operationLocked(operation).lastSuccessAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *engineDiagnosticState) failedAdmission(operation string, waited time.Duration, err error) {
	s.mu.Lock()
	t := s.operationLocked(operation)
	t.wait += waited
	if err != nil {
		t.errors++
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.cancellations++
		}
	}
	s.mu.Unlock()
}

func (s *engineDiagnosticState) recordOutcome(operation string, err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	t := s.operationLocked(operation)
	t.errors++
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.cancellations++
	}
	s.mu.Unlock()
}

func (s *engineDiagnosticState) fastOperation(operation string) {
	s.acquired(operation, 0)
	s.finished(operation, 0, nil)
}

func (s *engineDiagnosticState) operationLocked(operation string) *operationTotals {
	t := s.operations[operation]
	if t == nil {
		t = &operationTotals{}
		s.operations[operation] = t
	}
	return t
}

func (s *engineDiagnosticState) snapshot() map[string]OperationDiagnostics {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]OperationDiagnostics, len(s.operations))
	for operation, t := range s.operations {
		snapshot := OperationDiagnostics{
			Acquisitions:   t.acquisitions,
			WaitDurationMS: float64(t.wait) / float64(time.Millisecond),
			HeldDurationMS: float64(t.held) / float64(time.Millisecond),
			InProgress:     t.inProgress,
			Errors:         t.errors,
			Cancellations:  t.cancellations,
		}
		if !t.lastSuccessAt.IsZero() {
			lastSuccess := t.lastSuccessAt
			snapshot.LastSuccessAt = &lastSuccess
		}
		result[operation] = snapshot
	}
	return result
}

type operationLease struct {
	engine    *DuckLakeEngine
	operation string
	acquired  time.Time
	ctx       context.Context
	release   func()
	once      sync.Once
}

func (l *operationLease) finish(err error) {
	l.once.Do(func() {
		held := time.Since(l.acquired)
		l.release()
		l.engine.diagnostics.finished(l.operation, held, err)
	})
}

func (e *DuckLakeEngine) acquireOperation(ctx context.Context, operation string) (*operationLease, error) {
	start := time.Now()
	var release func()
	var err error
	leaseCtx := ctx
	switch operation {
	case "flush":
		release, err = e.beginWrite(ctx)
	case "service_discovery":
		_, release, err = e.beginRead(ctx)
	case "service_index_rebuild":
		leaseCtx, release, err = e.beginRead(ctx)
	case "maintenance":
		release, err = e.beginExclusive(ctx)
	default:
		release, err = e.beginExclusive(ctx)
	}
	if err != nil {
		e.diagnostics.failedAdmission(operation, time.Since(start), err)
		return nil, err
	}
	e.diagnostics.acquired(operation, time.Since(start))
	return &operationLease{engine: e, operation: operation, acquired: time.Now(), ctx: leaseCtx, release: release}, nil
}

func (e *DuckLakeEngine) PoolStats() diagnostics.PoolSnapshot {
	e.poolMu.RLock()
	db := e.db
	e.poolMu.RUnlock()
	if db == nil {
		return diagnostics.PoolSnapshot{}
	}
	return diagnostics.SnapshotPool(db.Stats())
}

func (e *DuckLakeEngine) Diagnostics() EngineDiagnostics {
	return EngineDiagnostics{
		Pool:         e.PoolStats(),
		Operations:   e.diagnostics.snapshot(),
		ServiceIndex: e.serviceIndex.diagnostics(),
	}
}
