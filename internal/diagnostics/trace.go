package diagnostics

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	StageAuth            = "auth"
	StageQueryParams     = "query_params"
	StageRegistry        = "registry"
	StageEngineAdmission = "engine_admission"
	StageConnection      = "connection"
	StageSQL             = "sql"
	StageRows            = "rows"
	StageMerge           = "merge"
	StageResponse        = "response"
)

var requestStages = []string{
	StageAuth,
	StageQueryParams,
	StageRegistry,
	StageEngineAdmission,
	StageConnection,
	StageSQL,
	StageRows,
	StageMerge,
	StageResponse,
}

type traceContextKey struct{}

type StageTiming struct {
	DurationNS int64 `json:"duration_ns"`
	Count      int   `json:"count"`
}

type TraceSnapshot struct {
	Stages map[string]StageTiming `json:"stages"`
}

type Trace struct {
	mu       sync.Mutex
	stages   map[string]StageTiming
	observer func(string)
}

func NewTrace() *Trace {
	return &Trace{stages: make(map[string]StageTiming, len(requestStages))}
}

func WithTrace(ctx context.Context, trace *Trace) context.Context {
	return context.WithValue(ctx, traceContextKey{}, trace)
}

func TraceFromContext(ctx context.Context) *Trace {
	trace, _ := ctx.Value(traceContextKey{}).(*Trace)
	return trace
}

// SetObserver installs a synchronous stage-start observer. It is intended for
// deterministic synchronization in tests; production traces leave it nil.
func (t *Trace) SetObserver(observer func(string)) {
	t.mu.Lock()
	t.observer = observer
	t.mu.Unlock()
}

func (t *Trace) Start(stage string) func() {
	if t == nil {
		return func() {}
	}
	t.mu.Lock()
	observer := t.observer
	t.mu.Unlock()
	if observer != nil {
		observer(stage)
	}
	start := time.Now()
	var once sync.Once
	return func() {
		once.Do(func() {
			duration := time.Since(start)
			t.mu.Lock()
			timing := t.stages[stage]
			timing.DurationNS += duration.Nanoseconds()
			timing.Count++
			t.stages[stage] = timing
			t.mu.Unlock()
		})
	}
}

func StartStage(ctx context.Context, stage string) func() {
	trace := TraceFromContext(ctx)
	return trace.Start(stage)
}

func (t *Trace) Snapshot() TraceSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	stages := make(map[string]StageTiming, len(t.stages))
	for name, timing := range t.stages {
		stages[name] = timing
	}
	return TraceSnapshot{Stages: stages}
}

// LogRequest emits only fixed operation, outcome and stage attributes. It
// deliberately has no request, query, SQL, service, error or credential input.
func (t *Trace) LogRequest(operation, outcome, authMethod string) {
	if t == nil {
		return
	}
	snapshot := t.Snapshot()
	attrs := []any{
		"operation", operation,
		"outcome", outcome,
		"auth", authMethod,
	}
	for _, stage := range requestStages {
		timing, ok := snapshot.Stages[stage]
		if !ok {
			continue
		}
		attrs = append(attrs,
			"stage."+stage+".duration_ms", float64(timing.DurationNS)/float64(time.Millisecond),
			"stage."+stage+".count", timing.Count,
		)
	}
	slog.Info("duckparq authenticated request timing", attrs...)
}
