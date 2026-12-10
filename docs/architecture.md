# duckparq Architecture

`duckparq` is intentionally scoped for 2–3 side projects running on a single modest host (e.g., Railway). It optimizes for **zero external database dependencies**, **predictable memory**, and **object-storage economics**.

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

## 2. Hot Buffer & Embedded DuckDB (`internal/ingest/buffer.go`, `internal/storage/duckdb.go`)

- **In-Memory Buffer**: Lock-protected slice/ring buffer absorbs bursty writes in microseconds and flushes on a timer (`DUCKPARQ_FLUSH_INTERVAL`) or batch threshold (`DUCKPARQ_FLUSH_MAX_BATCH`).
- **Embedded DuckDB**: Receives bulk inserts from the buffer into local hot tables (`spans`, `metrics`, `logs`). Serving recent queries (the current still-open UTC hour + `DUCKPARQ_PARQUET_EXPORT_GRACE` plus exported rows kept for `DUCKPARQ_HOT_RETENTION`, default `24h`) directly from local DuckDB avoids S3 round-trips.

## 3. Parquet Export, Daily Compaction & S3-Compatible Storage (`internal/storage/parquet.go`, `internal/storage/compaction.go`, `internal/storage/s3.go`)

- **Closed-Hour Export**: Periodically (`DUCKPARQ_PARQUET_FLUSH_INTERVAL`, default `5m`), `ParquetFlusher` exports only closed UTC hour windows that ended at least `DUCKPARQ_PARQUET_EXPORT_GRACE` (default `5m`) ago (`cutoff = (now - grace).Truncate(1h)`). This produces at most one ZSTD-compressed Parquet file per signal per closed hour (`24/day` instead of `~288/day`), while keeping the current open hour hot in DuckDB.
- **Daily Compaction**: Once a day (at `00:30 UTC` or after `export_grace + flush_interval + 5m`, controlled by `DUCKPARQ_PARQUET_COMPACTION_ENABLED`, default `true`), `ParquetCompactor` merges each completed previous UTC day's files per signal into a single timestamp-sorted Parquet file (`ROW_GROUP_SIZE 122880`, ZSTD compression), uploads `day.parquet`, and deletes the hourly source objects only after the upload succeeds.
- **Hive Partitioning Layout**:
  - Hourly closed-window files:
    ```
    <prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batch_id>.parquet
    ```
    Examples:
    - `telemetry/traces/dt=2026-12-09/hr=21/01JABC.parquet`
    - `telemetry/metrics/dt=2026-12-09/hr=21/01JABD.parquet`
    - `telemetry/logs/dt=2026-12-09/hr=21/01JABE.parquet`
  - Daily compacted files:
    ```
    <prefix>/<signal>/dt=YYYY-MM-DD/hr=all/day.parquet
    ```
    Example:
    - `telemetry/traces/dt=2026-12-09/hr=all/day.parquet`
- **Provider Support**: Works identically with Railway Buckets (Tigris), Cloudflare R2, AWS S3, and local MinIO.
- **Federated Queries**: Historical queries combine local hot DuckDB tables with `read_parquet('.../dt=*/hr=*/*.parquet', hive_partitioning=true, union_by_name=true)` via DuckDB `httpfs`. Hive partition pruning narrows `dt=` and `hr=` while always matching `hr=all` on compacted days so timestamp-sorted row-group min/max stats can skip within the day.

## 4. Query API & Frontend (`internal/query/`, `web/`)

- **Query API (`/api/v1/*`)**: Exposes health, service list, trace search, metric time-series, and log queries.
- **Frontend (`web/`)**: React + TypeScript + Tailwind CSS + **uPlot** (`uplot`). Columnar JSON responses map cleanly to uPlot's `[timestamps[], series1[], ...]` data model so rendering tens of thousands of points stays at 60fps.
