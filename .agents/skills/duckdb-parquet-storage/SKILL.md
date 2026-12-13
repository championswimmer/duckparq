---
name: duckdb-parquet-storage
description: >-
  Use when working on the in-memory flush pipeline, embedded DuckLake catalog
  or queries, Parquet daily partitioning and maintenance, or S3/Tigris/R2/MinIO
  object storage in internal/storage/.
---

# DuckLake, Parquet & S3 Storage Skill

## Scope

- `internal/storage/engine.go` (shared interfaces, `signalSpecs`, `BuildS3SecretSQL`, `NextDailyMaintenanceTime`)
- `internal/storage/ducklake.go` (`DuckLakeEngine`, `InstallDuckDBExtensions`, `RunMaintenance`)
- `internal/storage/s3.go` (`ObjectStore`, `S3ObjectStore`, `ValidateS3Config`)
- `internal/config/config.go` (DuckLake, S3 & flush config)

## Architecture Rules

1. **Pure DuckLake Storage**:
   - `ingest.Buffer` flushes batches (runtime setting `flush_interval`, default `1m`) directly into DuckLake tables (`lake.spans`, `lake.metrics`, `lake.logs`) via `duckdb.NewAppender`.
   - Always `ATTACH 'ducklake:<catalogPath>' AS lake (DATA_PATH '<dataPath>', DATA_INLINING_ROW_LIMIT 0)` so flushes write Parquet files immediately (`<dataPath>/main/<table>/year=YYYY/month=M/day=D/ducklake-<uuid>.parquet`).
   - Tables are partitioned by `(year(ts), month(ts), day(ts))` in UTC so DuckLake catalog metadata prunes queries with **zero S3 `LIST` calls**.
2. **Daily Maintenance (`RunMaintenance`)**:
   - Scheduled daily via `NextDailyMaintenanceTime(now, DefaultMaintenanceOffset)`.
   - Deletes rows older than the `retention` runtime setting (default `720h`, `0` disables), runs `ducklake_rewrite_data_files`, `ducklake_merge_adjacent_files`, `ducklake_expire_snapshots`, `ducklake_cleanup_old_files`, and backs up `catalog.ducklake` to `<prefix>/_catalog/catalog.ducklake` on S3.
3. **Offline Extensions & S3 Compatibility**:
   - Load `httpfs` and `ducklake` from `DUCKPARQ_DUCKDB_EXTENSION_DIR` (`/app/extensions` in Docker, pre-installed via `-install-extensions`) before falling back to `INSTALL`.
   - Create the S3 secret (`BuildS3SecretSQL`) BEFORE `ATTACH` when S3 is configured; respect `Endpoint`, `Region` (`auto` default for Tigris/R2), and `ForcePathStyle` (`true` for MinIO).

## Verification

```bash
go test -v ./internal/storage/... ./internal/config/...
```
