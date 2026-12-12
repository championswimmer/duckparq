package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/ingest"
)

func waitForAdmission(t *testing.T, admission *lakeAdmission, predicate func() bool) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		admission.mu.Lock()
		ready := predicate()
		changed := admission.changed
		admission.mu.Unlock()
		if ready {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatal("timed out waiting for admission state")
		}
	}
}

func TestBoundedReadDoesNotWaitForOtherRead(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	paused, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer paused()

	result := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("short read with paused read: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("short read did not finish while the first read remained paused")
	}
}

func TestCanceledQueuedReadReturnsWithoutReleasingBlocker(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	paused, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer paused()

	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(ctx, QueryParams{Start: time.Unix(1, 0)})
		result <- err
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingReaders == 1
	})
	cancel()

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued read error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled queued read waited for the blocker")
	}
}

func verifyInitializedConnection(t *testing.T, conn *sql.Conn, withSecret bool) {
	t.Helper()
	var loaded int
	if err := conn.QueryRowContext(t.Context(), `
		SELECT count(*) FROM duckdb_extensions()
		WHERE extension_name IN ('ducklake', 'httpfs') AND loaded`).Scan(&loaded); err != nil {
		t.Fatal(err)
	}
	wantLoaded := 1
	if withSecret {
		wantLoaded = 2
	}
	if loaded != wantLoaded {
		t.Fatalf("loaded extensions = %d, want %d", loaded, wantLoaded)
	}
	var attached int
	if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM duckdb_databases() WHERE database_name = 'lake'").Scan(&attached); err != nil {
		t.Fatal(err)
	}
	if attached != 1 {
		t.Fatalf("lake attachments = %d, want 1", attached)
	}
	if withSecret {
		var secrets int
		if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM duckdb_secrets() WHERE name = 'duckparq_s3'").Scan(&secrets); err != nil {
			t.Fatal(err)
		}
		if secrets != 1 {
			t.Fatalf("S3 secrets = %d, want 1", secrets)
		}
	}
}

func TestEveryPhysicalConnectionIsInitializedAndReconnects(t *testing.T) {
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "catalog.ducklake")
	dataPath := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		t.Fatal(err)
	}
	secretSQL, err := BuildS3SecretSQL(config.S3Config{
		Endpoint:        "http://127.0.0.1:9000",
		AccessKeyID:     "test",
		SecretAccessKey: "test",
		Region:          "auto",
		ForcePathStyle:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	attachSQL := "ATTACH 'ducklake:" + filepath.ToSlash(catalogPath) +
		"' AS lake (DATA_PATH '" + filepath.ToSlash(dataPath) + "', DATA_INLINING_ROW_LIMIT 0)"
	connector, err := newInitializingDuckDBConnector(duckDBConnectionSetup{
		attachSQL: attachSQL,
		secretSQL: secretSQL,
		s3Ready:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() { _ = db.Close() })

	first, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	verifyInitializedConnection(t, first, true)
	verifyInitializedConnection(t, second, true)
	_ = first.Close()
	_ = second.Close()

	db.SetMaxIdleConns(0)
	reconnected, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	verifyInitializedConnection(t, reconnected, true)
	_ = reconnected.Close()
}

func TestFlushWaitsForReadAndWriterHasPriority(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = engine.Close() })

	paused, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	flushDone := make(chan error, 1)
	go func() {
		flushDone <- engine.FlushBatch(t.Context(), ingest.Batch{
			Logs: []ingest.LogRecord{{Timestamp: time.Now().UTC(), ServiceName: "api", Body: "hello"}},
		})
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingWriters == 1
	})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	_, readErr := engine.QueryLogs(ctx, QueryParams{})
	cancel()
	if !errors.Is(readErr, context.DeadlineExceeded) {
		t.Fatalf("read bypassed waiting writer: %v", readErr)
	}
	select {
	case err := <-flushDone:
		t.Fatalf("flush completed while read was active: %v", err)
	default:
	}

	paused()
	if err := <-flushDone; err != nil {
		t.Fatalf("FlushBatch: %v", err)
	}
	logs, err := engine.QueryLogs(t.Context(), QueryParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Body != "hello" {
		t.Fatalf("flushed logs = %+v", logs)
	}
}

