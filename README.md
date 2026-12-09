<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/duckparq-logo-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="assets/logo/duckparq-logo-light.svg" />
    <img alt="duckparq" src="assets/logo/duckparq-logo-light.svg" width="340" />
  </picture>
</p>

# duckparq

A small, self-contained observability and analytics tool designed for individual developers and small deployments (2–3 side projects on Railway, Fly, or a single VPS). A lightweight alternative to SigNoz and Datadog without the operational sprawl of ClickHouse, Kafka, or ZooKeeper.

## Architecture

```
  Apps (OTel SDKs / Datadog Agents / DogStatsD)
         │
         ▼
  ┌────────────────────────────────────────────────────────┐
  │ 1. OTel Collector + Datadog Receiver / Sidecar         │
  │    OTLP (4317/4318) · DD APM/Metrics/Logs (8126/8125)  │
  └──────────────────────────┬─────────────────────────────┘
                             │ OTLP / HTTP
                             ▼
  ┌────────────────────────────────────────────────────────┐
  │ 2. duckparq Go Server                                  │
  │    In-Memory Buffer ──flush──▶ Embedded DuckDB (hot)   │
  │                                  │                     │
  │    Query REST API ◀──────────────┼───▶ Parquet Export  │
  └──────────┬───────────────────────┴──────────┬──────────┘
             │                                  │
             ▼                                  ▼
  ┌─────────────────────┐          ┌───────────────────────┐
  │ 5. React + uPlot UI │          │ 3 & 4. Parquet on S3  │
  │    Fast Canvas Charts│         │ Tigris / R2 / S3/MinIO│
  └─────────────────────┘          └───────────────────────┘
```

## Five Core Components

1. **OTel Collector + Datadog Compatibility (`collector/`)**: `otel/opentelemetry-collector-contrib` configured with `otlp` (gRPC/HTTP), `datadog` (8126), and `statsd` (8125) receivers normalizing telemetry to OTLP/HTTP.
2. **Go Server + In-Memory Buffer + DuckDB (`cmd/duckparq/`, `internal/`)**: Accepts OTLP HTTP payloads, buffers records in memory for low-latency writes, and periodically flushes batches into an embedded DuckDB database.
3. **S3-Compatible Object Storage (`internal/storage/s3.go`)**: Environment-driven S3 client supporting **Tigris** (Railway Buckets), **Cloudflare R2**, **AWS S3**, and **MinIO**.
4. **Parquet Lifecycle (`internal/storage/parquet.go`)**: Exports aged DuckDB tables to Hive-partitioned Parquet files (`<prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batch_id>.parquet`) for cheap cold storage and DuckDB `httpfs` querying.
5. **React + uPlot Frontend (`web/`)**: Fast, minimal React + TypeScript + Tailwind + **uPlot** dashboard built for high-density time-series OTel charts.

See [docs/architecture.md](docs/architecture.md) for the full design breakdown.

## Quickstart (Local Development)

### Prerequisites
- Go 1.26+
- Bun 1.3+ (or Node/npm)
- Docker & Docker Compose (optional, for OTel Collector + MinIO)

### Run Locally
```bash
cp .env.example .env

# Run the Go server
make run

# In another terminal, install and start the React UI
make ui-install
make ui-dev
```

Or run via Docker Compose, Kubernetes, or Railway IaC (see [deploy/README.md](deploy/README.md)):
```bash
# Provider-agnostic Docker Compose (uses S3 settings from .env)
make deploy:compose

# Local Docker Compose with MinIO S3 included
make deploy:compose:dev

# Kubernetes (Kustomize)
make deploy:k8s            # external S3 (or K8S_OVERLAY=local-minio)

# Railway.com Infrastructure as Code (deploy/railway/railway.ts)
make deploy:railway:plan && make deploy:railway
```

### Verify
```bash
make check
```

## Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `DUCKPARQ_HTTP_ADDR` | `:8080` | HTTP listen address for ingest, API, and static UI |
| `DUCKPARQ_STATIC_DIR` | `./web/dist` | Directory containing built React assets |
| `DUCKPARQ_DB_PATH` | `./data/duckparq.duckdb` | Local DuckDB file path |
| `DUCKPARQ_FLUSH_INTERVAL` | `5s` | In-memory buffer flush cadence to DuckDB |
| `DUCKPARQ_FLUSH_MAX_BATCH` | `5000` | Max records buffered before immediate flush |
| `DUCKPARQ_PARQUET_FLUSH_INTERVAL` | `5m` | Cadence for exporting DuckDB rows to Parquet/S3 |
| `DUCKPARQ_S3_ENDPOINT` | `""` | S3-compatible endpoint (Tigris, R2, MinIO) |
| `DUCKPARQ_S3_BUCKET` | `""` | Target bucket name |
| `DUCKPARQ_S3_REGION` | `auto` | S3 region |
| `DUCKPARQ_S3_ACCESS_KEY_ID` | `""` | Access key (falls back to `AWS_ACCESS_KEY_ID` / `ACCESS_KEY_ID`) |
| `DUCKPARQ_S3_SECRET_ACCESS_KEY` | `""` | Secret key (falls back to `AWS_SECRET_ACCESS_KEY` / `SECRET_ACCESS_KEY`) |
| `DUCKPARQ_S3_PREFIX` | `telemetry` | Object key prefix |
| `DUCKPARQ_S3_FORCE_PATH_STYLE` | `false` | Enable path-style addressing (MinIO / some S3 clones) |

## Roadmap

- [x] **Phase 0**: Repo setup, docs, agent skills, component skeletons, local/Railway scaffolding
- [ ] **Phase 1**: OTLP protobuf/JSON ingest decoding + in-memory ring buffer -> DuckDB tables
- [ ] **Phase 2**: DuckDB Parquet export + S3/Tigris/R2 uploader + federated hot/cold queries
- [ ] **Phase 3**: Datadog sidecar compatibility extensions & DogStatsD edge cases
- [ ] **Phase 4**: Live React + uPlot dashboards (Overview, Traces waterfall, Metrics explorer, Log tail)

## License

[MIT](LICENSE)
