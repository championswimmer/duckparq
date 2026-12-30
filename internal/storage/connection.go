package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/duckdb/duckdb-go/v2"
)

type duckDBConnectionSetup struct {
	extensionDirSQL string
	attachSQL       string
	secretSQL       string
	s3Ready         bool
	resources       DuckDBResourceLimits
}

func (e *DuckLakeEngine) beginRead(ctx context.Context) (context.Context, func(), error) {
	start := time.Now()
	if err := e.poolStateError(); err != nil {
		e.diagnostics.failedAdmission("read", time.Since(start), err)
		return nil, nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, QueryTimeout)
	release, err := e.admission.acquireRead(readCtx)
	if err != nil {
		e.diagnostics.failedAdmission("read", time.Since(start), err)
		cancel()
		return nil, nil, err
	}
	if err := e.poolStateError(); err != nil {
		release()
		e.diagnostics.failedAdmission("read", time.Since(start), err)
		cancel()
		return nil, nil, err
	}
	e.diagnostics.acquired("read", time.Since(start))
	acquired := time.Now()
	return readCtx, func() {
		release()
		e.diagnostics.finished("read", time.Since(acquired), nil)
		cancel()
	}, nil
}

func (e *DuckLakeEngine) beginWrite(ctx context.Context) (func(), error) {
	start := time.Now()
	if err := e.poolStateError(); err != nil {
		e.diagnostics.failedAdmission("write", time.Since(start), err)
		return nil, err
	}
	release, err := e.admission.acquireWrite(ctx)
	if err != nil {
		e.diagnostics.failedAdmission("write", time.Since(start), err)
		return nil, err
	}
	if err := e.poolStateError(); err != nil {
		release()
		e.diagnostics.failedAdmission("write", time.Since(start), err)
		return nil, err
	}
	e.diagnostics.acquired("write", time.Since(start))
	acquired := time.Now()
	return func() {
		release()
		e.diagnostics.finished("write", time.Since(acquired), nil)
	}, nil
}