func TestCompactionBlocksConcurrentIngest(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
		CompactionMinFiles: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	for i := range 4 {
		if err := engine.InsertMetrics(t.Context(), []ingest.MetricPoint{{
			Name: "requests", ServiceName: "api", Type: "gauge",
			Timestamp: time.Now().UTC().Add(time.Duration(i) * time.Second), Value: float64(i),
		}}); err != nil {
			t.Fatal(err)
		}
	}

	paused, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	compactionDone := make(chan error, 1)
	go func() {
		_, err := engine.RunCompaction(t.Context())
		compactionDone <- err
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingExclusives == 1
	})

	ingestDone := make(chan error, 1)
	go func() {
		ingestDone <- engine.InsertLogs(t.Context(), []ingest.LogRecord{{
			Timestamp: time.Now().UTC(), ServiceName: "api", Body: "after-compaction",
		}})
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingWriters == 1
	})
	select {
	case err := <-compactionDone:
		t.Fatalf("compaction completed while read was active: %v", err)
	default:
	}
	select {
	case err := <-ingestDone:
		t.Fatalf("ingest completed while compaction was queued: %v", err)
	default:
	}

	paused()
	if err := <-compactionDone; err != nil {
		t.Fatalf("RunCompaction: %v", err)
	}
	if err := <-ingestDone; err != nil {
		t.Fatalf("InsertLogs: %v", err)
	}
}

func TestCanceledAppenderFinalizationKeepsAdmissionUntilDrain(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	finalizing := make(chan struct{})
	engine.appenderClose = func(ctx context.Context, appender *duckdb.Appender) error {
		close(finalizing)
		<-ctx.Done()
		return appender.CloseWithCancel(ctx)
	}

	ctx, cancel := context.WithCancel(t.Context())
	flushDone := make(chan error, 1)
	go func() {
		flushDone <- engine.FlushBatch(ctx, ingest.Batch{
			Logs: []ingest.LogRecord{{Timestamp: time.Now().UTC(), ServiceName: "api", Body: "cancel-me"}},
		})
	}()
	select {
	case <-finalizing:
	case <-time.After(time.Second):
		t.Fatal("appender finalization did not start")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- engine.Close() }()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.closing
	})
	select {
	case err := <-closeDone:
		t.Fatalf("Close completed during canceled finalization: %v", err)
	default:
	}

	cancel()
	select {
	case err := <-flushDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("FlushBatch error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("appender finalization did not stop after cancellation")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not finish after finalization drained")
	}
}

func TestConcurrentWritesSerializeLogSequences(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	const writers = 12
	start := make(chan struct{})
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- engine.InsertLogs(t.Context(), []ingest.LogRecord{{
				Timestamp:   time.Now().UTC(),
				ServiceName: "api",
				Body:        fmt.Sprintf("log-%d", i),
			}})
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	logs, err := engine.QueryLogs(t.Context(), QueryParams{Limit: writers})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != writers {
		t.Fatalf("written logs = %d, want %d", len(logs), writers)
	}
	seen := make(map[uint64]bool, writers)
	for _, log := range logs {
		if log.Sequence == 0 || log.Sequence > writers || seen[log.Sequence] {
			t.Fatalf("invalid or duplicate log sequence %d in %+v", log.Sequence, logs)
		}
		seen[log.Sequence] = true
	}
}

func TestMaintenanceBlocksNewWorkAndShutdownDrains(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	paused, err := engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := engine.RunMaintenance(t.Context(), time.Now())
		maintenanceDone <- err
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.waitingExclusives == 1
	})

	queuedCtx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	_, err = engine.ServiceLastSeen(queuedCtx, QueryParams{Start: time.Unix(1, 0)})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("read during maintenance queue = %v, want deadline", err)
	}
	paused()
	if err := <-maintenanceDone; err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}

	paused, err = engine.admission.acquireRead(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- engine.Close()
	}()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.closing
	})
	if _, err := engine.ServiceLastSeen(t.Context(), QueryParams{}); !errors.Is(err, errEngineClosed) {
		t.Fatalf("read after close began = %v, want engine closed", err)
	}
	select {
	case err := <-closeDone:
		t.Fatalf("Close completed before active read drained: %v", err)
	default:
	}
	paused()
	if err := <-closeDone; err != nil {
		t.Fatalf("Close: %v", err)
	}
}

