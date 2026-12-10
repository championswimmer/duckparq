package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/ingest"
)

// QueryParams filters telemetry queries from the REST API.
type QueryParams struct {
	Service string
	Limit   int
}

// Engine defines the embedded DuckDB storage interface for hot telemetry data.
type Engine interface {
	ingest.Flusher
	InsertSpans(ctx context.Context, spans []ingest.Span) error
	InsertMetrics(ctx context.Context, metrics []ingest.MetricPoint) error
	InsertLogs(ctx context.Context, logs []ingest.LogRecord) error
	Services(ctx context.Context) ([]string, error)
	QuerySpans(ctx context.Context, params QueryParams) ([]ingest.Span, error)
	QueryMetrics(ctx context.Context, params QueryParams) ([]ingest.MetricPoint, error)
	QueryLogs(ctx context.Context, params QueryParams) ([]ingest.LogRecord, error)
	ExportParquet(ctx context.Context, signal ingest.Signal, outPath string) (int64, error)
	Close() error
}

// ParquetBatch identifies a snapshotted set of rows exported to a Parquet file
// so pruning only deletes rows that were actually exported.
type ParquetBatch struct {
	Signal      ingest.Signal
	WindowStart time.Time
	WindowEnd   time.Time
	MaxSeq      int64
	RowCount    int64
}

// WindowedArchiver supports exporting and safely pruning bounded UTC hour windows.
type WindowedArchiver interface {
	ListExportWindows(ctx context.Context, signal ingest.Signal, before time.Time) ([]time.Time, error)
	ExportParquetWindow(ctx context.Context, signal ingest.Signal, windowStart, windowEnd time.Time, outPath string) (ParquetBatch, error)
	PruneParquetBatch(ctx context.Context, batch ParquetBatch) error
}

type signalSpec struct {
	table        string
	tsCol        string
	exportCols   string
	defaultLimit int
}

var signalSpecs = map[ingest.Signal]signalSpec{
	ingest.SignalTraces: {
		table:        "spans",
		tsCol:        "start_time",
		exportCols:   "trace_id, span_id, parent_span_id, service_name, name, kind, start_time, end_time, duration_ms, status_code, attributes, trace_state, status_message, scope_name, scope_version, events, links",
		defaultLimit: 100,
	},
	ingest.SignalMetrics: {
		table:        "metrics",
		tsCol:        "timestamp",
		exportCols:   "name, service_name, type, timestamp, value, unit, attributes, start_time, aggregation_temporality, is_monotonic, scope_name, scope_version, histogram",
		defaultLimit: 500,
	},
	ingest.SignalLogs: {
		table:        "logs",
		tsCol:        "timestamp",
		exportCols:   "timestamp, service_name, severity, body, trace_id, span_id, attributes, observed_timestamp, severity_number, event_name, scope_name, scope_version",
		defaultLimit: 200,
	},
}

func specForSignal(signal ingest.Signal) (signalSpec, error) {
	spec, ok := signalSpecs[signal]
	if !ok {
		return signalSpec{}, fmt.Errorf("unsupported signal %q", signal)
	}
	return spec, nil
}

// DuckDBEngine implements Engine and WindowedArchiver backed by embedded DuckDB.
type DuckDBEngine struct {
	mu      sync.Mutex
	db      *sql.DB
	nextSeq int64
	closed  bool
}

var errEngineClosed = errors.New("duckdb engine is closed")

