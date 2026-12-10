package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

var allSignals = []ingest.Signal{
	ingest.SignalTraces,
	ingest.SignalMetrics,
	ingest.SignalLogs,
}

// PartitionKey builds a Hive-partitioned object key in UTC for DuckDB partition pruning:
// <prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batchID>.parquet
func PartitionKey(prefix string, signal ingest.Signal, ts time.Time, batchID string) string {
	utc := ts.UTC()
	cleanPrefix := strings.Trim(prefix, "/")
	cleanBatch := strings.TrimSuffix(strings.TrimSpace(batchID), ".parquet")
	if cleanBatch == "" {
		cleanBatch = fmt.Sprintf("%d", utc.UnixNano())
	}

	parts := make([]string, 0, 5)
	if cleanPrefix != "" {
		parts = append(parts, cleanPrefix)
	}
	parts = append(parts,
		string(signal),
		"dt="+utc.Format("2006-01-02"),
		"hr="+utc.Format("15"),
		cleanBatch+".parquet",
	)
	return strings.Join(parts, "/")
}

// DefaultParquetExportGrace is the default delay after a UTC hour closes before
// its rows are exported to Parquet, giving late-arriving telemetry time to land.
const DefaultParquetExportGrace = 5 * time.Minute

// ClosedHourCutoff returns the exclusive upper bound for closed UTC hour windows
// that ended at least grace before now. The returned timestamp is always aligned
// to a UTC hour boundary, so the current still-open hour is never exported.
func ClosedHourCutoff(now time.Time, grace time.Duration) time.Time {
	if grace < 0 {
		grace = 0
	}
	return now.UTC().Add(-grace).Truncate(time.Hour)
}

// ParquetFlusher coordinates exporting aged rows from DuckDB into Parquet
// files and uploading them to an S3-compatible ObjectStore.
type ParquetFlusher struct {
	engine       Engine
	store        ObjectStore
	prefix       string
	tempDir      string
	hotRetention time.Duration
	exportGrace  time.Duration
}

// NewParquetFlusher creates a ParquetFlusher with immediate pruning (hotRetention=0)
// and DefaultParquetExportGrace (5m).
func NewParquetFlusher(engine Engine, store ObjectStore, prefix string) *ParquetFlusher {
	return &ParquetFlusher{
		engine:      engine,
		store:       store,
		prefix:      prefix,
		exportGrace: DefaultParquetExportGrace,
	}
}

// NewParquetFlusherWithRetention creates a ParquetFlusher that decouples S3 archival
// from hot DuckDB retention pruning by keeping exported rows hot for hotRetention.
func NewParquetFlusherWithRetention(engine Engine, store ObjectStore, prefix string, hotRetention time.Duration) *ParquetFlusher {
	f := NewParquetFlusher(engine, store, prefix)
	f.SetHotRetention(hotRetention)
	return f
}

// SetHotRetention sets how long exported rows remain in local DuckDB before pruning.
func (f *ParquetFlusher) SetHotRetention(d time.Duration) {
	if d < 0 {
		d = 0
	}
	f.hotRetention = d
}

// SetExportGrace sets how long after a UTC hour closes before its rows are exported.
func (f *ParquetFlusher) SetExportGrace(d time.Duration) {
	if d < 0 {
		d = 0
	}
	f.exportGrace = d
}

// FlushOnce exports eligible closed-hour partitions for all signals to ZSTD Parquet,
// uploads them under UTC Hive-partitioned keys, and prunes exported hot rows only after
// upload succeeds.
func (f *ParquetFlusher) FlushOnce(ctx context.Context, now time.Time) error {
	if f.engine == nil || f.store == nil {
		return nil
	}

	nowUTC := now.UTC().Truncate(time.Microsecond)
	exportCutoff := ClosedHourCutoff(nowUTC, f.exportGrace)
	archiver, hasWindows := f.engine.(WindowedArchiver)

	var errs []error
	for _, signal := range allSignals {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}

		if hasWindows {
			if err := f.flushSignalWindows(ctx, archiver, signal, exportCutoff, nowUTC); err != nil {
				errs = append(errs, err)
			}
			continue
		}

		if err := f.flushSignalFallback(ctx, signal, nowUTC); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (f *ParquetFlusher) flushSignalWindows(
	ctx context.Context,
	archiver WindowedArchiver,
	signal ingest.Signal,
	exportCutoff, now time.Time,
) error {
	windows, err := archiver.ListExportWindows(ctx, signal, exportCutoff)
	if err != nil {
		return err
	}

	var errs []error
	for _, windowStart := range windows {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		windowEnd := windowStart.Add(time.Hour)
		if windowEnd.After(exportCutoff) {
			windowEnd = exportCutoff
		}
		if err := f.flushWindow(ctx, archiver, signal, windowStart, windowEnd, now); err != nil {
			errs = append(errs, err)
		}
	}

	if ctx.Err() == nil {
		pruneBefore := now.Add(-f.hotRetention)
		if _, err := archiver.PruneExportedBefore(ctx, signal, pruneBefore); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (f *ParquetFlusher) flushWindow(
	ctx context.Context,
	archiver WindowedArchiver,
	signal ingest.Signal,
	windowStart, windowEnd, now time.Time,
) error {
	return f.withTempFile(func(tmpPath string) error {
		batch, err := archiver.ExportParquetWindow(ctx, signal, windowStart, windowEnd, tmpPath)
		if err != nil || batch.RowCount == 0 {
			return err
		}

		key := PartitionKey(f.prefix, signal, batch.WindowStart, newBatchID(now))
		if err := f.uploadFile(ctx, key, tmpPath); err != nil {
			return err
		}

		// Mark exported only after PutObject succeeds so hot rows are never lost or
		// skipped on S3 errors; hot pruning happens independently once older than HotRetention.
		return archiver.MarkParquetBatchExported(ctx, batch)
	})
}

func (f *ParquetFlusher) flushSignalFallback(ctx context.Context, signal ingest.Signal, now time.Time) error {
	return f.withTempFile(func(tmpPath string) error {
		count, err := f.engine.ExportParquet(ctx, signal, tmpPath)
		if err != nil || count == 0 {
			return err
		}
		key := PartitionKey(f.prefix, signal, now, newBatchID(now))
		return f.uploadFile(ctx, key, tmpPath)
	})
}

func (f *ParquetFlusher) withTempFile(fn func(tmpPath string) error) error {
	tmpDir, err := os.MkdirTemp(f.tempDir, "duckparq-parquet-*")
	if err != nil {
		return fmt.Errorf("create parquet temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	return fn(filepath.Join(tmpDir, "batch.parquet"))
}

func (f *ParquetFlusher) uploadFile(ctx context.Context, key, path string) error {
	return uploadFileToStore(ctx, f.store, key, path)
}

func uploadFileToStore(ctx context.Context, store ObjectStore, key, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open parquet file %q: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat parquet file %q: %w", path, err)
	}
	return store.PutObject(ctx, key, file, info.Size())
}

func newBatchID(now time.Time) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", now.UTC().UnixNano())
	}
	return fmt.Sprintf("%d-%s", now.UTC().UnixNano(), hex.EncodeToString(b[:]))
}
