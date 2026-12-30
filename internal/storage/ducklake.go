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
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/config"
	"github.com/championswimmer/duckparq/internal/diagnostics"
	"github.com/championswimmer/duckparq/internal/ingest"
)

var errDuckLakeCommitUncertain = errors.New("ducklake commit outcome uncertain")

const (
	defaultSnapshotExpireAge     = 24 * time.Hour
	DefaultDuckDBReadConcurrency = 2
	maxDuckDBReadConcurrency     = 8
	DefaultDuckDBMemoryLimit     = 512 << 20
	DefaultDuckDBThreads         = 2
	DefaultDuckDBMaxTempSize     = 2 << 30
	minDuckDBMemoryPerThread     = 128 << 20
	defaultCompactionMinFiles    = 8
	defaultCompactionMaxFileSize = 64 << 20
	defaultCompactionMaxFiles    = 64
)

// DuckDBResourceLimits bounds native DuckDB memory and spill usage.
type DuckDBResourceLimits struct {
	MemoryLimit          int64
	Threads              int
	TempDirectory        string
	MaxTempDirectorySize int64
}

// DuckLakeOptions configures a DuckLakeEngine backed by a local DuckLake catalog
// and day-partitioned Parquet data files on local disk or S3-compatible storage.
type DuckLakeOptions struct {
	CatalogPath           string
	DataPath              string
	S3                    config.S3Config
	ExtensionDir          string
	Retention             time.Duration
	SnapshotExpireAge     time.Duration
	CatalogBackupStore    ObjectStore
	CatalogBackupKey      string
	NowFunc               func() time.Time
	CompactionMinFiles    int
	CompactionMaxFileSize int64
	CompactionMaxFiles    int
	DuckDBMemoryLimit     int64
	DuckDBThreads         int
	DuckDBMaxTempSize     int64
	// MaxConcurrentReads bounds simultaneous DuckDB reads. Non-positive values
	// use DefaultDuckDBReadConcurrency and values above the hard cap are clamped.
	MaxConcurrentReads int
}

// MaintenanceReport summarizes the work performed by DuckLakeEngine.RunMaintenance.
type MaintenanceReport struct {
	SpansDeleted     int64
	MetricsDeleted   int64
	LogsDeleted      int64
	FilesRewritten   int64
	FilesMerged      int64
	SnapshotsExpired int64
	FilesCleaned     int64
	CatalogBackedUp  bool
	CatalogBackupKey string
	Stages           []MaintenanceStageReport
}

type MaintenanceStageReport struct {
	Name            string
	Outcome         string
	Elapsed         time.Duration
	RowsProcessed   int64
	FilesConsidered int64
	FilesProcessed  int64
	FilesCreated    int64
	BytesConsidered int64
	BytesProcessed  int64
	BytesCreated    int64
}

type CompactionReport struct {
	TablesChecked   int
	TablesCompacted int
	FilesConsidered int64
	BytesConsidered int64
	FilesMerged     int64
	FilesCreated    int64
	BytesMerged     int64
	BytesCreated    int64
	Elapsed         time.Duration
	AdmissionWait   time.Duration
}

type duckLakeFile struct {
	path string
	size int64
}

// DuckLakeEngine implements Engine and periodic lakehouse
// maintenance using embedded DuckDB + the DuckLake extension.
type DuckLakeEngine struct {
	poolMu                sync.RWMutex
	admission             *lakeAdmission
	db                    *sql.DB
	connector             *initializingDuckDBConnector
	poolErr               error
	openPool              func(duckDBConnectionSetup, int) (*sql.DB, *initializingDuckDBConnector, error)
	connectionSetup       duckDBConnectionSetup
	maxOpenConnections    int
	catalogPath           string
	dataPath              string
	tempDataDir           string
	tempCatalogDir        string
	duckDBTempDir         string
	isMemory              bool
	attachSQL             string
	s3Ready               bool
	retention             time.Duration
	snapshotExpireAge     time.Duration
	catalogBackupStore    ObjectStore
	catalogBackupKey      string
	nowFunc               func() time.Time
	compactionMinFiles    int
	compactionMaxFileSize int64
	compactionMaxFiles    int
	// tuningMu guards retention and the compaction* fields, which the admin
	// can change at runtime through the settings API.
	tuningMu                sync.RWMutex
	nextLogSequence         uint64
	diagnostics             engineDiagnosticState
	appenderClose           func(context.Context, *duckdb.Appender) error
	reattachCatalog         func(context.Context, *sql.Conn, string) error
	serviceIndex            serviceLastSeenIndex
	serviceIndexHook        func() error
	serviceIndexRebuildHook func(context.Context) error
	serviceIndexScanHook    func() error
	serviceDiscoveryHook    func(context.Context) error
	transactionCommit       func(context.Context, *sql.Conn) error
}