type blockingObjectStore struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingObjectStore) PutObject(ctx context.Context, _ string, _ io.Reader, _ int64) error {
	s.once.Do(func() { close(s.started) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		return nil
	}
}

func (s *blockingObjectStore) GetObject(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not implemented")
}

func (s *blockingObjectStore) ListObjects(context.Context, string) ([]ObjectInfo, error) {
	return nil, errors.New("not implemented")
}

func (s *blockingObjectStore) DeleteObject(context.Context, string) error {
	return errors.New("not implemented")
}

func TestCatalogBackupUploadIsOutsideLifecycleExclusion(t *testing.T) {
	dir := t.TempDir()
	store := &blockingObjectStore{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}

	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
		CatalogBackupStore: store,
		CatalogBackupKey:   "catalog.ducklake",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	conns := make([]*sql.Conn, 0, 2)
	for range 2 {
		conn, err := engine.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		_ = conn.Close()
	}

	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := engine.RunMaintenance(t.Context(), time.Now())
		maintenanceDone <- err
	}()
	select {
	case <-store.started:
	case err := <-maintenanceDone:
		t.Fatalf("maintenance completed before upload started: %v", err)
	case <-time.After(time.Second):
		engine.admission.mu.Lock()
		state := fmt.Sprintf("readers=%d writer=%v exclusive=%v operations=%d waiting=%d/%d/%d",
			engine.admission.readers, engine.admission.writer, engine.admission.exclusive,
			engine.admission.operations, engine.admission.waitingReaders,
			engine.admission.waitingWriters, engine.admission.waitingExclusives)
		engine.admission.mu.Unlock()
		t.Fatalf("catalog backup upload did not start (%s)", state)
	}

	engine.db.SetMaxIdleConns(0)
	readDone := make(chan error, 1)
	go func() {
		_, err := engine.ServiceLastSeen(t.Context(), QueryParams{})
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("read during backup upload: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("backup upload retained lifecycle exclusion")
	}
	close(store.release)
	if err := <-maintenanceDone; err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
}

func TestCloseWaitsForMaintenanceBackupUpload(t *testing.T) {
	dir := t.TempDir()
	store := &blockingObjectStore{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
		CatalogBackupStore: store,
		CatalogBackupKey:   "catalog.ducklake",
	})
	if err != nil {
		t.Fatal(err)
	}

	maintenanceDone := make(chan error, 1)
	go func() {
		_, err := engine.RunMaintenance(t.Context(), time.Now())
		maintenanceDone <- err
	}()
	select {
	case <-store.started:
	case err := <-maintenanceDone:
		t.Fatalf("maintenance completed before upload started: %v", err)
	case <-time.After(time.Second):
		engine.admission.mu.Lock()
		state := fmt.Sprintf("readers=%d writer=%v exclusive=%v operations=%d waiting=%d/%d/%d",
			engine.admission.readers, engine.admission.writer, engine.admission.exclusive,
			engine.admission.operations, engine.admission.waitingReaders,
			engine.admission.waitingWriters, engine.admission.waitingExclusives)
		engine.admission.mu.Unlock()
		t.Fatalf("catalog backup upload did not start (%s)", state)
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- engine.Close() }()
	waitForAdmission(t, engine.admission, func() bool {
		return engine.admission.closing
	})
	select {
	case err := <-closeDone:
		t.Fatalf("Close completed while maintenance upload was active: %v", err)
	default:
	}
	close(store.release)
	select {
	case err := <-maintenanceDone:
		if err != nil {
			t.Fatalf("RunMaintenance: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("maintenance did not finish after upload release")
	}
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not finish after maintenance drained")
	}
}

func TestFailedCatalogReattachInvalidatesConnectionGeneration(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
		CatalogBackupStore: newMemObjectStore(),
		CatalogBackupKey:   "catalog.ducklake",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	pool := engine.databaseMust()
	peer, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	idlePeer, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = idlePeer.Close()

	reattachCalled := 0
	engine.reattachCatalog = func(context.Context, *sql.Conn, string) error {
		reattachCalled++
		return context.DeadlineExceeded
	}

	_, err = engine.RunMaintenance(t.Context(), time.Now())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunMaintenance error = %v, want reattach deadline", err)
	}
	if reattachCalled != 1 {
		t.Fatalf("reattach calls = %d, want 1", reattachCalled)
	}
	if err := peer.QueryRowContext(t.Context(), "SELECT count(*) FROM lake.logs").Scan(new(int)); !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("pre-opened peer after pool reset = %v, want driver.ErrBadConn", err)
	}
	if engine.databaseMust() == pool {
		t.Fatal("pool generation was not replaced")
	}
	if idle := pool.Stats().Idle; idle != 0 {
		t.Fatalf("old pool retained %d idle connections after reset", idle)
	}

	// The failed connection had successfully detached lake. A pooled reuse
	// would fail here; success proves replacement ran per-connection setup.
	engine.reattachCatalog = nil
	if _, err := engine.ServiceLastSeen(t.Context(), QueryParams{}); err != nil {
		t.Fatalf("read after discarded detached connection: %v", err)
	}
}

