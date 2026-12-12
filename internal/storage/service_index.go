package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

const serviceIndexFileVersion = 1

type ServiceIndexDiagnostics struct {
	Valid         bool    `json:"valid"`
	Generation    int64   `json:"generation"`
	Services      int     `json:"services"`
	FileBytes     int64   `json:"file_bytes"`
	SnapshotHits  uint64  `json:"snapshot_hits"`
	Fallbacks     uint64  `json:"fallbacks"`
	Rebuilding    bool    `json:"rebuilding"`
	Rebuilds      uint64  `json:"rebuilds"`
	RebuildErrs   uint64  `json:"rebuild_errors"`
	LastRebuildMS float64 `json:"last_rebuild_ms"`
}

type serviceIndexDisk struct {
	Version    int                  `json:"version"`
	Generation int64                `json:"generation"`
	Valid      bool                 `json:"valid"`
	Services   map[string]time.Time `json:"services"`
}

type serviceIndexCommit struct {
	lastSeenMax map[string]time.Time
	wasValid    bool
	generation  int64
}

type serviceLastSeenIndex struct {
	mu           sync.RWMutex
	fileMu       sync.Mutex
	path         string
	valid        bool
	generation   int64
	services     map[string]time.Time
	rebuilds     uint64
	rebuildErrs  uint64
	rebuildCtx   context.Context
	rebuildStop  context.CancelFunc
	rebuildGroup sync.WaitGroup
	startMu      sync.Mutex
	rebuilding   bool
	rebuildDone  chan struct{}
	fileBytes    atomic.Int64
	snapshotHits atomic.Uint64
	fallbacks    atomic.Uint64
	lastRebuild  atomic.Int64
}

func (e *DuckLakeEngine) telemetryTablesPresent(ctx context.Context) (telemetry bool, err error) {
	rows, err := e.db.QueryContext(ctx, `SELECT table_name
FROM information_schema.tables
WHERE table_catalog = 'lake' AND table_schema = 'main' AND table_name = 'spans'`)
	if err != nil {
		return false, fmt.Errorf("inspect telemetry tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return false, fmt.Errorf("scan telemetry table: %w", err)
		}
		telemetry = table == "spans"
	}
	return telemetry, rows.Err()
}

func (e *DuckLakeEngine) initServiceLastSeenIndex(ctx context.Context, hadTelemetry bool) error {
	e.serviceIndex.path = e.catalogPath + ".service-index.json"
	e.serviceIndex.services = map[string]time.Time{}
	e.serviceIndex.rebuildCtx, e.serviceIndex.rebuildStop = context.WithCancel(context.Background())

	generation, err := e.currentServiceIndexGeneration(ctx)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(e.serviceIndex.path)
	switch {
	case err == nil:
		e.serviceIndex.fileBytes.Store(int64(len(raw)))
		var disk serviceIndexDisk
		if err := json.Unmarshal(raw, &disk); err == nil &&
			disk.Version == serviceIndexFileVersion &&
			disk.Valid &&
			disk.Generation == generation &&
			disk.Services != nil {
			for service, lastSeen := range disk.Services {
				if service != "" {
					e.serviceIndex.services[service] = lastSeen.UTC().Truncate(time.Microsecond)
				}
			}
			e.serviceIndex.valid = true
		}
	case errors.Is(err, os.ErrNotExist):
		if !hadTelemetry {
			e.serviceIndex.valid = true
		}
	default:
		return fmt.Errorf("read service index: %w", err)
	}
	e.serviceIndex.generation = generation
	if !e.serviceIndex.valid {
		return e.invalidateServiceIndexFile()
	}
	return nil
}

func (e *DuckLakeEngine) currentServiceIndexGeneration(ctx context.Context) (int64, error) {
	return e.currentServiceIndexGenerationOn(ctx, e.db)
}