func (e *DuckLakeEngine) beginExclusive(ctx context.Context) (func(), error) {
	if err := e.poolStateError(); err != nil {
		return nil, err
	}
	release, err := e.admission.acquireExclusive(ctx)
	if err != nil {
		return nil, err
	}
	if err := e.poolStateError(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (e *DuckLakeEngine) beginOperation(ctx context.Context) (func(), error) {
	if err := e.poolStateError(); err != nil {
		return nil, err
	}
	release, err := e.admission.acquireOperation(ctx)
	if err != nil {
		return nil, err
	}
	if err := e.poolStateError(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func contextOrError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

type initializingDuckDBConnector struct {
	base       *duckdb.Connector
	setup      duckDBConnectionSetup
	initSem    chan struct{}
	generation atomic.Uint64
}

func newInitializingDuckDBConnector(setup duckDBConnectionSetup) (*initializingDuckDBConnector, error) {
	base, err := duckdb.NewConnector(setup.dsn(), nil)
	if err != nil {
		return nil, err
	}
	initSem := make(chan struct{}, 1)
	initSem <- struct{}{}
	return &initializingDuckDBConnector{base: base, setup: setup, initSem: initSem}, nil
}

func (s duckDBConnectionSetup) dsn() string {
	values := url.Values{}
	if s.resources.MemoryLimit > 0 {
		values.Set("memory_limit", strconv.FormatInt(s.resources.MemoryLimit, 10)+"B")
	}
	if s.resources.Threads > 0 {
		values.Set("threads", strconv.Itoa(s.resources.Threads))
	}
	if s.resources.TempDirectory != "" {
		values.Set("temp_directory", s.resources.TempDirectory)
	}
	if s.resources.MaxTempDirectorySize > 0 {
		values.Set("max_temp_directory_size", strconv.FormatInt(s.resources.MaxTempDirectorySize, 10)+"B")
	}
	values.Set("enable_external_file_cache", "true")
	return ":memory:?" + values.Encode()
}

func (c *initializingDuckDBConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("duckdb connection does not support context execution")
	}
	queryer, ok := conn.(driver.QueryerContext)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("duckdb connection does not support context queries")
	}

	select {
	case <-ctx.Done():
		_ = conn.Close()
		return nil, ctx.Err()
	case <-c.initSem:
	}
	err = c.setup.initialize(ctx, execer, queryer)
	c.initSem <- struct{}{}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &generationDuckDBConn{
		Conn:                 conn,
		connectorGeneration:  &c.generation,
		connectionGeneration: c.generation.Load(),
	}, nil
}

func (c *initializingDuckDBConnector) Driver() driver.Driver {
	return c.base.Driver()
}

func (c *initializingDuckDBConnector) Close() error {
	return c.base.Close()
}

func (c *initializingDuckDBConnector) Invalidate() {
	c.generation.Add(1)
}

type generationDuckDBConn struct {
	driver.Conn
	connectorGeneration  *atomic.Uint64
	connectionGeneration uint64
}

func (c *generationDuckDBConn) valid() error {
	if c.connectorGeneration.Load() != c.connectionGeneration {
		return driver.ErrBadConn
	}
	return nil
}

func (c *generationDuckDBConn) Prepare(query string) (driver.Stmt, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.Prepare(query)
}

func (c *generationDuckDBConn) Begin() (driver.Tx, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.Begin()
}

func (c *generationDuckDBConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *generationDuckDBConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *generationDuckDBConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *generationDuckDBConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *generationDuckDBConn) CheckNamedValue(value *driver.NamedValue) error {
	if err := c.valid(); err != nil {
		return err
	}
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(value)
}

func (c *generationDuckDBConn) underlying() (driver.Conn, error) {
	if err := c.valid(); err != nil {
		return nil, err
	}
	return c.Conn, nil
}

func openDuckDBPool(setup duckDBConnectionSetup, maxOpen int) (*sql.DB, *initializingDuckDBConnector, error) {
	connector, err := newInitializingDuckDBConnector(setup)
	if err != nil {
		return nil, nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxOpen)
	return db, connector, nil
}

func validateDuckDBPool(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var attached int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM duckdb_databases() WHERE database_name = 'lake'").Scan(&attached); err != nil {
		return err
	}
	if attached != 1 {
		return fmt.Errorf("replacement pool has %d lake attachments", attached)
	}
	return nil
}

func (s duckDBConnectionSetup) initialize(ctx context.Context, execer driver.ExecerContext, queryer driver.QueryerContext) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.extensionDirSQL != "" {
		if _, err := execer.ExecContext(ctx, s.extensionDirSQL, nil); err != nil {
			return fmt.Errorf("set duckdb extension_directory: %w", err)
		}
	}
	if err := loadDuckDBDriverExtension(ctx, execer, "ducklake"); err != nil {
		return err
	}
	if s.s3Ready {
		if err := loadDuckDBDriverExtension(ctx, execer, "httpfs"); err != nil {
			return err
		}
		secretExists, err := driverCountPositive(ctx, queryer, "SELECT count(*) FROM duckdb_secrets() WHERE name = 'duckparq_s3'")
		if err != nil {
			return fmt.Errorf("inspect duckdb s3 secret: %w", err)
		}
		if !secretExists {
			if _, err := execer.ExecContext(ctx, s.secretSQL, nil); err != nil {
				return fmt.Errorf("configure duckdb s3 secret: %w", err)
			}
		}
	}
	attached, err := driverCountPositive(ctx, queryer, "SELECT count(*) FROM duckdb_databases() WHERE database_name = 'lake'")
	if err != nil {
		return fmt.Errorf("inspect ducklake attachment: %w", err)
	}
	if !attached {
		if _, err := execer.ExecContext(ctx, s.attachSQL, nil); err != nil {
			return fmt.Errorf("attach ducklake catalog: %w", err)
		}
	}
	return ctx.Err()
}

func loadDuckDBDriverExtension(ctx context.Context, execer driver.ExecerContext, ext string) error {
	if _, err := execer.ExecContext(ctx, "LOAD "+ext, nil); err == nil {
		return nil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := execer.ExecContext(ctx, fmt.Sprintf("INSTALL %s; LOAD %s;", ext, ext), nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("load duckdb extension %s: %w", ext, err)
	}
	return nil
}

func driverCountPositive(ctx context.Context, queryer driver.QueryerContext, query string) (bool, error) {
	rows, err := queryer.QueryContext(ctx, query, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()

	dest := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(dest); err != nil {
		if errors.Is(err, io.EOF) {
			return false, errors.New("count query returned no rows")
		}
		return false, err
	}
	switch value := dest[0].(type) {
	case int64:
		return value > 0, nil
	case int32:
		return value > 0, nil
	default:
		return false, fmt.Errorf("unexpected count value %T", dest[0])
	}
}
