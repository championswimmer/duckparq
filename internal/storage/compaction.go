package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"github.com/championswimmer/duckparq/internal/ingest"
)

const (
	// CompactedHourPartition is the Hive hr= partition value used for compacted
	// daily Parquet files (<prefix>/<signal>/dt=YYYY-MM-DD/hr=all/day.parquet).
	CompactedHourPartition = "all"

	// CompactedDayFilename is the filename of a daily compacted Parquet object.
	CompactedDayFilename = "day.parquet"

	// DefaultCompactionRowGroupSize sets the target Parquet row group size for
	// compacted daily files so DuckDB row-group pruning stays effective.
	DefaultCompactionRowGroupSize = 122880

	// DefaultCompactionOffset is the default UTC time-of-day (00:30 UTC) when
	// daily compaction runs for previous completed UTC days.
	DefaultCompactionOffset = 30 * time.Minute
)

// DayPartitionPrefix returns the UTC Hive day prefix:
// <prefix>/<signal>/dt=YYYY-MM-DD/
func DayPartitionPrefix(prefix string, signal ingest.Signal, day time.Time) string {
	utcDay := day.UTC().Format("2006-01-02")
	return signalObjectPrefix(prefix, signal) + "dt=" + utcDay + "/"
}

// CompactedDayKey returns the object key for a compacted UTC day Parquet file:
// <prefix>/<signal>/dt=YYYY-MM-DD/hr=all/day.parquet
func CompactedDayKey(prefix string, signal ingest.Signal, day time.Time) string {
	return DayPartitionPrefix(prefix, signal, day) + "hr=" + CompactedHourPartition + "/" + CompactedDayFilename
}

func signalObjectPrefix(prefix string, signal ingest.Signal) string {
	cleanPrefix := strings.Trim(prefix, "/")
	if cleanPrefix == "" {
		return string(signal) + "/"
	}
	return cleanPrefix + "/" + string(signal) + "/"
}

// CompactionOffset computes the UTC time-of-day offset for daily compaction so
// it waits past exportGrace and one flushInterval after 00:00 UTC (minimum 00:30 UTC).
func CompactionOffset(exportGrace, flushInterval time.Duration) time.Duration {
	if exportGrace < 0 {
		exportGrace = 0
	}
	if flushInterval < 0 {
		flushInterval = 0
	}
	offset := exportGrace + flushInterval + 5*time.Minute
	if offset < DefaultCompactionOffset {
		offset = DefaultCompactionOffset
	}
	const maxOffset = 23*time.Hour + 30*time.Minute
	if offset > maxOffset {
		offset = maxOffset
	}
	return offset
}

// NextDailyCompactionTime returns the next UTC instant at 00:00 + offset
// strictly after now.
func NextDailyCompactionTime(now time.Time, offset time.Duration) time.Time {
	if offset <= 0 {
		offset = DefaultCompactionOffset
	}
	utc := now.UTC()
	dayStart := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
	next := dayStart.Add(offset)
	if !next.After(utc) {
		next = dayStart.Add(24 * time.Hour).Add(offset)
	}
	return next
}

// ParquetCompactor merges closed-day hourly Parquet files in S3 into a single
// timestamp-sorted Parquet object per signal per UTC day.
type ParquetCompactor struct {
	store        ObjectStore
	prefix       string
	tempDir      string
	exportGrace  time.Duration
	rowGroupSize int
}

// NewParquetCompactor creates a ParquetCompactor with DefaultParquetExportGrace
// and DefaultCompactionRowGroupSize.
func NewParquetCompactor(store ObjectStore, prefix string) *ParquetCompactor {
	return &ParquetCompactor{
		store:        store,
		prefix:       prefix,
		exportGrace:  DefaultParquetExportGrace,
		rowGroupSize: DefaultCompactionRowGroupSize,
	}
}

// SetExportGrace configures the grace period used to determine when a UTC day
// has fully closed before compacting it.
func (c *ParquetCompactor) SetExportGrace(d time.Duration) {
	if d < 0 {
		d = 0
	}
	c.exportGrace = d
}