// NewDuckDBEngine opens (or creates) an embedded DuckDB database at dbPath and
// initializes the hot telemetry tables. Use ":memory:" for an in-memory DB.
func NewDuckDBEngine(dbPath string) (*DuckDBEngine, error) {
	dsn := strings.TrimSpace(dbPath)
	if dsn == "" {
		dsn = ":memory:"
	}
	if !isInMemoryDuckDB(dsn) {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, fmt.Errorf("create duckdb directory: %w", err)
		}
	}

	connector, err := duckdb.NewConnector(dsn, nil)
	if err != nil {
		return nil, fmt.Errorf("open duckdb connector: %w", err)
	}

	db := sql.OpenDB(connector)
	// Embedded DuckDB is single-writer; one pooled connection preserves :memory: state and serializes writes.
	db.SetMaxOpenConns(1)

	engine := &DuckDBEngine{db: db}
	if err := engine.initSchema(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := engine.loadMaxSeq(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return engine, nil
}

func isInMemoryDuckDB(dsn string) bool {
	return dsn == ":memory:" || strings.HasPrefix(dsn, ":memory:?")
}

func (e *DuckDBEngine) initSchema(ctx context.Context) error {
	const schema = `
CREATE TABLE IF NOT EXISTS spans (
	ingest_seq BIGINT NOT NULL,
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
CREATE TABLE IF NOT EXISTS metrics (
	ingest_seq BIGINT NOT NULL,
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
CREATE TABLE IF NOT EXISTS logs (
	ingest_seq BIGINT NOT NULL,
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
	scope_version VARCHAR NOT NULL DEFAULT ''
);`
	if _, err := e.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("initialize duckdb schema: %w", err)
	}

	const migrations = `
ALTER TABLE spans ADD COLUMN IF NOT EXISTS trace_state VARCHAR DEFAULT '';
ALTER TABLE spans ADD COLUMN IF NOT EXISTS status_message VARCHAR DEFAULT '';
ALTER TABLE spans ADD COLUMN IF NOT EXISTS scope_name VARCHAR DEFAULT '';
ALTER TABLE spans ADD COLUMN IF NOT EXISTS scope_version VARCHAR DEFAULT '';
ALTER TABLE spans ADD COLUMN IF NOT EXISTS events VARCHAR DEFAULT '[]';
ALTER TABLE spans ADD COLUMN IF NOT EXISTS links VARCHAR DEFAULT '[]';

ALTER TABLE metrics ADD COLUMN IF NOT EXISTS start_time TIMESTAMP;
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS aggregation_temporality VARCHAR DEFAULT '';
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS is_monotonic BOOLEAN DEFAULT FALSE;
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS scope_name VARCHAR DEFAULT '';
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS scope_version VARCHAR DEFAULT '';
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS histogram VARCHAR DEFAULT '';

ALTER TABLE logs ADD COLUMN IF NOT EXISTS observed_timestamp TIMESTAMP;
ALTER TABLE logs ADD COLUMN IF NOT EXISTS severity_number INTEGER DEFAULT 0;
ALTER TABLE logs ADD COLUMN IF NOT EXISTS event_name VARCHAR DEFAULT '';
ALTER TABLE logs ADD COLUMN IF NOT EXISTS scope_name VARCHAR DEFAULT '';
ALTER TABLE logs ADD COLUMN IF NOT EXISTS scope_version VARCHAR DEFAULT '';`
	if _, err := e.db.ExecContext(ctx, migrations); err != nil {
		return fmt.Errorf("migrate duckdb schema: %w", err)
	}
	return nil
}

func (e *DuckDBEngine) loadMaxSeq(ctx context.Context) error {
	const q = `
SELECT COALESCE(MAX(seq), 0) FROM (
	SELECT MAX(ingest_seq) AS seq FROM spans
	UNION ALL
	SELECT MAX(ingest_seq) AS seq FROM metrics
	UNION ALL
	SELECT MAX(ingest_seq) AS seq FROM logs
)`
	var maxSeq int64
	if err := e.db.QueryRowContext(ctx, q).Scan(&maxSeq); err != nil {
		return fmt.Errorf("load duckdb max ingest_seq: %w", err)
	}
	e.nextSeq = maxSeq
	return nil
}

// FlushBatch satisfies ingest.Flusher by atomically appending buffered signals into DuckDB.
func (e *DuckDBEngine) FlushBatch(ctx context.Context, batch ingest.Batch) error {
	if batch.Total() == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEngineClosed
	}

	conn, err := e.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire duckdb conn for batch flush: %w", err)
	}
	defer func() { _ = conn.Close() }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin duckdb transaction: %w", err)
	}
	prevSeq := e.nextSeq
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
			e.nextSeq = prevSeq
		}
	}()

	if err := e.appendSpansOnConn(conn, batch.Spans); err != nil {
		return err
	}
	if err := e.appendMetricsOnConn(conn, batch.Metrics); err != nil {
		return err
	}
	if err := e.appendLogsOnConn(conn, batch.Logs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit duckdb batch: %w", err)
	}
	committed = true
	return nil
}

func (e *DuckDBEngine) InsertSpans(ctx context.Context, spans []ingest.Span) error {
	return e.insertWithConn(ctx, len(spans), func(conn *sql.Conn) error {
		return e.appendSpansOnConn(conn, spans)
	})
}

