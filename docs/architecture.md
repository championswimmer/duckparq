# duckparq Architecture

`duckparq` is intentionally scoped for 2–3 side projects running on a single modest host (e.g., Railway). It optimizes for **zero external database dependencies**, **predictable memory**, and **object-storage economics** using embedded DuckDB + DuckLake.

## 1. Ingestion Layer (`collector/` & `internal/ingest/`)

- **OTel Collector (`otel/opentelemetry-collector-contrib`)** runs alongside or in front of `duckparq`:
  - `otlp` receiver on `:4317` (gRPC) and `:4318` (HTTP)
  - `datadog` receiver on `:8126` (Datadog APM traces, metrics, logs)
  - `statsd` receiver on `:8125` (DogStatsD metrics with tag parsing)
- **Native Datadog HTTP Intake (`internal/ingest/datadog_{logs,metrics,traces}.go`)**: Accepts Datadog Agent, `dd-trace`, and HTTP log/metric shippers directly on `:8080` over HTTPS using `DD-API-KEY` (or `dd-api-key` query / `/v1/input/{apiKey}`):
  - `GET /api/v1/validate`, `GET /info`
  - `POST /v0.4/traces`, `POST /v0.3/traces` (MsgPack + JSON, 64-bit & 128-bit `_dd.p.tid` trace IDs)
  - `POST /api/v2/series`, `POST /api/v1/series`, `POST /api/v1/distribution_points`, `POST /api/v1/sketches`
  - `POST /api/v2/logs`, `POST /v1/input`, `POST /v1/input/{apiKey}` (JSON, NDJSON, plain text, trace correlation)
- **OTLP HTTP Receiver (`internal/ingest/otlp_handler.go`)**: Accepts `/v1/traces`, `/v1/metrics`, and `/v1/logs` and pushes decoded records into the in-memory buffer.

## 2. In-Memory Buffer (`internal/ingest/buffer.go`)

- **Non-Blocking Hot Path**: Lock-protected slice buffer absorbs bursty writes in microseconds and flushes on a timer (`DUCKPARQ_FLUSH_INTERVAL`, default `1m` to avoid excessive small DuckLake snapshots) or batch threshold (`DUCKPARQ_FLUSH_MAX_BATCH`, default `5000`).
- **Direct DuckLake Appends**: Each buffer flush writes batches directly into the partitioned DuckLake tables (`lake.spans`, `lake.metrics`, `lake.logs`) inside a single transaction using `duckdb.NewAppender`.

## 3. DuckLake Lakehouse Storage (`internal/storage/ducklake.go`, `internal/storage/engine.go`, `internal/storage/s3.go`)

`duckparq` uses DuckDB's **DuckLake** extension (`duckdb-go/v2 v2.20001.0` / DuckDB `v2.0.1`) as its sole storage engine:

- **Embedded Local Catalog + `DATA_PATH`**:
  - On startup, `DuckLakeEngine` creates the S3 `httpfs` secret (`BuildS3SecretSQL`, if S3 is configured) before attaching the catalog:
    ```sql
    ATTACH 'ducklake:<catalogPath>' AS lake (DATA_PATH '<dataPath>', DATA_INLINING_ROW_LIMIT 0)
    ```
  - `DUCKPARQ_DUCKLAKE_CATALOG_PATH` defaults to `catalog.ducklake` alongside `DUCKPARQ_DB_PATH` (or `:memory:` for ephemeral test instances).
  - When S3 is configured (`DUCKPARQ_S3_*`, `AWS_*`, or Railway Bucket vars), `DATA_PATH` is automatically `s3://<bucket>/<prefix>/` (or `s3://<bucket>/` when prefix is empty). Without S3, `DATA_PATH` defaults to `DUCKPARQ_DUCKLAKE_DATA_PATH` (`<dir(catalogPath)>/ducklake_data`).
  - `DATA_INLINING_ROW_LIMIT 0` ensures every flush writes Parquet files directly to `DATA_PATH` instead of inlining small batches inside the catalog database.
- **Daily Partitioning & Object Layout**:
  - Each table is partitioned by UTC day (`ALTER TABLE lake.<table> SET PARTITIONED BY (year(ts), month(ts), day(ts))` on `start_time` for `spans` and `timestamp` for `metrics` and `logs`), which is idempotent across restarts.
  - DuckLake writes ZSTD Parquet files at:
    ```
    <dataPath>/main/<table>/year=YYYY/month=M/day=D/ducklake-<uuid>.parquet
    ```
    Examples:
    - `s3://my-bucket/telemetry/main/spans/year=2026/month=12/day=10/ducklake-019b....parquet`
    - `s3://my-bucket/telemetry/main/metrics/year=2026/month=12/day=10/ducklake-019b....parquet`
    - `s3://my-bucket/telemetry/main/logs/year=2026/month=12/day=10/ducklake-019b....parquet`
