package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"

	"github.com/duckdb/duckdb-go/v2"
)

type duckDBConnectionSetup struct {
	extensionDirSQL string
	attachSQL       string
	secretSQL       string
	s3Ready         bool
}

func (e *DuckLakeEngine) beginRead(ctx context.Context) (context.Context, func(), error) {
	readCtx, cancel := context.WithTimeout(ctx, QueryTimeout)
	release, err := e.admission.acquireRead(readCtx)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return readCtx, func() {
		release()
		cancel()
	}, nil
}

func (e *DuckLakeEngine) beginWrite(ctx context.Context) (func(), error) {
	return e.admission.acquireWrite(ctx)
}

func (e *DuckLakeEngine) beginExclusive(ctx context.Context) (func(), error) {
	return e.admission.acquireExclusive(ctx)
}

func (e *DuckLakeEngine) beginOperation(ctx context.Context) (func(), error) {
	return e.admission.acquireOperation(ctx)
}

func contextOrError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

type initializingDuckDBConnector struct {
	base    *duckdb.Connector
	setup   duckDBConnectionSetup
	initSem chan struct{}
}

func newInitializingDuckDBConnector(setup duckDBConnectionSetup) (*initializingDuckDBConnector, error) {
	base, err := duckdb.NewConnector(":memory:", nil)
	if err != nil {
		return nil, err
	}
	initSem := make(chan struct{}, 1)
	initSem <- struct{}{}
	return &initializingDuckDBConnector{base: base, setup: setup, initSem: initSem}, nil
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
	return conn, nil
}

func (c *initializingDuckDBConnector) Driver() driver.Driver {
	return c.base.Driver()
}

func (c *initializingDuckDBConnector) Close() error {
	return c.base.Close()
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