func TestPoolResetOpenFailureLeavesExplicitTerminalError(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        filepath.Join(dir, "catalog.ducklake"),
		DataPath:           filepath.Join(dir, "data"),
		MaxConcurrentReads: 2,
		CatalogBackupStore: newMemObjectStore(),
		CatalogBackupKey:   "catalog.ducklake",
	})
	if err != nil {
		t.Fatal(err)
	}

	oldPool := engine.databaseMust()
	engine.openPool = func(duckDBConnectionSetup, int) (*sql.DB, *initializingDuckDBConnector, error) {
		return nil, nil, errors.New("injected replacement open failure")
	}
	engine.reattachCatalog = func(context.Context, *sql.Conn, string) error {
		return context.DeadlineExceeded
	}

	_, err = engine.RunMaintenance(t.Context(), time.Now())
	if !errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(err.Error(), "injected replacement open failure") {
		t.Fatalf("RunMaintenance error = %v, want attach and replacement errors", err)
	}
	if engine.databaseMust() != oldPool {
		t.Fatal("failed reset discarded the old resources")
	}

	_, err = engine.ServiceLastSeen(t.Context(), QueryParams{})
	if err == nil || !strings.Contains(err.Error(), "duckdb pool reset failed") {
		t.Fatalf("operation after failed reset = %v, want terminal reset error", err)
	}
	if err := engine.Close(); err != nil {
		t.Fatalf("Close after failed reset: %v", err)
	}
}

func TestQueuedAdmissionsRecheckTerminalPoolState(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath:        ":memory:",
		MaxConcurrentReads: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	tests := []struct {
		name    string
		block   func(context.Context) (func(), error)
		acquire func(context.Context) (func(), error)
		waiting func(*lakeAdmission) bool
	}{
		{
			name:  "read",
			block: engine.admission.acquireRead,
			acquire: func(ctx context.Context) (func(), error) {
				_, release, err := engine.beginRead(ctx)
				return release, err
			},
			waiting: func(a *lakeAdmission) bool { return a.waitingReaders == 1 },
		},
		{
			name:    "write",
			block:   engine.admission.acquireRead,
			acquire: engine.beginWrite,
			waiting: func(a *lakeAdmission) bool { return a.waitingWriters == 1 },
		},
		{
			name:    "exclusive",
			block:   engine.admission.acquireRead,
			acquire: engine.beginExclusive,
			waiting: func(a *lakeAdmission) bool { return a.waitingExclusives == 1 },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			releaseBlock, err := test.block(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				release, err := test.acquire(ctx)
				if release != nil {
					release()
				}
				result <- err
			}()
			waitForAdmission(t, engine.admission, func() bool {
				return test.waiting(engine.admission)
			})

			terminalErr := errors.New("injected terminal " + test.name)
			engine.poolMu.Lock()
			engine.poolErr = terminalErr
			engine.poolMu.Unlock()
			releaseBlock()

			select {
			case err := <-result:
				if !errors.Is(err, terminalErr) {
					t.Fatalf("queued admission error = %v, want terminal state", err)
				}
			case <-time.After(time.Second):
				t.Fatal("queued admission did not wake after terminal state")
			}
			engine.admission.mu.Lock()
			if engine.admission.readers != 0 || engine.admission.writer || engine.admission.exclusive {
				state := fmt.Sprintf("readers=%d writer=%v exclusive=%v",
					engine.admission.readers, engine.admission.writer, engine.admission.exclusive)
				engine.admission.mu.Unlock()
				t.Fatalf("admission leaked after terminal failure (%s)", state)
			}
			engine.admission.mu.Unlock()
			engine.poolMu.Lock()
			engine.poolErr = nil
			engine.poolMu.Unlock()
		})
	}
}

func BenchmarkDuckLakeConcurrentReadCapacity(b *testing.B) {
	for _, readers := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("readers-%d", readers), func(b *testing.B) {
			engine, err := NewDuckLakeEngine(DuckLakeOptions{
				CatalogPath:        ":memory:",
				MaxConcurrentReads: readers,
			})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = engine.Close() })
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					var value int64
					err := engine.widgetRead(context.Background(), `
						SELECT sum(i % 17) FROM range(250000) AS sample(i)`,
						nil, func(rows *sql.Rows) error {
							return rows.Scan(&value)
						})
					if err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