- **Zero-`LIST` Catalog Pruning**:
  - Because `catalog.ducklake` tracks every active Parquet file path, partition boundary, and column min/max metadata locally, time-range and service queries resolve exact object keys from local metadata and issue **zero S3 `LIST` calls**. Only matching day Parquet files are fetched via `GET` / byte-range requests.
- **Provider Support**: Works identically with Railway Buckets (Tigris), Cloudflare R2, AWS S3, and local MinIO.

## 4. Daily Maintenance & Catalog Backup (`RunMaintenance`)

A background scheduler triggers `DuckLakeEngine.RunMaintenance` once daily (at `00:30 UTC` via `DefaultMaintenanceOffset = 30 * time.Minute`):

1. **Retention Pruning**: If `DUCKPARQ_RETENTION > 0` (default `720h` = 30 days; `0` disables pruning), deletes rows older than `now - retention` from `lake.spans`, `lake.metrics`, and `lake.logs`. Whole-day deletes drop entire Parquet file references directly without creating delete files; partial-day deletes write `*-delete.parquet` sidecars.
2. **Delete-File Rewrite**: Calls `CALL ducklake_rewrite_data_files('lake', delete_threshold => 0.0)` when partial-day delete files were produced so obsolete rows are physically rewritten out.
3. **Compaction**: Calls `CALL ducklake_merge_adjacent_files('lake')` to merge small flush files within partitions into larger query-friendly Parquet files.
4. **Snapshot Expiration**: Calls `CALL ducklake_expire_snapshots('lake', older_than => TIMESTAMP '...')` (default 24h snapshot age) to retire old metadata snapshots.
5. **Physical File Cleanup**: Calls `CALL ducklake_cleanup_old_files('lake', cleanup_all => true)` to physically remove orphaned/expired Parquet files (on S3, issued as batch `POST /<bucket>?delete=` XML requests).
6. **Consistent S3 Catalog Backup**: Holding the engine mutex, `DuckLakeEngine` runs `DETACH lake`, copies `catalog.ducklake` to a temporary snapshot file, immediately re-`ATTACH`es `lake`, and uploads the snapshot to `<prefix>/_catalog/catalog.ducklake` via `CatalogBackupStore`. Restoring that file onto a fresh volume recovers all surviving data without S3 `LIST` scans.

## 5. Build-Time Extension Bundling

- In `Dockerfile`, the `go-builder` stage runs:
  ```sh
  DUCKPARQ_DUCKDB_EXTENSION_DIR=/out/extensions /out/duckparq -install-extensions
  ```
  pre-installing and verifying `httpfs` and `ducklake` for the exact target architecture and pinned DuckDB version (`duckdb-go/v2 v2.20001.0` / DuckDB `v2.0.1`).
- The runtime stage copies `/out/extensions` to `/app/extensions` and sets `DUCKPARQ_DUCKDB_EXTENSION_DIR=/app/extensions`.
- At runtime, `DuckLakeEngine` sets `extension_directory` and loads `httpfs` and `ducklake` directly from disk (`LOAD`), working even with `autoinstall_known_extensions=false` and zero outbound extension downloads.

## 6. Query API & Frontend (`internal/query/`, `web/`)

- **Query API (`/api/v1/*`)**: Exposes health, service list, trace search, metric time-series, and log queries.
- **Frontend (`web/`)**: React + TypeScript + Tailwind CSS + **uPlot** (`uplot`). Columnar JSON responses map cleanly to uPlot's `[timestamps[], series1[], ...]` data model so rendering tens of thousands of points stays at 60fps.

### Service tags

The Services page lets an admin tag an exact service name, including one that has yet to send data. The registry lives in the auth SQLite database (`DUCKPARQ_AUTH_DB_PATH`). Back up this file separately to retain tags and auth state when replacing the volume.

- `PUT /api/v1/service-tags` replaces the service's tags. For example, send `{"service":"backend/api","tags":{"project":"onepixel","lang":"go"}}`. An empty tags object clears the service. The registry allows five axes and twenty distinct values per axis.
- `GET /api/v1/tags` returns dropdown choices such as `{"axes":{"lang":["go"],"project":["onepixel"]}}`.
- `GET /api/v1/services` returns sorted names in `services` and matching `{name,lastSeen,tags}` records in `serviceDetails`. A pre-tagged service has a null `lastSeen`. With a start or end time, discovery includes services observed within that range.
- The services, traces, metrics and logs endpoints accept repeated filters such as `?tag=project:onepixel&tag=lang:go`. All tags and any exact `service` parameter must match. DuckLake receives the resolved names as bound parameters, so edits apply to historical telemetry immediately.