func (e *DuckDBEngine) InsertMetrics(ctx context.Context, metrics []ingest.MetricPoint) error {
	return e.insertWithConn(ctx, len(metrics), func(conn *sql.Conn) error {
		return e.appendMetricsOnConn(conn, metrics)
	})
}

func (e *DuckDBEngine) InsertLogs(ctx context.Context, logs []ingest.LogRecord) error {
	return e.insertWithConn(ctx, len(logs), func(conn *sql.Conn) error {
		return e.appendLogsOnConn(conn, logs)
	})
}

func (e *DuckDBEngine) insertWithConn(ctx context.Context, count int, fn func(*sql.Conn) error) error {
	if count == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEngineClosed
	}
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire duckdb conn: %w", err)
	}
	defer func() { _ = conn.Close() }()
	return fn(conn)
}

func (e *DuckDBEngine) withAppender(conn *sql.Conn, table string, fn func(*duckdb.Appender) error) error {
	return conn.Raw(func(driverConn any) error {
		dc, ok := driverConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection type %T", driverConn)
		}
		appender, err := duckdb.NewAppenderFromConn(dc, "", table)
		if err != nil {
			return fmt.Errorf("create duckdb appender for %s: %w", table, err)
		}
		if err := fn(appender); err != nil {
			_ = appender.Close()
			return err
		}
		if err := appender.Close(); err != nil {
			return fmt.Errorf("close duckdb appender for %s: %w", table, err)
		}
		return nil
	})
}