func (e *DuckLakeEngine) currentServiceIndexGenerationOn(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int64, error) {
	var generation int64
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(max(snapshot_id), 0) FROM ducklake_snapshots('lake')`,
	).Scan(&generation)
	if err != nil {
		return 0, fmt.Errorf("read service index catalog generation: %w", err)
	}
	return generation, nil
}

func (e *DuckLakeEngine) writeServiceIndexFile(valid bool, generation int64, services map[string]time.Time) error {
	e.serviceIndex.fileMu.Lock()
	defer e.serviceIndex.fileMu.Unlock()
	if e.serviceIndex.path == "" {
		return nil
	}
	disk := serviceIndexDisk{
		Version:    serviceIndexFileVersion,
		Generation: generation,
		Valid:      valid,
		Services:   maps.Clone(services),
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	tmp := e.serviceIndex.path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
		_ = os.Remove(tmp)
	}()
	if _, err := file.Write(raw); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		closed = true
		return err
	}
	closed = true
	if err := os.Rename(tmp, e.serviceIndex.path); err != nil {
		return err
	}
	e.serviceIndex.fileBytes.Store(int64(len(raw)))
	dir, err := os.Open(filepath.Dir(e.serviceIndex.path))
	if err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func (e *DuckLakeEngine) invalidateServiceIndexFile() error {
	if err := e.writeServiceIndexFile(false, e.serviceIndex.generation, nil); err != nil {
		return fmt.Errorf("invalidate service index file: %w", err)
	}
	return nil
}

func (i *serviceLastSeenIndex) snapshot() (map[string]time.Time, int64, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return maps.Clone(i.services), i.generation, i.valid
}

func (i *serviceLastSeenIndex) diagnostics() ServiceIndexDiagnostics {
	i.startMu.Lock()
	rebuilding := i.rebuilding
	i.startMu.Unlock()
	i.mu.RLock()
	defer i.mu.RUnlock()
	return ServiceIndexDiagnostics{
		Valid:         i.valid,
		Generation:    i.generation,
		Services:      len(i.services),
		FileBytes:     i.fileBytes.Load(),
		SnapshotHits:  i.snapshotHits.Load(),
		Fallbacks:     i.fallbacks.Load(),
		Rebuilding:    rebuilding,
		Rebuilds:      i.rebuilds,
		RebuildErrs:   i.rebuildErrs,
		LastRebuildMS: float64(i.lastRebuild.Load()) / float64(time.Millisecond),
	}
}

func batchServiceMaxima(batch ingest.Batch) map[string]time.Time {
	maxima := make(map[string]time.Time)
	merge := func(service string, ts time.Time) {
		if service == "" {
			return
		}
		ts = ts.UTC().Truncate(time.Microsecond)
		if old, ok := maxima[service]; !ok || ts.After(old) {
			maxima[service] = ts
		}
	}
	for _, span := range batch.Spans {
		merge(span.ServiceName, span.StartTime)
	}
	for _, metric := range batch.Metrics {
		merge(metric.ServiceName, metric.Timestamp)
	}
	for _, log := range batch.Logs {
		merge(log.ServiceName, log.Timestamp)
	}
	return maxima
}

func (e *DuckLakeEngine) updateServiceIndexInTx(
	_ context.Context,
	batch ingest.Batch,
) (serviceIndexCommit, error) {
	e.serviceIndex.mu.RLock()
	valid := e.serviceIndex.valid
	generation := e.serviceIndex.generation
	e.serviceIndex.mu.RUnlock()
	if e.serviceIndexHook != nil {
		if err := e.serviceIndexHook(); err != nil {
			return serviceIndexCommit{}, err
		}
	}
	return serviceIndexCommit{
		lastSeenMax: batchServiceMaxima(batch),
		wasValid:    valid,
		generation:  generation + 1,
	}, nil
}

func (e *DuckLakeEngine) publishServiceIndexCommit(commit serviceIndexCommit) {
	if !commit.wasValid {
		return
	}
	e.serviceIndex.mu.Lock()
	services := maps.Clone(e.serviceIndex.services)
	for service, lastSeen := range commit.lastSeenMax {
		if old, ok := services[service]; !ok || lastSeen.After(old) {
			services[service] = lastSeen
		}
	}
	if err := e.writeServiceIndexFile(true, commit.generation, services); err != nil {
		e.serviceIndex.valid = false
		e.serviceIndex.mu.Unlock()
		return
	}
	e.serviceIndex.valid = true
	e.serviceIndex.generation = commit.generation
	e.serviceIndex.services = services
	e.serviceIndex.mu.Unlock()
}

func (e *DuckLakeEngine) invalidateServiceIndexLocked(_ context.Context) error {
	e.serviceIndex.mu.Lock()
	e.serviceIndex.valid = false
	generation := e.serviceIndex.generation
	services := maps.Clone(e.serviceIndex.services)
	e.serviceIndex.mu.Unlock()
	return e.writeServiceIndexFile(false, generation, services)
}

func (e *DuckLakeEngine) refreshServiceIndexGeneration(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	generation, err := e.currentServiceIndexGenerationOn(ctx, q)
	if err != nil {
		return err
	}
	e.serviceIndex.mu.Lock()
	valid := e.serviceIndex.valid
	services := maps.Clone(e.serviceIndex.services)
	if err := e.writeServiceIndexFile(valid, generation, services); err != nil {
		e.serviceIndex.valid = false
		e.serviceIndex.mu.Unlock()
		return err
	}
	e.serviceIndex.generation = generation
	e.serviceIndex.mu.Unlock()
	return nil
}

func (e *DuckLakeEngine) rebuildServiceIndexLocked(ctx context.Context) error {
	return e.rebuildServiceIndexOn(ctx, e.databaseMust())
}

func (e *DuckLakeEngine) publishExactServiceIndexRebuild(ctx context.Context, services map[string]time.Time) error {
	start := time.Now()
	generation, err := e.currentServiceIndexGeneration(ctx)
	if err != nil {
		return err
	}
	snapshot := make(map[string]time.Time, len(services))
	for service, lastSeen := range services {
		if service != "" {
			snapshot[service] = lastSeen.UTC().Truncate(time.Microsecond)
		}
	}
	if err := e.persistServiceIndexRebuild(generation, snapshot); err != nil {
		return err
	}
	e.serviceIndex.lastRebuild.Store(time.Since(start).Nanoseconds())
	return nil
}

func (e *DuckLakeEngine) persistServiceIndexRebuild(generation int64, services map[string]time.Time) error {
	if err := e.writeServiceIndexFile(true, generation, services); err != nil {
		e.serviceIndex.mu.Lock()
		e.serviceIndex.valid = false
		e.serviceIndex.mu.Unlock()
		return fmt.Errorf("persist rebuilt service index: %w", err)
	}
	e.serviceIndex.mu.Lock()
	e.serviceIndex.valid = true
	e.serviceIndex.generation = generation
	e.serviceIndex.services = services
	e.serviceIndex.mu.Unlock()
	return nil
}

func (e *DuckLakeEngine) rebuildServiceIndexOn(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	start := time.Now()
	if e.serviceIndexRebuildHook != nil {
		if err := e.serviceIndexRebuildHook(ctx); err != nil {
			return err
		}
	}
	e.serviceIndex.mu.RLock()
	valid := e.serviceIndex.valid
	e.serviceIndex.mu.RUnlock()
	if valid {
		return nil
	}
	if e.serviceIndexScanHook != nil {
		if err := e.serviceIndexScanHook(); err != nil {
			return err
		}
	}
	services, err := e.serviceMaximaExact(ctx, q)
	if err != nil {
		return err
	}
	generation, err := e.currentServiceIndexGenerationOn(ctx, q)
	if err != nil {
		return err
	}
	if err := e.persistServiceIndexRebuild(generation, services); err != nil {
		return err
	}
	e.serviceIndex.lastRebuild.Store(time.Since(start).Nanoseconds())
	return nil
}

func (e *DuckLakeEngine) serviceMaximaExact(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[string]time.Time, error) {
	parts := make([]string, 0, len(allSignals))
	for _, sig := range allSignals {
		spec := signalSpecs[sig]
		parts = append(parts, fmt.Sprintf(
			`SELECT service_name, max(%s) AS last_seen FROM lake.%s WHERE service_name <> '' GROUP BY service_name`,
			spec.tsCol, spec.table,
		))
	}
	rows, err := q.QueryContext(ctx,
		`SELECT service_name, max(last_seen) FROM (`+strings.Join(parts, " UNION ALL ")+`) GROUP BY service_name`,
	)
	if err != nil {
		return nil, fmt.Errorf("scan telemetry for service index: %w", err)
	}
	defer func() { _ = rows.Close() }()
	services := make(map[string]time.Time)
	for rows.Next() {
		var service string
		var lastSeen time.Time
		if err := rows.Scan(&service, &lastSeen); err != nil {
			return nil, fmt.Errorf("scan service index value: %w", err)
		}
		services[service] = lastSeen.UTC().Truncate(time.Microsecond)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate service index values: %w", err)
	}
	return services, nil
}

func (e *DuckLakeEngine) startServiceIndexRebuild() {
	owner, _ := e.claimServiceIndexRebuild()
	if !owner {
		return
	}

	ctx := e.serviceIndex.rebuildCtx
	go func() {
		defer e.finishServiceIndexRebuild()
		lease, err := e.acquireOperation(ctx, "service_index_rebuild")
		if err != nil {
			e.recordServiceIndexRebuild(err)
			return
		}
		rebuildCtx := ctx
		if lease.ctx != nil {
			rebuildCtx = lease.ctx
		}
		err = e.rebuildServiceIndexLocked(rebuildCtx)
		lease.finish(err)
		e.recordServiceIndexRebuild(err)
	}()
}

func (e *DuckLakeEngine) claimServiceIndexRebuild() (bool, <-chan struct{}) {
	e.serviceIndex.startMu.Lock()
	e.serviceIndex.mu.RLock()
	valid := e.serviceIndex.valid
	e.serviceIndex.mu.RUnlock()
	if valid {
		e.serviceIndex.startMu.Unlock()
		return false, nil
	}
	if e.serviceIndex.rebuilding {
		done := e.serviceIndex.rebuildDone
		e.serviceIndex.startMu.Unlock()
		return false, done
	}
	e.serviceIndex.rebuilding = true
	e.serviceIndex.rebuildDone = make(chan struct{})
	e.serviceIndex.rebuildGroup.Add(1)
	done := e.serviceIndex.rebuildDone
	e.serviceIndex.startMu.Unlock()
	return true, done
}

func (e *DuckLakeEngine) finishServiceIndexRebuild() {
	e.serviceIndex.startMu.Lock()
	e.serviceIndex.rebuilding = false
	done := e.serviceIndex.rebuildDone
	e.serviceIndex.rebuildDone = nil
	close(done)
	e.serviceIndex.startMu.Unlock()
	e.serviceIndex.rebuildGroup.Done()
}

func (e *DuckLakeEngine) recordServiceIndexRebuild(err error) {
	e.serviceIndex.mu.Lock()
	e.serviceIndex.rebuilds++
	if err != nil {
		e.serviceIndex.rebuildErrs++
	}
	e.serviceIndex.mu.Unlock()
}

func (e *serviceLastSeenIndex) cancelRebuild() {
	if e.rebuildStop != nil {
		e.rebuildStop()
	}
}

func (e *serviceLastSeenIndex) waitRebuild() {
	e.rebuildGroup.Wait()
}
