---
name: duckdb-parquet-storage
description: >-
  Use when working on the in-memory flush pipeline, embedded DuckDB schema or
  queries, Parquet export formatting, Hive partitioning, or S3/Tigris/R2/MinIO
  object storage in internal/storage/.
---

# DuckDB, Parquet & S3 Storage Skill

## Scope

- `internal/storage/duckdb.go`
- `internal/storage/parquet.go`
- `internal/storage/s3.go`
- `internal/config/config.go` (S3 & flush config)

## Architecture Rules

1. **Three-Tier Lifecycle**:
   - **Hot**: `ingest.Buffer` flushes batches into embedded DuckDB (`DUCKPARQ_DB_PATH`).
   - **Warm**: Local DuckDB tables serve recent time windows directly.
   - **Cold**: Periodic `ParquetFlusher` exports aged windows to ZSTD-compressed Parquet files and uploads to S3-compatible storage.
2. **Hive Partition Key Format**:
   - Always use `storage.PartitionKey(prefix, signal, ts, batchID)`:
     `<prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batchID>.parquet`
   - Timestamps in partition keys must always be normalized to **UTC**.
3. **S3 Compatibility**:
   - Never hardcode AWS-only endpoints or virtual-hosted assumptions.
   - Respect `Endpoint`, `Region` (`auto` default for Tigris/R2), and `ForcePathStyle` (`true` for MinIO).

## Verification

```bash
go test -v ./internal/storage/... ./internal/config/...
```