// CompactDay compacts all signals for the given UTC calendar day.
func (c *ParquetCompactor) CompactDay(ctx context.Context, day time.Time) error {
	if c.store == nil {
		return nil
	}
	utcDay := day.UTC().Truncate(24 * time.Hour)
	var errs []error
	for _, signal := range allSignals {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if _, err := c.CompactDaySignal(ctx, signal, utcDay); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CompactDaySignal compacts all Parquet files for a single signal and UTC day into
// <prefix>/<signal>/dt=YYYY-MM-DD/hr=all/day.parquet. It returns true if a new
// compacted object was written.
func (c *ParquetCompactor) CompactDaySignal(ctx context.Context, signal ingest.Signal, day time.Time) (bool, error) {
	if c.store == nil {
		return false, nil
	}
	utcDay := day.UTC().Truncate(24 * time.Hour)
	dayPrefix := DayPartitionPrefix(c.prefix, signal, utcDay)
	objs, err := c.store.ListObjects(ctx, dayPrefix)
	if err != nil {
		return false, err
	}

	keys := make([]string, 0, len(objs))
	for _, obj := range objs {
		if strings.HasSuffix(obj.Key, ".parquet") {
			keys = append(keys, obj.Key)
		}
	}
	return c.compactSignalDayKeys(ctx, signal, utcDay, keys)
}

// CompactCompletedDays scans each signal in S3 and compacts any UTC day whose
// 24-hour window ended at or before ClosedHourCutoff(now, exportGrace).
func (c *ParquetCompactor) CompactCompletedDays(ctx context.Context, now time.Time) error {
	if c.store == nil {
		return nil
	}
	exportCutoff := ClosedHourCutoff(now, c.exportGrace)

	var errs []error
	for _, signal := range allSignals {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if err := c.compactCompletedDaysForSignal(ctx, signal, exportCutoff); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *ParquetCompactor) compactCompletedDaysForSignal(
	ctx context.Context,
	signal ingest.Signal,
	exportCutoff time.Time,
) error {
	sigPrefix := signalObjectPrefix(c.prefix, signal)
	objs, err := c.store.ListObjects(ctx, sigPrefix)
	if err != nil {
		return err
	}

	byDay := make(map[time.Time][]string)
	for _, obj := range objs {
		day, ok := parseDayFromSignalKey(sigPrefix, obj.Key)
		if !ok {
			continue
		}
		if day.Add(24 * time.Hour).After(exportCutoff) {
			continue
		}
		byDay[day] = append(byDay[day], obj.Key)
	}

	days := make([]time.Time, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	slices.SortFunc(days, func(a, b time.Time) int {
		return a.Compare(b)
	})

	var errs []error
	for _, day := range days {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if _, err := c.compactSignalDayKeys(ctx, signal, day, byDay[day]); err != nil {
			errs = append(errs, fmt.Errorf("compact %s %s: %w", signal, day.Format("2006-01-02"), err))
		}
	}
	return errors.Join(errs...)
}

func parseDayFromSignalKey(sigPrefix, key string) (time.Time, bool) {
	if !strings.HasPrefix(key, sigPrefix) || !strings.HasSuffix(key, ".parquet") {
		return time.Time{}, false
	}
	rel := strings.TrimPrefix(key, sigPrefix)
	slash := strings.IndexByte(rel, '/')
	if slash <= 0 {
		return time.Time{}, false
	}
	part := rel[:slash]
	if !strings.HasPrefix(part, "dt=") {
		return time.Time{}, false
	}
	day, err := time.Parse("2006-01-02", strings.TrimPrefix(part, "dt="))
	if err != nil {
		return time.Time{}, false
	}
	return day.UTC(), true
}

func (c *ParquetCompactor) compactSignalDayKeys(
	ctx context.Context,
	signal ingest.Signal,
	day time.Time,
	sourceKeys []string,
) (bool, error) {
	spec, err := specForSignal(signal)
	if err != nil {
		return false, err
	}
	if len(sourceKeys) == 0 {
		return false, nil
	}

	keys := slices.Clone(sourceKeys)
	slices.Sort(keys)
	destKey := CompactedDayKey(c.prefix, signal, day)
	if len(keys) == 1 && keys[0] == destKey {
		return false, nil
	}
	hasExistingCompacted := slices.Contains(keys, destKey)

	tmpDir, err := os.MkdirTemp(c.tempDir, "duckparq-compact-*")
	if err != nil {
		return false, fmt.Errorf("create compaction temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	srcDir := filepath.Join(tmpDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return false, fmt.Errorf("create compaction source dir: %w", err)
	}

	localPaths := make([]string, 0, len(keys))
	for i, key := range keys {
		localPath := filepath.Join(srcDir, fmt.Sprintf("%06d.parquet", i))
		if err := c.downloadToFile(ctx, key, localPath); err != nil {
			return false, err
		}
		localPaths = append(localPaths, localPath)
	}

	outPath := filepath.Join(tmpDir, CompactedDayFilename)
	rowCount, err := c.mergeParquetFiles(ctx, spec.tsCol, localPaths, outPath, hasExistingCompacted)
	if err != nil {
		return false, err
	}
	if rowCount == 0 {
		return false, nil
	}

	if err := uploadFileToStore(ctx, c.store, destKey, outPath); err != nil {
		return false, err
	}

	// Delete source objects only after the compacted object upload succeeds.
	var delErrs []error
	for _, srcKey := range keys {
		if srcKey == destKey {
			continue
		}
		if err := c.store.DeleteObject(ctx, srcKey); err != nil {
			delErrs = append(delErrs, err)
		}
	}
	return true, errors.Join(delErrs...)
}

func (c *ParquetCompactor) downloadToFile(ctx context.Context, key, dstPath string) error {
	reader, err := c.store.GetObject(ctx, key)
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()

	file, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create compaction source file %q: %w", dstPath, err)
	}
	if _, err := io.Copy(file, reader); err != nil {
		_ = file.Close()
		return fmt.Errorf("download %q: %w", key, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close compaction source file %q: %w", dstPath, err)
	}
	return nil
}

func (c *ParquetCompactor) mergeParquetFiles(
	ctx context.Context,
	tsCol string,
	localPaths []string,
	outPath string,
	deduplicate bool,
) (int64, error) {
	connector, err := duckdb.NewConnector(":memory:", nil)
	if err != nil {
		return 0, fmt.Errorf("open compaction duckdb connector: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()

	escapedList, err := formatDuckDBStringList(localPaths)
	if err != nil {
		return 0, fmt.Errorf("invalid compaction input path: %w", err)
	}
	escapedOut, err := escapeDuckDBString(outPath)
	if err != nil {
		return 0, fmt.Errorf("invalid compaction output path: %w", err)
	}

	var count int64
	countSQL := fmt.Sprintf(
		"SELECT COUNT(*) FROM read_parquet(%s, hive_partitioning=false, union_by_name=true)",
		escapedList,
	)
	if err := db.QueryRowContext(ctx, countSQL).Scan(&count); err != nil {
		return 0, fmt.Errorf("count compaction rows: %w", err)
	}
	if count == 0 {
		return 0, nil
	}

	selectClause := "SELECT *"
	if deduplicate {
		selectClause = "SELECT DISTINCT *"
	}
	rowGroupSize := c.rowGroupSize
	if rowGroupSize <= 0 {
		rowGroupSize = DefaultCompactionRowGroupSize
	}

	copySQL := fmt.Sprintf(
		"COPY (%s FROM read_parquet(%s, hive_partitioning=false, union_by_name=true) ORDER BY %s ASC) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD, ROW_GROUP_SIZE %d)",
		selectClause, escapedList, tsCol, escapedOut, rowGroupSize,
	)
	if _, err := db.ExecContext(ctx, copySQL); err != nil {
		return 0, fmt.Errorf("compact parquet files: %w", err)
	}
	return count, nil
}

func formatDuckDBStringList(paths []string) (string, error) {
	items := make([]string, 0, len(paths))
	for _, p := range paths {
		escaped, err := escapeDuckDBString(p)
		if err != nil {
			return "", err
		}
		items = append(items, "'"+escaped+"'")
	}
	return "[" + strings.Join(items, ", ") + "]", nil
}