func (e *DuckDBEngine) appendSpansOnConn(conn *sql.Conn, spans []ingest.Span) error {
	if len(spans) == 0 {
		return nil
	}
	return e.withAppender(conn, "spans", func(a *duckdb.Appender) error {
		for _, s := range spans {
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
			e.nextSeq++
			if err := a.AppendRow(
				e.nextSeq,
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

func (e *DuckDBEngine) appendMetricsOnConn(conn *sql.Conn, metrics []ingest.MetricPoint) error {
	if len(metrics) == 0 {
		return nil
	}
	return e.withAppender(conn, "metrics", func(a *duckdb.Appender) error {
		for _, m := range metrics {
			attrs, err := encodeAttributes(m.Attributes)
			if err != nil {
				return fmt.Errorf("encode metric attributes: %w", err)
			}
			histJSON, err := encodeHistogram(m.Histogram)
			if err != nil {
				return fmt.Errorf("encode metric histogram: %w", err)
			}
			e.nextSeq++
			if err := a.AppendRow(
				e.nextSeq,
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

func (e *DuckDBEngine) appendLogsOnConn(conn *sql.Conn, logs []ingest.LogRecord) error {
	if len(logs) == 0 {
		return nil
	}
	return e.withAppender(conn, "logs", func(a *duckdb.Appender) error {
		for _, l := range logs {
			attrs, err := encodeAttributes(l.Attributes)
			if err != nil {
				return fmt.Errorf("encode log attributes: %w", err)
			}
			e.nextSeq++
			if err := a.AppendRow(
				e.nextSeq,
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
			); err != nil {
				return fmt.Errorf("append log row: %w", err)
			}
		}
		return nil
	})
}

// Services returns distinct non-empty service names across all hot signals, sorted ascending.
func (e *DuckDBEngine) Services(ctx context.Context) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errEngineClosed
	}

	const q = `
SELECT DISTINCT service_name FROM (
	SELECT service_name FROM spans WHERE service_name <> ''
	UNION
	SELECT service_name FROM metrics WHERE service_name <> ''
	UNION
	SELECT service_name FROM logs WHERE service_name <> ''
)
ORDER BY service_name ASC`
	rows, err := e.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("query services: %w", err)
	}
	defer func() { _ = rows.Close() }()

	services := make([]string, 0)
	for rows.Next() {
		var svc string
		if err := rows.Scan(&svc); err != nil {
			return nil, fmt.Errorf("scan service: %w", err)
		}
		services = append(services, svc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate services: %w", err)
	}
	return services, nil
}

func (e *DuckDBEngine) QuerySpans(ctx context.Context, params QueryParams) ([]ingest.Span, error) {
	return querySignalRows(e, ctx, ingest.SignalTraces, params, func(rows *sql.Rows) (ingest.Span, error) {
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
	})
}

func (e *DuckDBEngine) QueryMetrics(ctx context.Context, params QueryParams) ([]ingest.MetricPoint, error) {
	return querySignalRows(e, ctx, ingest.SignalMetrics, params, func(rows *sql.Rows) (ingest.MetricPoint, error) {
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
		hist, err := decodeHistogram(rawHist.String)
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

func (e *DuckDBEngine) QueryLogs(ctx context.Context, params QueryParams) ([]ingest.LogRecord, error) {
	return querySignalRows(e, ctx, ingest.SignalLogs, params, func(rows *sql.Rows) (ingest.LogRecord, error) {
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
	})
}

func querySignalRows[T any](
	e *DuckDBEngine,
	ctx context.Context,
	signal ingest.Signal,
	params QueryParams,
	scanFn func(*sql.Rows) (T, error),
) ([]T, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errEngineClosed
	}

	limit := normalizeLimit(params.Limit, spec.defaultLimit)
	var (
		query strings.Builder
		args  []any
	)
	fmt.Fprintf(&query, "SELECT %s FROM %s", spec.exportCols, spec.table)
	if params.Service != "" {
		query.WriteString(" WHERE service_name = ?")
		args = append(args, params.Service)
	}
	fmt.Fprintf(&query, " ORDER BY %s DESC, ingest_seq DESC LIMIT ?", spec.tsCol)
	args = append(args, limit)

	rows, err := e.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", spec.table, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]T, 0)
	for rows.Next() {
		item, err := scanFn(rows)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", spec.table, err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", spec.table, err)
	}
	return out, nil
}

// ExportParquet exports all rows for signal to outPath as a ZSTD-compressed Parquet file.
// If no rows exist for the signal, it returns (0, nil) without creating outPath.
func (e *DuckDBEngine) ExportParquet(ctx context.Context, signal ingest.Signal, outPath string) (int64, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return 0, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, errEngineClosed
	}

	var count int64
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM %s", spec.table)
	if err := e.db.QueryRowContext(ctx, countQuery).Scan(&count); err != nil {
		return 0, fmt.Errorf("count %s for parquet export: %w", spec.table, err)
	}
	if count == 0 {
		return 0, nil
	}

	selectSQL := fmt.Sprintf("SELECT %s FROM %s ORDER BY %s ASC, ingest_seq ASC", spec.exportCols, spec.table, spec.tsCol)
	if err := e.copyQueryToParquetLocked(ctx, outPath, selectSQL); err != nil {
		return 0, err
	}
	return count, nil
}

// ListExportWindows returns distinct UTC hour bucket starts for rows strictly older than before.
func (e *DuckDBEngine) ListExportWindows(ctx context.Context, signal ingest.Signal, before time.Time) ([]time.Time, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errEngineClosed
	}

	q := fmt.Sprintf(
		"SELECT DISTINCT date_trunc('hour', %s) AS win FROM %s WHERE %s < ? ORDER BY win ASC",
		spec.tsCol, spec.table, spec.tsCol,
	)
	rows, err := e.db.QueryContext(ctx, q, before.UTC().Truncate(time.Microsecond))
	if err != nil {
		return nil, fmt.Errorf("list export windows for %s: %w", spec.table, err)
	}
	defer func() { _ = rows.Close() }()

	windows := make([]time.Time, 0)
	for rows.Next() {
		var win time.Time
		if err := rows.Scan(&win); err != nil {
			return nil, fmt.Errorf("scan export window for %s: %w", spec.table, err)
		}
		windows = append(windows, win.UTC())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate export windows for %s: %w", spec.table, err)
	}
	return windows, nil
}

// ExportParquetWindow exports rows in [windowStart, windowEnd) to outPath as ZSTD Parquet
// and records the max ingest_seq included so pruning cannot drop concurrently inserted rows.
func (e *DuckDBEngine) ExportParquetWindow(
	ctx context.Context,
	signal ingest.Signal,
	windowStart, windowEnd time.Time,
	outPath string,
) (ParquetBatch, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return ParquetBatch{}, err
	}
	startUTC := windowStart.UTC().Truncate(time.Microsecond)
	endUTC := windowEnd.UTC().Truncate(time.Microsecond)
	if !endUTC.After(startUTC) {
		return ParquetBatch{}, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ParquetBatch{}, errEngineClosed
	}

	var count, maxSeq int64
	snapQuery := fmt.Sprintf(
		"SELECT COUNT(*), COALESCE(MAX(ingest_seq), 0) FROM %s WHERE %s >= ? AND %s < ?",
		spec.table, spec.tsCol, spec.tsCol,
	)
	if err := e.db.QueryRowContext(ctx, snapQuery, startUTC, endUTC).Scan(&count, &maxSeq); err != nil {
		return ParquetBatch{}, fmt.Errorf("snapshot %s window: %w", spec.table, err)
	}
	if count == 0 {
		return ParquetBatch{}, nil
	}

	// DuckDB COPY does not accept ? bind parameters inside the inner SELECT; format UTC literals directly.
	selectSQL := fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s >= %s AND %s < %s AND ingest_seq <= %d ORDER BY %s ASC, ingest_seq ASC",
		spec.exportCols,
		spec.table,
		spec.tsCol, formatTimestampLiteral(startUTC),
		spec.tsCol, formatTimestampLiteral(endUTC),
		maxSeq,
		spec.tsCol,
	)
	if err := e.copyQueryToParquetLocked(ctx, outPath, selectSQL); err != nil {
		return ParquetBatch{}, err
	}

	return ParquetBatch{
		Signal:      signal,
		WindowStart: startUTC,
		WindowEnd:   endUTC,
		MaxSeq:      maxSeq,
		RowCount:    count,
	}, nil
}

// PruneParquetBatch deletes only the rows captured by a previously exported ParquetBatch.
func (e *DuckDBEngine) PruneParquetBatch(ctx context.Context, batch ParquetBatch) error {
	if batch.RowCount <= 0 {
		return nil
	}
	spec, err := specForSignal(batch.Signal)
	if err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEngineClosed
	}

	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE %s >= ? AND %s < ? AND ingest_seq <= ?",
		spec.table, spec.tsCol, spec.tsCol,
	)
	if _, err := e.db.ExecContext(ctx, delSQL, batch.WindowStart.UTC(), batch.WindowEnd.UTC(), batch.MaxSeq); err != nil {
		return fmt.Errorf("prune %s batch: %w", spec.table, err)
	}
	return nil
}

func (e *DuckDBEngine) copyQueryToParquetLocked(ctx context.Context, outPath, selectSQL string) error {
	escapedPath, err := escapeDuckDBString(outPath)
	if err != nil {
		return fmt.Errorf("invalid parquet output path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("create parquet output directory: %w", err)
	}

	copySQL := fmt.Sprintf("COPY (%s) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD)", selectSQL, escapedPath)
	if _, err := e.db.ExecContext(ctx, copySQL); err != nil {
		return fmt.Errorf("copy to parquet: %w", err)
	}
	return nil
}

// Close closes the underlying embedded DuckDB database idempotently.
func (e *DuckDBEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	return e.db.Close()
}

func formatTimestampLiteral(t time.Time) string {
	return fmt.Sprintf("TIMESTAMP '%s'", t.UTC().Format("2006-01-02 15:04:05.000000"))
}

func escapeDuckDBString(s string) (string, error) {
	if strings.ContainsRune(s, '\x00') {
		return "", errors.New("path contains NUL byte")
	}
	return strings.ReplaceAll(s, "'", "''"), nil
}

func encodeAttributes(attrs map[string]string) (string, error) {
	if len(attrs) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(attrs)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeAttributes(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil, nil
	}
	var attrs map[string]string
	if err := json.Unmarshal([]byte(trimmed), &attrs); err != nil {
		return nil, err
	}
	if len(attrs) == 0 {
		return nil, nil
	}
	return attrs, nil
}

func nullableTimeValue(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func encodeJSONSlice[T any](items []T) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeSpanEvents(raw string) ([]ingest.SpanEvent, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, nil
	}
	var events []ingest.SpanEvent
	if err := json.Unmarshal([]byte(trimmed), &events); err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}
	for i := range events {
		events[i].Timestamp = events[i].Timestamp.UTC()
	}
	return events, nil
}

func decodeSpanLinks(raw string) ([]ingest.SpanLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, nil
	}
	var links []ingest.SpanLink
	if err := json.Unmarshal([]byte(trimmed), &links); err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return nil, nil
	}
	return links, nil
}

func encodeHistogram(h *ingest.HistogramData) (string, error) {
	if h == nil {
		return "", nil
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeHistogram(raw string) (*ingest.HistogramData, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil, nil
	}
	var h ingest.HistogramData
	if err := json.Unmarshal([]byte(trimmed), &h); err != nil {
		return nil, err
	}
	return &h, nil
}

func normalizeLimit(limit, def int) int {
	if limit <= 0 {
		return def
	}
	return limit
}