// InstallDuckDBExtensions installs and verifies the httpfs and ducklake extensions
// into extensionDir (or DuckDB's default extension directory when empty).
func InstallDuckDBExtensions(ctx context.Context, extensionDir string) error {
	connector, err := duckdb.NewConnector(":memory:", nil)
	if err != nil {
		return fmt.Errorf("open duckdb connector: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()

	if err := configureExtensionDir(ctx, db, extensionDir); err != nil {
		return err
	}

	for _, ext := range []string{"httpfs", "ducklake"} {
		if _, err := db.ExecContext(ctx, fmt.Sprintf("INSTALL %s; LOAD %s;", ext, ext)); err != nil {
			return fmt.Errorf("install/load duckdb extension %s: %w", ext, err)
		}
	}

	rows, err := db.QueryContext(ctx, "SELECT extension_name FROM duckdb_extensions() WHERE loaded = true AND extension_name IN ('httpfs', 'ducklake')")
	if err != nil {
		return fmt.Errorf("verify installed extensions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make(map[string]bool, 2)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("scan loaded extension: %w", err)
		}
		loaded[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate loaded extensions: %w", err)
	}
	if !loaded["httpfs"] || !loaded["ducklake"] {
		return fmt.Errorf("expected httpfs and ducklake loaded, got %v", loaded)
	}
	return nil
}

// NewDuckLakeEngine opens (or creates) a DuckLake catalog, configures S3 or local
// Parquet DATA_PATH with DATA_INLINING_ROW_LIMIT 0, and initializes day-partitioned telemetry tables.
func NewDuckLakeEngine(opts DuckLakeOptions) (*DuckLakeEngine, error) {
	ctx := context.Background()

	catalogPath := strings.TrimSpace(opts.CatalogPath)
	if catalogPath == "" {
		catalogPath = ":memory:"
	}
	isMemory := isInMemoryCatalog(catalogPath)

	var tempCatalogDir string
	actualCatalogPath := catalogPath
	if isMemory {
		dir, err := os.MkdirTemp("", "duckparq-catalog-*")
		if err != nil {
			return nil, fmt.Errorf("create temp catalog directory: %w", err)
		}
		tempCatalogDir = dir
		actualCatalogPath = filepath.Join(dir, "catalog.ducklake")
	} else {
		if err := os.MkdirAll(filepath.Dir(actualCatalogPath), 0o755); err != nil {
			return nil, fmt.Errorf("create ducklake catalog directory: %w", err)
		}
	}
	duckDBTempDir := filepath.Join(filepath.Dir(actualCatalogPath), "duckdb-tmp")
	if err := os.MkdirAll(duckDBTempDir, 0o755); err != nil {
		if tempCatalogDir != "" {
			_ = os.RemoveAll(tempCatalogDir)
		}
		return nil, fmt.Errorf("create duckdb temporary directory: %w", err)
	}

	cleanupTempDirs := func(tempDataDir string) {
		if tempCatalogDir != "" {
			_ = os.RemoveAll(tempCatalogDir)
		}
		if tempDataDir != "" {
			_ = os.RemoveAll(tempDataDir)
		}
	}

	var (
		dataPath    string
		tempDataDir string
		s3Ready     bool
		backupKey   = strings.TrimSpace(opts.CatalogBackupKey)
	)
	if err := ValidateS3Config(opts.S3); err == nil {
		s3Ready = true
		bucket := strings.TrimSpace(opts.S3.Bucket)
		prefix := strings.Trim(strings.TrimSpace(opts.S3.Prefix), "/")
		if prefix != "" {
			dataPath = fmt.Sprintf("s3://%s/%s/", bucket, prefix)
		} else {
			dataPath = fmt.Sprintf("s3://%s/", bucket)
		}
		if backupKey == "" {
			if prefix != "" {
				backupKey = prefix + "/_catalog/catalog.ducklake"
			} else {
				backupKey = "_catalog/catalog.ducklake"
			}
		}
	} else {
		dataPath = strings.TrimSpace(opts.DataPath)
		if dataPath == "" {
			if !isMemory {
				dataPath = filepath.Join(filepath.Dir(actualCatalogPath), "ducklake_data")
			} else {
				dir, err := os.MkdirTemp("", "duckparq-data-*")
				if err != nil {
					cleanupTempDirs("")
					return nil, fmt.Errorf("create temp ducklake data directory: %w", err)
				}
				tempDataDir = dir
				dataPath = dir
			}
		}
		if err := os.MkdirAll(dataPath, 0o755); err != nil {
			cleanupTempDirs(tempDataDir)
			return nil, fmt.Errorf("create ducklake data directory: %w", err)
		}
		dataPath = filepath.ToSlash(dataPath)
	}

	var secretSQL string
	if s3Ready {
		builtSecretSQL, err := BuildS3SecretSQL(opts.S3)
		if err != nil {
			cleanupTempDirs(tempDataDir)
			return nil, fmt.Errorf("build duckdb s3 secret: %w", err)
		}
		secretSQL = builtSecretSQL
	}

	extensionDirSQL, err := configureExtensionDirSQL(opts.ExtensionDir)
	if err != nil {
		cleanupTempDirs(tempDataDir)
		return nil, err
	}

	escapedCat, err := escapeDuckDBString(filepath.ToSlash(actualCatalogPath))
	if err != nil {
		cleanupTempDirs(tempDataDir)
		return nil, fmt.Errorf("invalid catalog path: %w", err)
	}
	escapedData, err := escapeDuckDBString(dataPath)
	if err != nil {
		cleanupTempDirs(tempDataDir)
		return nil, fmt.Errorf("invalid data path: %w", err)
	}

	// DATA_INLINING_ROW_LIMIT 0 ensures every flush writes Parquet files directly to DATA_PATH.
	attachSQL := fmt.Sprintf("ATTACH 'ducklake:%s' AS lake (DATA_PATH '%s', DATA_INLINING_ROW_LIMIT 0)", escapedCat, escapedData)
	readConcurrency := opts.MaxConcurrentReads
	if readConcurrency <= 0 {
		readConcurrency = DefaultDuckDBReadConcurrency
	}
	if readConcurrency > maxDuckDBReadConcurrency {
		readConcurrency = maxDuckDBReadConcurrency
	}
	connectionSetup := duckDBConnectionSetup{
		extensionDirSQL: extensionDirSQL,
		attachSQL:       attachSQL,
		secretSQL:       secretSQL,
		s3Ready:         s3Ready,
	}
	connectionSetup.resources, err = normalizeDuckDBResourceLimits(
		opts.DuckDBMemoryLimit,
		opts.DuckDBThreads,
		opts.DuckDBMaxTempSize,
		duckDBTempDir,
	)
	if err != nil {
		cleanupTempDirs(tempDataDir)
		return nil, err
	}
	db, connector, err := openDuckDBPool(connectionSetup, readConcurrency)
	if err != nil {
		cleanupTempDirs(tempDataDir)
		return nil, fmt.Errorf("open duckdb connector: %w", err)
	}

	retention := opts.Retention
	if retention < 0 {
		retention = 0
	}
	snapshotExpireAge := opts.SnapshotExpireAge
	if snapshotExpireAge <= 0 {
		snapshotExpireAge = defaultSnapshotExpireAge
	}
	nowFunc := opts.NowFunc
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	compactionMinFiles := opts.CompactionMinFiles
	if compactionMinFiles <= 0 {
		compactionMinFiles = defaultCompactionMinFiles
	}
	compactionMaxFileSize := opts.CompactionMaxFileSize
	if compactionMaxFileSize <= 0 {
		compactionMaxFileSize = defaultCompactionMaxFileSize
	}
	compactionMaxFiles := opts.CompactionMaxFiles
	if compactionMaxFiles <= 0 {
		compactionMaxFiles = defaultCompactionMaxFiles
	}

	engine := &DuckLakeEngine{
		admission:             newLakeAdmission(readConcurrency),
		db:                    db,
		connector:             connector,
		openPool:              openDuckDBPool,
		connectionSetup:       connectionSetup,
		maxOpenConnections:    readConcurrency,
		catalogPath:           actualCatalogPath,
		dataPath:              dataPath,
		tempDataDir:           tempDataDir,
		tempCatalogDir:        tempCatalogDir,
		duckDBTempDir:         duckDBTempDir,
		isMemory:              isMemory,
		attachSQL:             attachSQL,
		s3Ready:               s3Ready,
		retention:             retention,
		snapshotExpireAge:     snapshotExpireAge,
		catalogBackupStore:    opts.CatalogBackupStore,
		catalogBackupKey:      backupKey,
		nowFunc:               nowFunc,
		compactionMinFiles:    compactionMinFiles,
		compactionMaxFileSize: compactionMaxFileSize,
		compactionMaxFiles:    compactionMaxFiles,
		diagnostics:           newEngineDiagnosticState(),
	}

	hadTelemetry, err := engine.telemetryTablesPresent(ctx)
	if err != nil {
		_ = engine.Close()
		return nil, err
	}
	if err := engine.initSchema(ctx); err != nil {
		_ = engine.Close()
		return nil, err
	}
	if err := engine.initServiceLastSeenIndex(ctx, hadTelemetry); err != nil {
		_ = engine.Close()
		return nil, err
	}
	return engine, nil
}

// S3Ready reports whether S3 object storage is configured for DuckLake DATA_PATH.
func (e *DuckLakeEngine) S3Ready() bool {
	return e.s3Ready
}

func (e *DuckLakeEngine) databaseMust() *sql.DB {
	e.poolMu.RLock()
	defer e.poolMu.RUnlock()
	return e.db
}

func (e *DuckLakeEngine) poolStateError() error {
	e.poolMu.RLock()
	defer e.poolMu.RUnlock()
	if e.poolErr != nil {
		return e.poolErr
	}
	if e.db == nil {
		return errEngineClosed
	}
	return nil
}

func (e *DuckLakeEngine) resetConnectionPool() error {
	openPool := e.openPool
	newDB, newConnector, openErr := openPool(e.connectionSetup, e.maxOpenConnections)
	if openErr == nil && (newDB == nil || newConnector == nil) {
		openErr = errors.New("replacement pool opener returned incomplete resources")
	}
	if openErr != nil {
		terminalErr := fmt.Errorf("duckdb pool reset failed: %w", openErr)
		e.poolMu.Lock()
		e.poolErr = terminalErr
		e.poolMu.Unlock()
		return terminalErr
	}

	validationCtx, cancel := context.WithTimeout(context.Background(), QueryTimeout)
	validationErr := validateDuckDBPool(validationCtx, newDB)
	cancel()
	if validationErr != nil {
		newConnector.Invalidate()
		_ = newDB.Close()
		terminalErr := fmt.Errorf("duckdb replacement pool validation failed: %w", validationErr)
		e.poolMu.Lock()
		e.poolErr = terminalErr
		e.poolMu.Unlock()
		return terminalErr
	}

	e.poolMu.Lock()
	oldDB := e.db
	oldConnector := e.connector
	e.db = newDB
	e.connector = newConnector
	e.poolErr = nil
	e.poolMu.Unlock()

	if oldConnector != nil {
		oldConnector.Invalidate()
	}
	if oldDB != nil {
		return oldDB.Close()
	}
	return nil
}

func configureExtensionDir(ctx context.Context, db *sql.DB, extensionDir string) error {
	query, err := configureExtensionDirSQL(extensionDir)
	if err != nil {
		return err
	}
	if query == "" {
		return nil
	}
	if _, err := db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("set duckdb extension_directory: %w", err)
	}
	return nil
}

func configureExtensionDirSQL(extensionDir string) (string, error) {
	dir := strings.TrimSpace(extensionDir)
	if dir == "" {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create duckdb extension directory: %w", err)
	}
	escaped, err := escapeDuckDBString(filepath.ToSlash(dir))
	if err != nil {
		return "", fmt.Errorf("invalid duckdb extension directory: %w", err)
	}
	return fmt.Sprintf("SET extension_directory = '%s'", escaped), nil
}

func loadDuckDBExtension(ctx context.Context, db *sql.DB, ext string) error {
	if _, err := db.ExecContext(ctx, "LOAD "+ext); err == nil {
		return nil
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("INSTALL %s; LOAD %s;", ext, ext)); err != nil {
		return fmt.Errorf("load duckdb extension %s: %w", ext, err)
	}
	return nil
}

func isInMemoryCatalog(path string) bool {
	return path == ":memory:" || strings.HasPrefix(path, ":memory:?")
}

func (e *DuckLakeEngine) initSchema(ctx context.Context) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS lake.spans (
	trace_id VARCHAR NOT NULL,
	span_id VARCHAR NOT NULL,
	parent_span_id VARCHAR NOT NULL,
	service_name VARCHAR NOT NULL,
	name VARCHAR NOT NULL,
	kind VARCHAR NOT NULL,
	start_time TIMESTAMP NOT NULL,
	end_time TIMESTAMP NOT NULL,
	duration_ms DOUBLE NOT NULL,
	status_code VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL,
	trace_state VARCHAR NOT NULL DEFAULT '',
	status_message VARCHAR NOT NULL DEFAULT '',
	scope_name VARCHAR NOT NULL DEFAULT '',
	scope_version VARCHAR NOT NULL DEFAULT '',
	events VARCHAR NOT NULL DEFAULT '[]',
	links VARCHAR NOT NULL DEFAULT '[]'
);
ALTER TABLE lake.spans SET PARTITIONED BY (year(start_time), month(start_time), day(start_time));

CREATE TABLE IF NOT EXISTS lake.metrics (
	name VARCHAR NOT NULL,
	service_name VARCHAR NOT NULL,
	type VARCHAR NOT NULL,
	timestamp TIMESTAMP NOT NULL,
	value DOUBLE NOT NULL,
	unit VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL,
	start_time TIMESTAMP,
	aggregation_temporality VARCHAR NOT NULL DEFAULT '',
	is_monotonic BOOLEAN NOT NULL DEFAULT FALSE,
	scope_name VARCHAR NOT NULL DEFAULT '',
	scope_version VARCHAR NOT NULL DEFAULT '',
	histogram VARCHAR NOT NULL DEFAULT ''
);
ALTER TABLE lake.metrics SET PARTITIONED BY (year(timestamp), month(timestamp), day(timestamp));

CREATE TABLE IF NOT EXISTS lake.logs (
	timestamp TIMESTAMP NOT NULL,
	service_name VARCHAR NOT NULL,
	severity VARCHAR NOT NULL,
	body VARCHAR NOT NULL,
	trace_id VARCHAR NOT NULL,
	span_id VARCHAR NOT NULL,
	attributes VARCHAR NOT NULL,
	observed_timestamp TIMESTAMP,
	severity_number INTEGER NOT NULL DEFAULT 0,
	event_name VARCHAR NOT NULL DEFAULT '',
	scope_name VARCHAR NOT NULL DEFAULT '',
	scope_version VARCHAR NOT NULL DEFAULT '',
	log_id VARCHAR NOT NULL DEFAULT '',
	log_sequence UBIGINT NOT NULL DEFAULT 0
);
ALTER TABLE lake.logs SET PARTITIONED BY (year(timestamp), month(timestamp), day(timestamp));`

	if _, err := e.databaseMust().ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("initialize ducklake schema: %w", err)
	}
	if err := e.migrateLogSearchColumns(ctx); err != nil {
		return err
	}
	return nil
}

func (e *DuckLakeEngine) migrateLogSearchColumns(ctx context.Context) error {
	columns, err := e.logColumnNames(ctx)
	if err != nil {
		return err
	}
	if !columns["log_id"] {
		if _, err := e.databaseMust().ExecContext(ctx, "ALTER TABLE lake.logs ADD COLUMN log_id VARCHAR NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("add logs.log_id: %w", err)
		}
	}
	if !columns["log_sequence"] {
		if _, err := e.databaseMust().ExecContext(ctx, "ALTER TABLE lake.logs ADD COLUMN log_sequence UBIGINT NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("add logs.log_sequence: %w", err)
		}
	}
	if _, err := e.databaseMust().ExecContext(ctx, "UPDATE lake.logs SET log_id = 'legacy-' || CAST(uuid() AS VARCHAR) WHERE log_id = ''"); err != nil {
		return fmt.Errorf("backfill logs.log_id: %w", err)
	}
	var sequence uint64
	if err := e.databaseMust().QueryRowContext(ctx, "SELECT COALESCE(MAX(log_sequence), 0) FROM lake.logs").Scan(&sequence); err != nil {
		return fmt.Errorf("read max log sequence: %w", err)
	}
	e.nextLogSequence = sequence
	return nil
}

func (e *DuckLakeEngine) logColumnNames(ctx context.Context) (map[string]bool, error) {
	rows, err := e.databaseMust().QueryContext(ctx, "SELECT name FROM pragma_table_info('lake.logs')")
	if err != nil {
		return nil, fmt.Errorf("inspect lake.logs columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan lake.logs column: %w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate lake.logs columns: %w", err)
	}
	return columns, nil
}

// FlushBatch satisfies ingest.Flusher by atomically appending buffered signals into DuckLake.
func (e *DuckLakeEngine) FlushBatch(ctx context.Context, batch ingest.Batch) (retErr error) {
	if batch.Total() == 0 {
		return nil
	}
	admissionStart := time.Now()
	release, err := e.beginWrite(ctx)
	admissionWait := time.Since(admissionStart)
	if err != nil {
		e.diagnostics.failedAdmission("flush", admissionWait, err)
		return err
	}
	started := time.Now()
	e.diagnostics.acquired("flush", admissionWait)
	defer func() {
		e.diagnostics.finished("flush", time.Since(started), retErr)
		release()
	}()

	conn, err := e.databaseMust().Conn(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("acquire duckdb conn for batch flush: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var indexCommit serviceIndexCommit
	err = e.runTransaction(ctx, conn, func() error {
		if err := e.appendSpansOnConn(ctx, conn, batch.Spans); err != nil {
			return err
		}
		if err := e.appendMetricsOnConn(ctx, conn, batch.Metrics); err != nil {
			return err
		}
		if err := e.appendLogsOnConn(ctx, conn, batch.Logs); err != nil {
			return err
		}
		var err error
		indexCommit, err = e.updateServiceIndexInTx(ctx, batch)
		return err
	})
	if err == nil {
		e.publishServiceIndexCommit(indexCommit)
	} else if errors.Is(err, errDuckLakeCommitUncertain) {
		if invalidateErr := e.invalidateServiceIndexLocked(context.WithoutCancel(ctx)); invalidateErr != nil {
			return errors.Join(err, fmt.Errorf("invalidate service index after uncertain commit: %w", invalidateErr))
		}
	}
	return err
}

func (e *DuckLakeEngine) InsertSpans(ctx context.Context, spans []ingest.Span) error {
	return e.insertWithConn(ctx, ingest.Batch{Spans: spans}, func(conn *sql.Conn) error {
		return e.appendSpansOnConn(ctx, conn, spans)
	})
}

func (e *DuckLakeEngine) InsertMetrics(ctx context.Context, metrics []ingest.MetricPoint) error {
	return e.insertWithConn(ctx, ingest.Batch{Metrics: metrics}, func(conn *sql.Conn) error {
		return e.appendMetricsOnConn(ctx, conn, metrics)
	})
}

func (e *DuckLakeEngine) InsertLogs(ctx context.Context, logs []ingest.LogRecord) error {
	return e.insertWithConn(ctx, ingest.Batch{Logs: logs}, func(conn *sql.Conn) error {
		return e.appendLogsOnConn(ctx, conn, logs)
	})
}

func (e *DuckLakeEngine) insertWithConn(ctx context.Context, batch ingest.Batch, fn func(*sql.Conn) error) (retErr error) {
	if batch.Total() == 0 {
		return nil
	}
	release, err := e.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer release()

	conn, err := e.databaseMust().Conn(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("acquire duckdb conn: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var indexCommit serviceIndexCommit
	err = e.runTransaction(ctx, conn, func() error {
		if err := fn(conn); err != nil {
			return err
		}
		var err error
		indexCommit, err = e.updateServiceIndexInTx(ctx, batch)
		return err
	})
	if err == nil {
		e.publishServiceIndexCommit(indexCommit)
	} else if errors.Is(err, errDuckLakeCommitUncertain) {
		if invalidateErr := e.invalidateServiceIndexLocked(context.WithoutCancel(ctx)); invalidateErr != nil {
			return errors.Join(err, fmt.Errorf("invalidate service index after uncertain commit: %w", invalidateErr))
		}
	}
	return err
}

func (e *DuckLakeEngine) withLakeAppender(ctx context.Context, conn *sql.Conn, table string, fn func(*duckdb.Appender) error) error {
	return conn.Raw(func(driverConn any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if generated, ok := driverConn.(*generationDuckDBConn); ok {
			underlying, err := generated.underlying()
			if err != nil {
				return err
			}
			driverConn = underlying
		}
		dc, ok := driverConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection type %T", driverConn)
		}
		appender, err := duckdb.NewAppender(dc, "lake", "main", table)
		if err != nil {
			return fmt.Errorf("create ducklake appender for %s: %w", table, err)
		}
		appendErr := fn(appender)
		closeFn := e.appenderClose
		if closeFn == nil {
			closeFn = func(ctx context.Context, appender *duckdb.Appender) error {
				return appender.CloseWithCancel(ctx)
			}
		}
		closeErr := closeFn(ctx, appender)
		if closeErr != nil {
			closeErr = fmt.Errorf("close ducklake appender for %s: %w", table, closeErr)
		}
		return errors.Join(appendErr, closeErr)
	})
}

func discardDuckDBConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
}

func (e *DuckLakeEngine) runTransaction(ctx context.Context, conn *sql.Conn, fn func() error) error {
	if _, err := conn.ExecContext(ctx, "BEGIN TRANSACTION"); err != nil {
		if ctx.Err() != nil {
			discardDuckDBConn(conn)
		}
		return fmt.Errorf("begin ducklake transaction: %w", contextOrError(ctx, err))
	}

	if err := fn(); err != nil {
		rollbackErr := rollbackDuckDBTransaction(ctx, conn)
		return errors.Join(err, rollbackErr)
	}
	if err := ctx.Err(); err != nil {
		rollbackErr := rollbackDuckDBTransaction(ctx, conn)
		return errors.Join(err, rollbackErr)
	}

	commit := e.transactionCommit
	if commit == nil {
		commit = func(ctx context.Context, conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, "COMMIT TRANSACTION")
			return err
		}
	}
	err := commit(ctx, conn)
	if err == nil {
		return nil
	}
	// A commit error leaves its outcome uncertain. Never put that physical
	// connection back in the pool; close it to force DuckDB-side rollback.
	discardDuckDBConn(conn)
	return fmt.Errorf("commit ducklake batch: %w: %w", errDuckLakeCommitUncertain, contextOrError(ctx, err))
}

func rollbackDuckDBTransaction(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, "ROLLBACK TRANSACTION")
	if err == nil {
		return nil
	}
	// Cancellation or rollback failure leaves transaction state uncertain.
	// Discarding the physical connection is the only safe recovery path.
	discardDuckDBConn(conn)
	return fmt.Errorf("rollback ducklake transaction: %w", contextOrError(ctx, err))
}

func (e *DuckLakeEngine) appendSpansOnConn(ctx context.Context, conn *sql.Conn, spans []ingest.Span) error {
	if len(spans) == 0 {
		return nil
	}
	return e.withLakeAppender(ctx, conn, "spans", func(a *duckdb.Appender) error {
		for _, s := range spans {
			if err := ctx.Err(); err != nil {
				return err
			}
			attrs, err := encodeAttributes(s.Attributes)
			if err != nil {
				return fmt.Errorf("encode span attributes: %w", err)
			}
			eventsJSON, err := encodeJSONSlice(s.Events)
			if err != nil {
				return fmt.Errorf("encode span events: %w", err)
			}
			linksJSON, err := encodeJSONSlice(s.Links)
			if err != nil {
				return fmt.Errorf("encode span links: %w", err)
			}
			if err := a.AppendRow(
				s.TraceID,
				s.SpanID,
				s.ParentSpanID,
				s.ServiceName,
				s.Name,
				s.Kind,
				s.StartTime.UTC(),
				s.EndTime.UTC(),
				s.DurationMs,
				s.StatusCode,
				attrs,
				s.TraceState,
				s.StatusMessage,
				s.ScopeName,
				s.ScopeVersion,
				eventsJSON,
				linksJSON,
			); err != nil {
				return fmt.Errorf("append span row: %w", err)
			}
		}
		return nil
	})
}

func (e *DuckLakeEngine) appendMetricsOnConn(ctx context.Context, conn *sql.Conn, metrics []ingest.MetricPoint) error {
	if len(metrics) == 0 {
		return nil
	}
	return e.withLakeAppender(ctx, conn, "metrics", func(a *duckdb.Appender) error {
		for _, m := range metrics {
			if err := ctx.Err(); err != nil {
				return err
			}
			attrs, err := encodeAttributes(m.Attributes)
			if err != nil {
				return fmt.Errorf("encode metric attributes: %w", err)
			}
			histJSON, err := encodeHistogram(m.Histogram)
			if err != nil {
				return fmt.Errorf("encode metric histogram: %w", err)
			}
			if err := a.AppendRow(
				m.Name,
				m.ServiceName,
				m.Type,
				m.Timestamp.UTC(),
				m.Value,
				m.Unit,
				attrs,
				nullableTimeValue(m.StartTime),
				m.AggregationTemporality,
				m.IsMonotonic,
				m.ScopeName,
				m.ScopeVersion,
				histJSON,
			); err != nil {
				return fmt.Errorf("append metric row: %w", err)
			}
		}
		return nil
	})
}

func (e *DuckLakeEngine) appendLogsOnConn(ctx context.Context, conn *sql.Conn, logs []ingest.LogRecord) error {
	if len(logs) == 0 {
		return nil
	}
	return e.withLakeAppender(ctx, conn, "logs", func(a *duckdb.Appender) error {
		for _, l := range logs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if l.Sequence == 0 {
				e.nextLogSequence++
				l.Sequence = e.nextLogSequence
			} else if l.Sequence > e.nextLogSequence {
				e.nextLogSequence = l.Sequence
			}
			if l.ID == "" {
				l.ID = fmt.Sprintf("%020d", l.Sequence)
			}
			attrs, err := encodeAttributes(l.Attributes)
			if err != nil {
				return fmt.Errorf("encode log attributes: %w", err)
			}
			if err := a.AppendRow(
				l.Timestamp.UTC(),
				l.ServiceName,
				l.Severity,
				l.Body,
				l.TraceID,
				l.SpanID,
				attrs,
				nullableTimeValue(l.ObservedTimestamp),
				l.SeverityNumber,
				l.EventName,
				l.ScopeName,
				l.ScopeVersion,
				l.ID,
				l.Sequence,
			); err != nil {
				return fmt.Errorf("append log row: %w", err)
			}
		}
		return nil
	})
}

// Services returns distinct non-empty service names across all DuckLake tables, sorted ascending.
func (e *DuckLakeEngine) Services(ctx context.Context) ([]string, error) {
	return e.ServicesWithParams(ctx, QueryParams{})
}

// ServicesWithParams returns distinct non-empty service names matching optional Start/End bounds, sorted ascending.
func (e *DuckLakeEngine) ServicesWithParams(ctx context.Context, params QueryParams) ([]string, error) {
	return serviceNames(e.ServiceLastSeen(ctx, params))
}

func (e *DuckLakeEngine) ServiceLastSeen(ctx context.Context, params QueryParams) (seen map[string]time.Time, retErr error) {
	admissionDone := diagnostics.StartStage(ctx, diagnostics.StageEngineAdmission)
	startRebuild := false
	if params.TaggedServices != nil && len(params.TaggedServices) == 0 {
		finish, err := e.beginOperation(ctx)
		if err != nil {
			admissionDone()
			e.diagnostics.failedAdmission("service_discovery", 0, err)
			return nil, err
		}
		finish()
		admissionDone()
		e.serviceIndex.snapshotHits.Add(1)
		e.diagnostics.fastOperation("service_discovery")
		return map[string]time.Time{}, nil
	}
	if params.Start.IsZero() && params.End.IsZero() {
		finish, err := e.beginOperation(ctx)
		if err != nil {
			admissionDone()
			e.diagnostics.failedAdmission("service_discovery", 0, err)
			return nil, err
		}
		if snapshot, generation, valid := e.serviceIndex.snapshot(); valid {
			finish()
			admissionDone()
			e.serviceIndex.snapshotHits.Add(1)
			e.diagnostics.fastOperation("service_discovery")
			result := make(map[string]time.Time, len(snapshot))
			for service, lastSeen := range snapshot {
				if params.MatchesService(service) {
					result[service] = lastSeen
				}
			}
			_ = generation
			return result, nil
		}
		finish()
		e.serviceIndex.fallbacks.Add(1)
		startRebuild = true
	}

	admissionStart := time.Now()
	ctx, release, err := e.beginRead(ctx)
	admissionWait := time.Since(admissionStart)
	admissionDone()
	if err != nil {
		e.diagnostics.failedAdmission("service_discovery", admissionWait, err)
		return nil, err
	}
	started := time.Now()
	e.diagnostics.acquired("service_discovery", admissionWait)
	defer func() {
		e.diagnostics.finished("service_discovery", time.Since(started), retErr)
		release()
	}()
	unfiltered := startRebuild && params.Service == "" && params.TaggedServices == nil
	ownsRebuild := false
	if startRebuild {
		if unfiltered {
			var done <-chan struct{}
			ownsRebuild, done = e.claimServiceIndexRebuild()
			if !ownsRebuild && done != nil {
				select {
				case <-done:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if snapshot, _, valid := e.serviceIndex.snapshot(); valid {
					result := make(map[string]time.Time, len(snapshot))
					for service, lastSeen := range snapshot {
						if params.MatchesService(service) {
							result[service] = lastSeen
						}
					}
					return result, nil
				}
			} else if !ownsRebuild {
				if snapshot, _, valid := e.serviceIndex.snapshot(); valid {
					result := make(map[string]time.Time, len(snapshot))
					for service, lastSeen := range snapshot {
						if params.MatchesService(service) {
							result[service] = lastSeen
						}
					}
					return result, nil
				}
			}
		} else {
			e.startServiceIndexRebuild()
		}
	}

	seen, err = e.serviceLastSeenExact(ctx, params)
	if ownsRebuild {
		rebuildErr := err
		if rebuildErr == nil {
			// Use the initiating exact fallback as the sole full rebuild scan.
			rebuildErr = e.publishExactServiceIndexRebuild(ctx, seen)
		}
		e.finishServiceIndexRebuild()
		e.recordServiceIndexRebuild(rebuildErr)
		if rebuildErr != nil {
			e.startServiceIndexRebuild()
		}
	}
	return seen, err
}

func (e *DuckLakeEngine) serviceLastSeenExact(ctx context.Context, params QueryParams) (map[string]time.Time, error) {
	if e.serviceDiscoveryHook != nil {
		if err := e.serviceDiscoveryHook(ctx); err != nil {
			return nil, err
		}
	}
	var parts []string
	var args []any
	for _, sig := range allSignals {
		spec := signalSpecs[sig]
		conds, bindings := serviceTimeClauses(spec, params)
		conds = append(conds, "service_name <> ''")
		args = append(args, bindings...)
		parts = append(parts, fmt.Sprintf("SELECT service_name, max(%s) AS last_seen FROM lake.%s WHERE %s GROUP BY service_name", spec.tsCol, spec.table, strings.Join(conds, " AND ")))
	}
	connectionDone := diagnostics.StartStage(ctx, diagnostics.StageConnection)
	conn, err := e.databaseMust().Conn(ctx)
	connectionDone()
	if err != nil {
		return nil, fmt.Errorf("acquire duckdb conn for services: %w", err)
	}
	defer func() { _ = conn.Close() }()

	q := fmt.Sprintf("SELECT service_name, max(last_seen) FROM (%s) GROUP BY service_name", strings.Join(parts, " UNION ALL "))
	sqlDone := diagnostics.StartStage(ctx, diagnostics.StageSQL)
	rows, err := conn.QueryContext(ctx, q, args...)
	sqlDone()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("query ducklake services: %w", err)
	}
	defer func() { _ = rows.Close() }()

	rowsDone := diagnostics.StartStage(ctx, diagnostics.StageRows)
	defer rowsDone()
	services := map[string]time.Time{}
	for rows.Next() {
		var svc string
		var seen time.Time
		if err := rows.Scan(&svc, &seen); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("scan ducklake service: %w", err)
		}
		services[svc] = seen.UTC()
	}
	if err := rows.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("iterate ducklake services: %w", err)
	}
	return services, nil
}

func (e *DuckLakeEngine) QuerySpans(ctx context.Context, params QueryParams) ([]ingest.Span, error) {
	return queryLakeRows(e, ctx, ingest.SignalTraces, params, scanIngestSpan)
}

func (e *DuckLakeEngine) QueryTraces(ctx context.Context, params QueryParams) (TraceSearchResult, error) {
	limit := normalizeLimit(params.Limit, 100)
	query, args, err := traceSearchSQL(params, limit+1)
	if err != nil {
		return TraceSearchResult{}, err
	}
	ctx, release, err := e.beginRead(ctx)
	if err != nil {
		return TraceSearchResult{}, err
	}
	defer release()

	rows, err := e.databaseMust().QueryContext(ctx, query, args...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TraceSearchResult{}, ctxErr
		}
		return TraceSearchResult{}, fmt.Errorf("query grouped traces: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := TraceSearchResult{Traces: make([]TraceSummary, 0, limit)}
	for rows.Next() {
		var summary TraceSummary
		var spanCount, serviceCount, errorCount int64
		if err := rows.Scan(
			&summary.TraceID,
			&summary.RootSpanID,
			&summary.RootService,
			&summary.RootOperation,
			&summary.RootCondition,
			&summary.StartTime,
			&summary.EndTime,
			&summary.ElapsedMs,
			&spanCount,
			&serviceCount,
			&errorCount,
		); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return TraceSearchResult{}, ctxErr
			}
			return TraceSearchResult{}, fmt.Errorf("scan grouped trace: %w", err)
		}
		summary.StartTime = summary.StartTime.UTC()
		summary.EndTime = summary.EndTime.UTC()
		summary.SpanCount = int(spanCount)
		summary.ServiceCount = int(serviceCount)
		summary.ErrorCount = int(errorCount)
		result.Traces = append(result.Traces, summary)
	}
	if err := rows.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TraceSearchResult{}, ctxErr
		}
		return TraceSearchResult{}, fmt.Errorf("iterate grouped traces: %w", err)
	}
	if len(result.Traces) > limit {
		result.Traces = result.Traces[:limit]
		result.NextCursor = encodeTraceCursor(result.Traces[len(result.Traces)-1])
	}
	return result, nil
}

func (e *DuckLakeEngine) QueryTrace(ctx context.Context, params TraceDetailParams) (TraceDetailResult, error) {
	traceID := params.TraceID
	limit := normalizeLimit(params.Limit, 100)
	query, args := traceDetailSQL(params, limit+1)

	ctx, release, err := e.beginRead(ctx)
	if err != nil {
		return TraceDetailResult{}, err
	}
	defer release()
	rows, err := e.databaseMust().QueryContext(ctx, query, args...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TraceDetailResult{}, ctxErr
		}
		return TraceDetailResult{}, fmt.Errorf("query exact trace %q: %w", traceID, err)
	}
	defer func() { _ = rows.Close() }()

	result := TraceDetailResult{TraceID: traceID, Spans: make([]ingest.Span, 0, limit)}
	for rows.Next() {
		span, err := scanIngestSpan(rows)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return TraceDetailResult{}, ctxErr
			}
			return TraceDetailResult{}, fmt.Errorf("scan exact trace %q: %w", traceID, err)
		}
		result.Spans = append(result.Spans, span)
	}
	if err := rows.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return TraceDetailResult{}, ctxErr
		}
		return TraceDetailResult{}, fmt.Errorf("iterate exact trace %q: %w", traceID, err)
	}
	if len(result.Spans) > limit {
		result.Spans = result.Spans[:limit]
		result.Truncated = true
	}
	return result, nil
}

func traceSearchSQL(params QueryParams, fetchLimit int) (string, []any, error) {
	cursor, err := decodeTraceCursor(params.Cursor)
	if err != nil {
		return "", nil, err
	}
	spec := signalSpecs[ingest.SignalTraces]
	conds, args := signalFilterClauses(ingest.SignalTraces, spec, params)
	if len(conds) == 0 {
		conds = []string{"TRUE"}
	}
	// The candidate traces' spans are read again to summarize whole traces.
	// trace_id IN (subquery) cannot prune files, so without a time bound this
	// read opens every retained span file; pad the search window instead.
	spanWindow, spanArgs := traceSpanWindowClauses(params.Start, params.End, TraceSpanWindowPadding)
	args = append(args, spanArgs...)

	query := fmt.Sprintf(`WITH candidates AS MATERIALIZED (
	SELECT DISTINCT trace_id
	FROM lake.spans
	WHERE %s
), deduplicated AS MATERIALIZED (
	SELECT * EXCLUDE (duplicate_rank)
	FROM (
		SELECT *,
			row_number() OVER (
				PARTITION BY trace_id, span_id
				ORDER BY start_time, end_time, parent_span_id, service_name, name,
					kind, duration_ms, status_code, attributes, trace_state,
					status_message, scope_name, scope_version, events, links
			) AS duplicate_rank
		FROM lake.spans
		WHERE trace_id IN (SELECT trace_id FROM candidates)%s
	)
	WHERE duplicate_rank = 1
), aggregates AS (
	SELECT trace_id,
		min(start_time) AS trace_start,
		max(end_time) AS trace_end,
		date_diff('microsecond', min(start_time), max(end_time)) / 1000.0 AS elapsed_ms,
		count(*) AS span_count,
		count(DISTINCT service_name) AS service_count,
		count(*) FILTER (WHERE upper(status_code) = 'ERROR') AS error_count,
		count(*) FILTER (WHERE parent_span_id = '') AS root_count
	FROM deduplicated
	GROUP BY trace_id
), representatives AS (
	SELECT trace_id, span_id, service_name, name
	FROM (
		SELECT *,
			row_number() OVER (
				PARTITION BY trace_id
				ORDER BY CASE WHEN parent_span_id = '' THEN 0 ELSE 1 END,
					start_time, span_id, end_time, parent_span_id, service_name,
					name, kind, duration_ms, status_code, attributes, trace_state,
					status_message, scope_name, scope_version, events, links
			) AS representative_rank
		FROM deduplicated
	)
	WHERE representative_rank = 1
)
SELECT a.trace_id, r.span_id, r.service_name, r.name,
	CASE a.root_count
		WHEN 0 THEN 'missing'
		WHEN 1 THEN 'single'
		ELSE 'multiple'
	END AS root_condition,
	a.trace_start, a.trace_end, a.elapsed_ms,
	a.span_count, a.service_count, a.error_count
FROM aggregates a
JOIN representatives r USING (trace_id)
WHERE TRUE`, strings.Join(conds, " AND "), spanWindow)
	summaryConds := make([]string, 0, 4)
	if params.HasError != nil {
		if *params.HasError {
			summaryConds = append(summaryConds, "a.error_count > 0")
		} else {
			summaryConds = append(summaryConds, "a.error_count = 0")
		}
	}
	if params.MinElapsedMs != nil {
		summaryConds = append(summaryConds, "a.elapsed_ms >= ?")
		args = append(args, *params.MinElapsedMs)
	}
	if params.MaxElapsedMs != nil {
		summaryConds = append(summaryConds, "a.elapsed_ms <= ?")
		args = append(args, *params.MaxElapsedMs)
	}
	if !cursor.StartTime.IsZero() {
		summaryConds = append(summaryConds, `(a.trace_start < ? OR (a.trace_start = ? AND a.trace_id > ?))`)
		args = append(args, cursor.StartTime, cursor.StartTime, cursor.TraceID)
	}
	if len(summaryConds) > 0 {
		query += " AND " + strings.Join(summaryConds, " AND ")
	}
	query += `
ORDER BY a.trace_start DESC, a.trace_id ASC
LIMIT ?`
	args = append(args, fetchLimit)
	return query, args, nil
}

// traceSpanWindowClauses bounds span start_time to [start-pad, end+pad]; a zero
// start or end leaves that side open. The result is "" or " AND ..." clauses.
func traceSpanWindowClauses(start, end time.Time, pad time.Duration) (string, []any) {
	var b strings.Builder
	var args []any
	if !start.IsZero() {
		b.WriteString(" AND start_time >= ?")
		args = append(args, start.Add(-pad).UTC().Truncate(time.Microsecond))
	}
	if !end.IsZero() {
		b.WriteString(" AND start_time <= ?")
		args = append(args, end.Add(pad).UTC().Truncate(time.Microsecond))
	}
	return b.String(), args
}

func traceDetailSQL(params TraceDetailParams, fetchLimit int) (string, []any) {
	window, windowArgs := traceSpanWindowClauses(params.Start, params.End, 0)
	query := fmt.Sprintf(`WITH deduplicated AS (
	SELECT %s
	FROM (
		SELECT *,
			row_number() OVER (
				PARTITION BY trace_id, span_id
				ORDER BY start_time, end_time, parent_span_id, service_name, name,
					kind, duration_ms, status_code, attributes, trace_state,
					status_message, scope_name, scope_version, events, links
			) AS duplicate_rank
		FROM lake.spans
		WHERE trace_id = ?%s
	)
	WHERE duplicate_rank = 1
)
SELECT %s
FROM deduplicated
ORDER BY start_time ASC, span_id ASC, end_time, service_name, name
LIMIT ?`, signalSpecs[ingest.SignalTraces].exportCols, window, signalSpecs[ingest.SignalTraces].exportCols)
	args := append([]any{params.TraceID}, windowArgs...)
	return query, append(args, fetchLimit)
}

func scanIngestSpan(rows *sql.Rows) (ingest.Span, error) {
	var s ingest.Span
	var rawAttrs string
	var traceState, statusMsg, scopeName, scopeVersion, rawEvents, rawLinks sql.NullString
	if err := rows.Scan(
		&s.TraceID,
		&s.SpanID,
		&s.ParentSpanID,
		&s.ServiceName,
		&s.Name,
		&s.Kind,
		&s.StartTime,
		&s.EndTime,
		&s.DurationMs,
		&s.StatusCode,
		&rawAttrs,
		&traceState,
		&statusMsg,
		&scopeName,
		&scopeVersion,
		&rawEvents,
		&rawLinks,
	); err != nil {
		return ingest.Span{}, err
	}
	attrs, err := decodeAttributes(rawAttrs)
	if err != nil {
		return ingest.Span{}, err
	}
	events, err := decodeSpanEvents(rawEvents.String)
	if err != nil {
		return ingest.Span{}, err
	}
	links, err := decodeSpanLinks(rawLinks.String)
	if err != nil {
		return ingest.Span{}, err
	}
	s.StartTime = s.StartTime.UTC()
	s.EndTime = s.EndTime.UTC()
	s.TraceState = traceState.String
	s.StatusMessage = statusMsg.String
	s.ScopeName = scopeName.String
	s.ScopeVersion = scopeVersion.String
	s.Attributes = attrs
	s.Events = events
	s.Links = links
	return s, nil
}

func (e *DuckLakeEngine) QueryMetrics(ctx context.Context, params QueryParams) ([]ingest.MetricPoint, error) {
	return queryLakeRows(e, ctx, ingest.SignalMetrics, params, func(rows *sql.Rows) (ingest.MetricPoint, error) {
		var m ingest.MetricPoint
		var rawAttrs string
		var startTime sql.NullTime
		var temporality, scopeName, scopeVersion, rawHist sql.NullString
		var isMonotonic sql.NullBool
		if err := rows.Scan(
			&m.Name,
			&m.ServiceName,
			&m.Type,
			&m.Timestamp,
			&m.Value,
			&m.Unit,
			&rawAttrs,
			&startTime,
			&temporality,
			&isMonotonic,
			&scopeName,
			&scopeVersion,
			&rawHist,
		); err != nil {
			return ingest.MetricPoint{}, err
		}
		attrs, err := decodeAttributes(rawAttrs)
		if err != nil {
			return ingest.MetricPoint{}, err
		}
		hist, err := decodeHistogram(rawHist.String, m.Type, attrs)
		if err != nil {
			return ingest.MetricPoint{}, err
		}
		m.Timestamp = m.Timestamp.UTC()
		if startTime.Valid {
			t := startTime.Time.UTC()
			m.StartTime = &t
		}
		m.AggregationTemporality = temporality.String
		m.IsMonotonic = isMonotonic.Bool
		m.ScopeName = scopeName.String
		m.ScopeVersion = scopeVersion.String
		m.Attributes = attrs
		m.Histogram = hist
		return m, nil
	})
}

func (e *DuckLakeEngine) DiscoverMetrics(ctx context.Context, params MetricDiscoveryParams) (MetricDiscoveryResult, error) {
	where, args := metricDiscoveryWhere(params)
	const columns = `name, service_name, type, timestamp, value, unit, attributes,
		start_time, aggregation_temporality, is_monotonic, scope_name, scope_version, histogram`
	q := boundedSource(columns, "metrics", strings.Join(where, " AND "))
	q += " SELECT * FROM checked"

	points := make([]ingest.MetricPoint, 0)
	err := e.widgetRead(ctx, q, args, func(rows *sql.Rows) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var point ingest.MetricPoint
		var rawAttrs, temporality, scopeName, scopeVersion, rawHistogram string
		var startTime sql.NullTime
		var monotonic bool
		if err := rows.Scan(
			&point.Name,
			&point.ServiceName,
			&point.Type,
			&point.Timestamp,
			&point.Value,
			&point.Unit,
			&rawAttrs,
			&startTime,
			&temporality,
			&monotonic,
			&scopeName,
			&scopeVersion,
			&rawHistogram,
		); err != nil {
			return err
		}
		attrs, err := decodeAttributes(rawAttrs)
		if err != nil {
			return err
		}
		histogram, err := decodeHistogram(rawHistogram, point.Type, attrs)
		if err != nil {
			return fmt.Errorf("decode histogram %s: %w", point.Name, err)
		}
		point.Timestamp = point.Timestamp.UTC()
		if startTime.Valid {
			value := startTime.Time.UTC()
			point.StartTime = &value
		}
		point.AggregationTemporality = temporality
		point.IsMonotonic = monotonic
		point.ScopeName = scopeName
		point.ScopeVersion = scopeVersion
		point.Attributes = attrs
		point.Histogram = histogram
		points = append(points, point)
		return nil
	})
	if err != nil {
		return MetricDiscoveryResult{}, err
	}
	return buildMetricDiscovery(ctx, points, params)
}

func metricDiscoveryWhere(params MetricDiscoveryParams) ([]string, []any) {
	conditions := []string{"timestamp >= ?", "timestamp < ?"}
	args := []any{
		params.Start.UTC().Truncate(time.Microsecond),
		params.End.UTC().Truncate(time.Microsecond),
	}
	if params.Service != "" {
		conditions = append(conditions, "service_name = ?")
		args = append(args, params.Service)
	}
	switch {
	case params.TaggedServices == nil:
	case len(params.TaggedServices) == 0:
		conditions = append(conditions, "FALSE")
	default:
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(params.TaggedServices)), ",")
		conditions = append(conditions, "service_name IN ("+placeholders+")")
		for _, service := range params.TaggedServices {
			args = append(args, service)
		}
	}
	if params.Name != "" {
		conditions = append(conditions, "name = ?")
		args = append(args, params.Name)
	}
	if params.Prefix != "" {
		conditions = append(conditions, "starts_with(name, ?)")
		args = append(args, params.Prefix)
	}
	for _, token := range params.Search {
		conditions = append(conditions, "strpos(lower(name), ?) > 0")
		args = append(args, strings.ToLower(token))
	}
	switch params.MetricType {
	case "gauge":
		conditions = append(conditions, "type = 'gauge'", `coalesce(json_extract_string(attributes, '$."dd.metric_type"'), '') <> 'rate'`)
	case "rate":
		conditions = append(conditions, "type = 'gauge'", `json_extract_string(attributes, '$."dd.metric_type"') = 'rate'`)
	case "delta_counter":
		conditions = append(conditions, "type = 'sum'", "aggregation_temporality = 'DELTA'", "is_monotonic")
	case "cumulative_counter":
		conditions = append(conditions, "type = 'sum'", "aggregation_temporality = 'CUMULATIVE'", "is_monotonic")
	case "sum", "histogram", "exponential_histogram", "summary":
		conditions = append(conditions, "type = ?")
		args = append(args, params.MetricType)
	}
	if params.Unit != nil {
		conditions = append(conditions, "unit = ?")
		args = append(args, *params.Unit)
	}
	if params.AggregationTemporality != "" {
		conditions = append(conditions, "aggregation_temporality = ?")
		args = append(args, params.AggregationTemporality)
	}
	if params.Monotonic != nil {
		conditions = append(conditions, "is_monotonic = ?")
		args = append(args, *params.Monotonic)
	}
	return conditions, args
}

func (e *DuckLakeEngine) QueryLogs(ctx context.Context, params QueryParams) ([]ingest.LogRecord, error) {
	params.Cursor = ""
	return queryLakeRows(e, ctx, ingest.SignalLogs, params, scanLakeLog)
}

func scanLakeLog(rows *sql.Rows) (ingest.LogRecord, error) {
	var l ingest.LogRecord
	var rawAttrs string
	var obsTime sql.NullTime
	var sevNum sql.NullInt32
	var eventName, scopeName, scopeVersion sql.NullString
	if err := rows.Scan(
		&l.Timestamp,
		&l.ServiceName,
		&l.Severity,
		&l.Body,
		&l.TraceID,
		&l.SpanID,
		&rawAttrs,
		&obsTime,
		&sevNum,
		&eventName,
		&scopeName,
		&scopeVersion,
		&l.ID,
		&l.Sequence,
	); err != nil {
		return ingest.LogRecord{}, err
	}
	attrs, err := decodeAttributes(rawAttrs)
	if err != nil {
		return ingest.LogRecord{}, err
	}
	l.Timestamp = l.Timestamp.UTC()
	if obsTime.Valid {
		t := obsTime.Time.UTC()
		l.ObservedTimestamp = &t
	}
	l.SeverityNumber = sevNum.Int32
	l.EventName = eventName.String
	l.ScopeName = scopeName.String
	l.ScopeVersion = scopeVersion.String
	l.Attributes = attrs
	return l, nil
}

func (e *DuckLakeEngine) SearchLogs(ctx context.Context, params QueryParams) (LogSearchResult, error) {
	cursor, err := decodeLogCursor(params.Cursor, params)
	if err != nil {
		return LogSearchResult{}, err
	}
	limit := normalizeLimit(params.Limit, 200)
	conds, args := signalFilterClauses(ingest.SignalLogs, signalSpecs[ingest.SignalLogs], params)

	ctx, release, err := e.beginRead(ctx)
	if err != nil {
		return LogSearchResult{}, err
	}
	defer release()

	snapshot := cursor.SnapshotSequence
	if params.Cursor == "" {
		snapshot = e.nextLogSequence
	}
	conds = append(conds, "log_sequence <= ?")
	args = append(args, snapshot)
	if !cursor.Timestamp.IsZero() {
		conds = append(conds, "(timestamp < ? OR (timestamp = ? AND (log_sequence < ? OR (log_sequence = ? AND log_id < ?))))")
		args = append(args, cursor.Timestamp, cursor.Timestamp, cursor.Sequence, cursor.Sequence, cursor.ID)
	}

	query := "SELECT " + signalSpecs[ingest.SignalLogs].exportCols + " FROM lake.logs"
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY timestamp DESC, log_sequence DESC, log_id DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := e.databaseMust().QueryContext(ctx, query, args...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return LogSearchResult{}, ctxErr
		}
		return LogSearchResult{}, fmt.Errorf("search lake.logs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := LogSearchResult{Logs: make([]ingest.LogRecord, 0, limit+1)}
	for rows.Next() {
		log, err := scanLakeLog(rows)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return LogSearchResult{}, ctxErr
			}
			return LogSearchResult{}, fmt.Errorf("scan lake.logs: %w", err)
		}
		result.Logs = append(result.Logs, log)
	}
	if err := rows.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return LogSearchResult{}, ctxErr
		}
		return LogSearchResult{}, fmt.Errorf("iterate lake.logs: %w", err)
	}
	if len(result.Logs) > limit {
		result.Logs = result.Logs[:limit]
		result.NextCursor = encodeLogCursor(result.Logs[len(result.Logs)-1], snapshot, params)
	}
	return result, nil
}

func queryLakeRows[T any](
	e *DuckLakeEngine,
	ctx context.Context,
	signal ingest.Signal,
	params QueryParams,
	scanFn func(*sql.Rows) (T, error),
) ([]T, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return nil, err
	}
	limit := normalizeLimit(params.Limit, spec.defaultLimit)
	conds, args := signalFilterClauses(signal, spec, params)

	var b strings.Builder
	fmt.Fprintf(&b, "SELECT %s FROM lake.%s", spec.exportCols, spec.table)
	if len(conds) > 0 {
		fmt.Fprintf(&b, " WHERE %s", strings.Join(conds, " AND "))
	}
	if signal == ingest.SignalLogs {
		fmt.Fprintf(&b, " ORDER BY %s DESC, log_sequence DESC, log_id DESC LIMIT ?", spec.tsCol)
	} else {
		fmt.Fprintf(&b, " ORDER BY %s DESC LIMIT ?", spec.tsCol)
	}
	args = append(args, limit)

	ctx, release, err := e.beginRead(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	rows, err := e.databaseMust().QueryContext(ctx, b.String(), args...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("query lake.%s: %w", spec.table, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]T, 0)
	for rows.Next() {
		item, err := scanFn(rows)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("scan lake.%s: %w", spec.table, err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("iterate lake.%s: %w", spec.table, err)
	}
	return out, nil
}

// Retention returns the current retention window (0 disables pruning).
func (e *DuckLakeEngine) Retention() time.Duration {
	e.tuningMu.RLock()
	defer e.tuningMu.RUnlock()
	return e.retention
}

// SetRetention changes the retention window used by the next maintenance run.
// Zero disables pruning; negative values are treated as zero.
func (e *DuckLakeEngine) SetRetention(d time.Duration) {
	if d < 0 {
		d = 0
	}
	e.tuningMu.Lock()
	e.retention = d
	e.tuningMu.Unlock()
}

// SetCompactionLimits changes the thresholds used by the next compaction run.
// Non-positive values leave the corresponding threshold unchanged.
func (e *DuckLakeEngine) SetCompactionLimits(minFiles int, maxFileSize int64, maxFiles int) {
	e.tuningMu.Lock()
	defer e.tuningMu.Unlock()
	if minFiles > 0 {
		e.compactionMinFiles = minFiles
	}
	if maxFileSize > 0 {
		e.compactionMaxFileSize = maxFileSize
	}
	if maxFiles > 0 {
		e.compactionMaxFiles = maxFiles
	}
}

// SetDuckDBResourceLimits applies DuckDB's global resource limits and records
// them for future connection pool opens.
func (e *DuckLakeEngine) SetDuckDBResourceLimits(ctx context.Context, memoryLimit int64, threads int, maxTempDirectorySize int64) error {
	release, err := e.beginExclusive(ctx)
	if err != nil {
		return err
	}
	defer release()

	e.poolMu.RLock()
	tempDirectory := e.connectionSetup.resources.TempDirectory
	e.poolMu.RUnlock()
	resources, err := normalizeDuckDBResourceLimits(memoryLimit, threads, maxTempDirectorySize, tempDirectory)
	if err != nil {
		return err
	}

	conn, err := e.databaseMust().Conn(ctx)
	if err != nil {
		return err
	}
	applyErr := applyDuckDBResourceLimits(ctx, conn, resources)
	closeErr := conn.Close()
	if applyErr != nil {
		resetErr := e.resetConnectionPool()
		return errors.Join(fmt.Errorf("apply duckdb resource limits: %w", applyErr), closeErr, resetErr)
	}
	if closeErr != nil {
		resetErr := e.resetConnectionPool()
		return errors.Join(closeErr, resetErr)
	}

	e.poolMu.Lock()
	e.connectionSetup.resources = resources
	e.poolMu.Unlock()
	return nil
}

func normalizeDuckDBResourceLimits(memoryLimit int64, threads int, maxTempDirectorySize int64, tempDirectory string) (DuckDBResourceLimits, error) {
	if memoryLimit <= 0 {
		memoryLimit = DefaultDuckDBMemoryLimit
	}
	if threads <= 0 {
		threads = DefaultDuckDBThreads
	}
	if maxTempDirectorySize <= 0 {
		maxTempDirectorySize = DefaultDuckDBMaxTempSize
	}
	maxInt64 := int64(^uint64(0) >> 1)
	if int64(threads) > maxInt64/minDuckDBMemoryPerThread ||
		memoryLimit < int64(threads)*minDuckDBMemoryPerThread {
		return DuckDBResourceLimits{}, fmt.Errorf(
			"duckdb memory limit must provide at least %d bytes per thread",
			minDuckDBMemoryPerThread,
		)
	}
	return DuckDBResourceLimits{
		MemoryLimit:          memoryLimit,
		Threads:              threads,
		TempDirectory:        filepath.ToSlash(tempDirectory),
		MaxTempDirectorySize: maxTempDirectorySize,
	}, nil
}

func applyDuckDBResourceLimits(ctx context.Context, conn *sql.Conn, limits DuckDBResourceLimits) error {
	escapedTempDirectory, err := escapeDuckDBString(limits.TempDirectory)
	if err != nil {
		return fmt.Errorf("invalid temporary directory: %w", err)
	}
	statements := []string{
		fmt.Sprintf("SET GLOBAL memory_limit = '%dB'", limits.MemoryLimit),
		fmt.Sprintf("SET GLOBAL threads = %d", limits.Threads),
		fmt.Sprintf("SET GLOBAL temp_directory = '%s'", escapedTempDirectory),
		fmt.Sprintf("SET GLOBAL max_temp_directory_size = '%dB'", limits.MaxTempDirectorySize),
	}
	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// RunCompaction merges small DuckLake data files without retention pruning,
// snapshot expiration, cleanup, or catalog backup.
func (e *DuckLakeEngine) RunCompaction(ctx context.Context) (report CompactionReport, retErr error) {
	totalStart := time.Now()
	lease, err := e.acquireOperationForCompaction(ctx)
	if err != nil {
		return report, err
	}
	report.AdmissionWait = time.Since(totalStart)
	defer func() {
		lease.finish(retErr)
		if retErr == nil {
			e.diagnostics.recordSuccess("compaction")
		}
		report.Elapsed = time.Since(totalStart)
	}()

	conn, err := e.databaseMust().Conn(ctx)
	if err != nil {
		return report, fmt.Errorf("acquire duckdb conn for compaction: %w", contextOrError(ctx, err))
	}
	defer func() { _ = conn.Close() }()

	compaction, err := e.runCompactionOnConn(ctx, conn)
	compaction.AdmissionWait = report.AdmissionWait
	report = compaction
	return report, err
}

func (e *DuckLakeEngine) runCompactionOnConn(ctx context.Context, conn *sql.Conn) (report CompactionReport, retErr error) {
	if err := ctx.Err(); err != nil {
		return report, err
	}
	e.tuningMu.RLock()
	maxFileSize, minFiles, maxFiles := e.compactionMaxFileSize, e.compactionMinFiles, e.compactionMaxFiles
	e.tuningMu.RUnlock()

	for _, sig := range allSignals {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		spec := signalSpecs[sig]
		report.TablesChecked++

		before, err := e.listDuckLakeFiles(ctx, conn, spec.table)
		if err != nil {
			return report, fmt.Errorf("list lake.%s files for compaction: %w", spec.table, err)
		}
		var candidateFiles, candidateBytes int64
		for _, file := range before {
			if file.size < maxFileSize {
				candidateFiles++
				candidateBytes += file.size
			}
		}
		report.FilesConsidered += candidateFiles
		report.BytesConsidered += candidateBytes
		if candidateFiles < int64(minFiles) {
			continue
		}

		callSQL := buildDuckLakeCompactionSQL(spec.table, maxFileSize, maxFiles)
		merged, err := e.callFileMaintenanceProc(ctx, conn, callSQL)
		if err != nil {
			return report, fmt.Errorf("ducklake compact lake.%s: %w", spec.table, err)
		}
		if merged.processed == 0 {
			continue
		}
		report.TablesCompacted++
		report.FilesMerged += merged.processed
		report.FilesCreated += merged.created

		after, err := e.listDuckLakeFiles(ctx, conn, spec.table)
		if err != nil {
			return report, fmt.Errorf("list lake.%s files after compaction: %w", spec.table, err)
		}
		removedBytes, createdBytes := changedDuckLakeFileBytes(before, after)
		report.BytesMerged += removedBytes
		report.BytesCreated += createdBytes
	}
	return report, nil
}

func buildDuckLakeCompactionSQL(table string, maxFileSize int64, maxFiles int) string {
	return fmt.Sprintf(
		"CALL ducklake_merge_adjacent_files('lake', '%s', max_file_size => %d, max_compacted_files => %d)",
		table, maxFileSize, maxFiles,
	)
}

func (e *DuckLakeEngine) acquireOperationForCompaction(ctx context.Context) (*operationLease, error) {
	lease, err := e.acquireOperation(ctx, "compaction")
	if err != nil {
		return nil, err
	}
	return lease, nil
}

func (e *DuckLakeEngine) listDuckLakeFiles(ctx context.Context, conn *sql.Conn, table string) ([]duckLakeFile, error) {
	querySQL := fmt.Sprintf(
		"SELECT DISTINCT data_file, data_file_size_bytes FROM ducklake_list_files('lake', '%s') WHERE delete_file IS NULL",
		table,
	)
	rows, err := conn.QueryContext(ctx, querySQL)
	if err != nil {
		return nil, contextOrError(ctx, err)
	}
	defer func() { _ = rows.Close() }()

	files := make([]duckLakeFile, 0)
	for rows.Next() {
		var file duckLakeFile
		if err := rows.Scan(&file.path, &file.size); err != nil {
			return nil, contextOrError(ctx, err)
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		return nil, contextOrError(ctx, err)
	}
	return files, nil
}

func changedDuckLakeFileBytes(before, after []duckLakeFile) (removed, created int64) {
	beforeByPath := make(map[string]int64, len(before))
	afterByPath := make(map[string]int64, len(after))
	for _, file := range before {
		beforeByPath[file.path] = file.size
	}
	for _, file := range after {
		afterByPath[file.path] = file.size
	}
	for path, size := range beforeByPath {
		if _, ok := afterByPath[path]; !ok {
			removed += size
		}
	}
	for path, size := range afterByPath {
		if _, ok := beforeByPath[path]; !ok {
			created += size
		}
	}
	return removed, created
}

// RunMaintenance executes retention pruning, delete-file rewrites, small-file
// compaction, snapshot expiration, physical file cleanup, and optional catalog backup.
func (e *DuckLakeEngine) RunMaintenance(ctx context.Context, now time.Time) (MaintenanceReport, error) {
	admissionStart := time.Now()
	finish, err := e.beginOperation(ctx)
	if err != nil {
		e.diagnostics.failedAdmission("maintenance", time.Since(admissionStart), err)
		return MaintenanceReport{}, err
	}
	defer finish()

	if now.IsZero() {
		now = e.nowFunc()
	}
	nowUTC := now.UTC()

	report, backupTmpPath, err := e.runMaintenanceExclusive(ctx, nowUTC)
	if backupTmpPath != "" {
		defer func() { _ = os.Remove(backupTmpPath) }()
	}
	if err != nil {
		return report, err
	}

	if backupTmpPath != "" && e.catalogBackupStore != nil {
		uploadErr := e.runMaintenanceStage(&report, "catalog_backup_upload", func(stage *MaintenanceStageReport) error {
			if err := e.uploadCatalogBackup(ctx, backupTmpPath); err != nil {
				return err
			}
			stage.FilesProcessed = 1
			stage.BytesProcessed = fileSize(backupTmpPath)
			return nil
		})
		if uploadErr != nil {
			e.diagnostics.recordOutcome("maintenance", uploadErr)
			return report, uploadErr
		}
		report.CatalogBackedUp = true
		report.CatalogBackupKey = e.catalogBackupKey
	} else {
		e.recordSkippedMaintenanceStage(&report, "catalog_backup_upload")
	}
	return report, nil
}

func (e *DuckLakeEngine) runMaintenanceExclusive(ctx context.Context, nowUTC time.Time) (report MaintenanceReport, backupTmpPath string, retErr error) {
	admissionStart := time.Now()
	release, err := e.beginExclusive(ctx)
	admissionWait := time.Since(admissionStart)
	if err != nil {
		e.diagnostics.failedAdmission("maintenance", admissionWait, err)
		return MaintenanceReport{}, "", err
	}
	started := time.Now()
	e.diagnostics.acquired("maintenance", admissionWait)
	defer func() {
		e.diagnostics.finished("maintenance", time.Since(started), retErr)
		release()
	}()

	conn, err := e.databaseMust().Conn(ctx)
	if err != nil {
		return MaintenanceReport{}, "", fmt.Errorf("acquire duckdb conn for maintenance: %w", contextOrError(ctx, err))
	}
	defer func() { _ = conn.Close() }()

	retention := e.Retention()
	if retention <= 0 {
		e.recordSkippedMaintenanceStage(&report, "retention")
	} else if err := e.runMaintenanceStage(&report, "retention", func(stage *MaintenanceStageReport) error {
		if err := e.invalidateServiceIndexLocked(ctx); err != nil {
			return fmt.Errorf("invalidate service last-seen index: %w", err)
		}
		cutoff := nowUTC.Add(-retention).Truncate(time.Microsecond)
		for _, sig := range allSignals {
			if err := ctx.Err(); err != nil {
				return err
			}
			spec := signalSpecs[sig]
			delSQL := fmt.Sprintf("DELETE FROM lake.%s WHERE %s < ?", spec.table, spec.tsCol)
			res, err := conn.ExecContext(ctx, delSQL, cutoff)
			if err != nil {
				return contextOrError(ctx, fmt.Errorf("delete expired lake.%s: %w", spec.table, err))
			}
			affected, _ := res.RowsAffected()
			stage.RowsProcessed += affected
			switch sig {
			case ingest.SignalTraces:
				report.SpansDeleted = affected
			case ingest.SignalMetrics:
				report.MetricsDeleted = affected
			case ingest.SignalLogs:
				report.LogsDeleted = affected
			}
		}
		return nil
	}); err != nil {
		return report, "", err
	}

	if err := e.runMaintenanceStage(&report, "rewrite", func(stage *MaintenanceStageReport) error {
		rewritten, err := e.callFileMaintenanceProc(ctx, conn, "CALL ducklake_rewrite_data_files('lake', delete_threshold => 0.0)")
		if err != nil {
			return fmt.Errorf("ducklake rewrite data files: %w", err)
		}
		report.FilesRewritten = rewritten.processed
		stage.FilesProcessed = rewritten.processed
		stage.FilesCreated = rewritten.created
		return nil
	}); err != nil {
		return report, "", err
	}

	if err := e.runMaintenanceStage(&report, "merge", func(stage *MaintenanceStageReport) error {
		compacted, err := e.runCompactionOnConn(ctx, conn)
		report.FilesMerged = compacted.FilesMerged
		stage.FilesConsidered = compacted.FilesConsidered
		stage.FilesProcessed = compacted.FilesMerged
		stage.FilesCreated = compacted.FilesCreated
		stage.BytesConsidered = compacted.BytesConsidered
		stage.BytesProcessed = compacted.BytesMerged
		stage.BytesCreated = compacted.BytesCreated
		return err
	}); err != nil {
		return report, "", fmt.Errorf("ducklake bounded compaction: %w", err)
	}

	expireCutoff := nowUTC.Add(-e.snapshotExpireAge).Truncate(time.Microsecond)
	if err := e.runMaintenanceStage(&report, "snapshot_expiration", func(stage *MaintenanceStageReport) error {
		expireSQL := fmt.Sprintf("CALL ducklake_expire_snapshots('lake', older_than => %s)", formatTimestampLiteral(expireCutoff))
		expired, err := countQueryRows(ctx, conn, expireSQL)
		if err != nil {
			return fmt.Errorf("ducklake expire snapshots: %w", err)
		}
		report.SnapshotsExpired = expired
		stage.RowsProcessed = expired
		return nil
	}); err != nil {
		return report, "", err
	}

	if err := e.runMaintenanceStage(&report, "cleanup", func(stage *MaintenanceStageReport) error {
		cleaned, err := countQueryRows(ctx, conn, "CALL ducklake_cleanup_old_files('lake', cleanup_all => true)")
		if err != nil {
			return fmt.Errorf("ducklake cleanup old files: %w", err)
		}
		report.FilesCleaned = cleaned
		stage.FilesProcessed = cleaned
		return nil
	}); err != nil {
		return report, "", err
	}

	if err := e.runMaintenanceStage(&report, "service_index", func(*MaintenanceStageReport) error {
		if retention > 0 {
			return e.rebuildServiceIndexOn(ctx, conn)
		}
		return e.refreshServiceIndexGeneration(ctx, conn)
	}); err != nil {
		return report, "", fmt.Errorf("update service last-seen index: %w", err)
	}

	if e.catalogBackupStore != nil && !e.isMemory {
		if err := e.runMaintenanceStage(&report, "catalog_snapshot", func(stage *MaintenanceStageReport) error {
			backupTmpPath, err = e.snapshotCatalog(ctx, conn)
			if err != nil {
				return err
			}
			stage.FilesProcessed = 1
			stage.BytesProcessed = fileSize(backupTmpPath)
			return nil
		}); err != nil {
			return report, "", err
		}
	} else {
		e.recordSkippedMaintenanceStage(&report, "catalog_snapshot")
	}
	return report, backupTmpPath, nil
}

func (e *DuckLakeEngine) runMaintenanceStage(report *MaintenanceReport, name string, work func(*MaintenanceStageReport) error) error {
	stage := MaintenanceStageReport{Name: name}
	start := time.Now()
	err := work(&stage)
	stage.Elapsed = time.Since(start)
	switch {
	case err == nil:
		stage.Outcome = "success"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		stage.Outcome = "canceled"
	default:
		stage.Outcome = "failed"
	}
	report.Stages = append(report.Stages, stage)
	return err
}

func (e *DuckLakeEngine) recordSkippedMaintenanceStage(report *MaintenanceReport, name string) {
	report.Stages = append(report.Stages, MaintenanceStageReport{Name: name, Outcome: "skipped"})
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

type fileMaintenanceResult struct {
	processed int64
	created   int64
}

func (e *DuckLakeEngine) callFileMaintenanceProc(ctx context.Context, conn *sql.Conn, callSQL string) (fileMaintenanceResult, error) {
	rows, err := conn.QueryContext(ctx, callSQL)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fileMaintenanceResult{}, ctxErr
		}
		return fileMaintenanceResult{}, err
	}
	defer func() { _ = rows.Close() }()

	var total fileMaintenanceResult
	for rows.Next() {
		var schemaName, tableName string
		var processed, created int64
		if err := rows.Scan(&schemaName, &tableName, &processed, &created); err != nil {
			return fileMaintenanceResult{}, contextOrError(ctx, err)
		}
		total.processed += processed
		total.created += created
	}
	if err := rows.Err(); err != nil {
		return fileMaintenanceResult{}, contextOrError(ctx, err)
	}
	return total, nil
}

func countQueryRows(ctx context.Context, conn *sql.Conn, querySQL string) (int64, error) {
	rows, err := conn.QueryContext(ctx, querySQL)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		return 0, err
	}
	defer func() { _ = rows.Close() }()

	var count int64
	for rows.Next() {
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, contextOrError(ctx, err)
	}
	return count, nil
}

func (e *DuckLakeEngine) snapshotCatalog(ctx context.Context, conn *sql.Conn) (string, error) {
	if _, err := conn.ExecContext(ctx, "DETACH lake"); err != nil {
		// DETACH may have completed before the driver reported an error.
		resetErr := e.resetConnectionPool()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", errors.Join(ctxErr, resetErr)
		}
		return "", errors.Join(fmt.Errorf("detach ducklake catalog for backup: %w", err), resetErr)
	}

	tmpPath, copyErr := copyFileToTempContext(ctx, e.catalogPath)
	reattachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), QueryTimeout)
	reattach := e.reattachCatalog
	if reattach == nil {
		reattach = func(ctx context.Context, conn *sql.Conn, query string) error {
			_, err := conn.ExecContext(ctx, query)
			return err
		}
	}
	attachErr := reattach(reattachCtx, conn, e.attachSQL)
	cancel()
	if copyErr != nil {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
		if attachErr != nil {
			resetErr := e.resetConnectionPool()
			return "", errors.Join(fmt.Errorf("copy catalog for backup (%v); re-attach failed (%w)", copyErr, attachErr), resetErr)
		}
		return "", fmt.Errorf("copy catalog for backup: %w", copyErr)
	}
	if attachErr != nil {
		resetErr := e.resetConnectionPool()
		_ = os.Remove(tmpPath)
		return "", errors.Join(fmt.Errorf("re-attach ducklake catalog after backup snapshot: %w", attachErr), resetErr)
	}
	return tmpPath, nil
}

func copyFileToTempContext(ctx context.Context, srcPath string) (string, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()

	dst, err := os.CreateTemp(filepath.Dir(srcPath), ".duckparq-catalog-backup-*.ducklake")
	if err != nil {
		return "", err
	}
	tmpPath := dst.Name()

	buf := make([]byte, 128*1024)
	_, copyErr := func() (int64, error) {
		var written int64
		for {
			if err := ctx.Err(); err != nil {
				return written, err
			}
			n, err := src.Read(buf)
			if n > 0 {
				wn, writeErr := dst.Write(buf[:n])
				written += int64(wn)
				if writeErr != nil {
					return written, writeErr
				}
				if wn != n {
					return written, io.ErrShortWrite
				}
			}
			if errors.Is(err, io.EOF) {
				return written, nil
			}
			if err != nil {
				return written, err
			}
		}
	}()
	if copyErr != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return "", copyErr
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func (e *DuckLakeEngine) uploadCatalogBackup(ctx context.Context, tmpPath string) error {
	f, err := os.Open(tmpPath)
	if err != nil {
		return fmt.Errorf("open catalog backup snapshot: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat catalog backup snapshot: %w", err)
	}
	if err := e.catalogBackupStore.PutObject(ctx, e.catalogBackupKey, f, info.Size()); err != nil {
		return fmt.Errorf("upload catalog backup %q: %w", e.catalogBackupKey, err)
	}
	return nil
}

// Close closes the underlying embedded DuckDB database idempotently and cleans up
// any ephemeral directories created for ":memory:" catalogs.
func (e *DuckLakeEngine) Close() error {
	e.serviceIndex.cancelRebuild()
	if !e.admission.beginClose() {
		return e.admission.waitClosed()
	}
	e.admission.waitDrained()

	e.poolMu.Lock()
	db := e.db
	connector := e.connector
	e.db = nil
	e.connector = nil
	e.poolMu.Unlock()
	if connector != nil {
		connector.Invalidate()
	}

	var errs []error
	if db != nil {
		errs = append(errs, db.Close())
	}
	if e.tempDataDir != "" {
		if rmErr := os.RemoveAll(e.tempDataDir); rmErr != nil {
			errs = append(errs, rmErr)
		}
	}
	if e.tempCatalogDir != "" {
		if rmErr := os.RemoveAll(e.tempCatalogDir); rmErr != nil {
			errs = append(errs, rmErr)
		}
	}
	e.serviceIndex.waitRebuild()
	err := errors.Join(errs...)
	e.admission.finishClose(err)
	return err
}
