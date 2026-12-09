# duckparq Architecture

`duckparq` is intentionally scoped for 2–3 side projects running on a single modest host (e.g., Railway). It optimizes for **zero external database dependencies**, **predictable memory**, and **object-storage economics**.

## 1. Ingestion Layer (`collector/` & `internal/ingest/`)

- **OTel Collector (`otel/opentelemetry-collector-contrib`)** runs alongside or in front of `duckparq`:
  - `otlp` receiver on `:4317` (gRPC) and `:4318` (HTTP)
  - `datadog` receiver on `:8126` (Datadog APM traces, metrics, logs)
  - `statsd` receiver on `:8125` (DogStatsD metrics with tag parsing)
- **Datadog Sidecar Hook**: Where Datadog SDKs or agents emit payloads not covered by `datadogreceiver` (e.g., proprietary profile/RUM endpoints), a lightweight sidecar or Go HTTP translator under `internal/ingest/` normalizes them into internal `Span`, `MetricPoint`, and `LogRecord` structs.
- **OTLP HTTP Receiver (`internal/ingest/otlp_handler.go`)**: Accepts `/v1/traces`, `/v1/metrics`, and `/v1/logs` and pushes decoded records into the in-memory buffer.

## 2. Hot Buffer & Embedded DuckDB (`internal/ingest/buffer.go`, `internal/storage/duckdb.go`)

- **In-Memory Buffer**: Lock-protected slice/ring buffer absorbs bursty writes in microseconds and flushes on a timer (`DUCKPARQ_FLUSH_INTERVAL`) or batch threshold (`DUCKPARQ_FLUSH_MAX_BATCH`).
- **Embedded DuckDB**: Receives bulk inserts from the buffer into local hot tables (`spans`, `metrics`, `logs`). Serving recent queries (e.g., last 15–60 minutes) directly from local DuckDB avoids S3 round-trips.

## 3. Parquet Export & S3-Compatible Storage (`internal/storage/parquet.go`, `internal/storage/s3.go`)

- Periodically (`DUCKPARQ_PARQUET_FLUSH_INTERVAL`), completed time windows are exported via DuckDB `COPY (...) TO ... (FORMAT PARQUET, COMPRESSION ZSTD)` and uploaded to object storage.
- **Hive Partitioning Layout**:
  ```
  <prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batch_id>.parquet
  ```
  Examples:
  - `telemetry/traces/dt=2026-12-09/hr=21/01JABC.parquet`
  - `telemetry/metrics/dt=2026-12-09/hr=21/01JABD.parquet`
  - `telemetry/logs/dt=2026-12-09/hr=21/01JABE.parquet`
- **Provider Support**: Works identically with Railway Buckets (Tigris), Cloudflare R2, AWS S3, and local MinIO.
- **Federated Queries**: Historical queries combine local hot DuckDB tables with `read_parquet('s3://.../dt=.../*.parquet', hive_partitioning=true)` via DuckDB `httpfs`.

## 4. Query API & Frontend (`internal/query/`, `web/`)

- **Query API (`/api/v1/*`)**: Exposes health, service list, trace search, metric time-series, and log queries.
- **Frontend (`web/`)**: React + TypeScript + Tailwind CSS + **uPlot** (`uplot`). Columnar JSON responses map cleanly to uPlot's `[timestamps[], series1[], ...]` data model so rendering tens of thousands of points stays at 60fps.
