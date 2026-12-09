package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/ingest"
)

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

// ParquetFlusher coordinates exporting aged rows from DuckDB into Parquet
// files and uploading them to an S3-compatible ObjectStore.
type ParquetFlusher struct {
	engine Engine
	store  ObjectStore
	prefix string
}

// NewParquetFlusher creates a ParquetFlusher.
func NewParquetFlusher(engine Engine, store ObjectStore, prefix string) *ParquetFlusher {
	return &ParquetFlusher{
		engine: engine,
		store:  store,
		prefix: prefix,
	}
}

// FlushOnce exports eligible partitions for all signals to Parquet and uploads them.
func (f *ParquetFlusher) FlushOnce(ctx context.Context, now time.Time) error {
	if f.engine == nil || f.store == nil {
		return nil
	}

	// TODO(phase-2): Export completed time windows from DuckDB to a temp Parquet
	// file via Engine.ExportParquet, stream it to f.store.PutObject under
	// PartitionKey(f.prefix, signal, now, batchID), and prune exported hot rows.
	_ = ctx
	_ = now
	return nil
}
