# Deploy and Host duckparq on Railway

**duckparq** is a lightweight, self-contained observability platform (traces, metrics, logs) backed by embedded DuckDB, a local DuckLake catalog, daily partitioned Parquet files on S3-compatible storage, and a React + uPlot web dashboard — without ClickHouse, Kafka, or ZooKeeper.

## About Hosting duckparq

Hosting duckparq on Railway runs a single-replica Go server (`duckparq`) paired with an internal OpenTelemetry & Datadog collector (`otel-collector`), a persistent volume (`duckparq-data`), and a Railway Storage Bucket (`duckparq-storage`).

Ingest handlers buffer spans, metrics, and logs in memory and flush them on batch intervals into daily partitioned Parquet files stored in `duckparq-storage`, indexed locally in the DuckLake metadata catalog (`catalog.ducklake`) on `/app/data` so queries prune via metadata with zero bucket `LIST` calls.

## Why Deploy duckparq on Railway?

- **Zero cluster ops:** Embedded DuckDB + DuckLake replaces ClickHouse, Kafka, and ZooKeeper with a single container and volume.
- **Automatic S3 wiring:** `duckparq-storage` (Tigris S3-compatible) is pre-wired via `${{duckparq-storage.*}}` reference variables for cold Parquet storage and catalog backups.
- **Private collector ingress:** Other services in the same Railway project send OTLP (`4317`/`4318`), Datadog APM (`8126`), and DogStatsD (`8125/udp`) to `otel-collector.railway.internal` with zero public egress.
- **Secure-by-default auth:** Admin login uses Trust on First Use (Argon2id hashed in SQLite, no plaintext env password), and ingest uses revocable named `dpq_...` keys.

## Common Use Cases

- Lightweight APM, logs, and metrics for 2–3 side projects or indie SaaS apps on Railway.
- Drop-in OpenTelemetry (`OTLP/HTTP`, `OTLP/gRPC`) and Datadog (`DD_TRACE_AGENT_URL`, `DD_DOGSTATSD_URL`) telemetry consolidation.
- Cost-effective 30-day (`720h`) telemetry retention on Parquet + S3 object storage.
- Read-only MCP observability queries (`https://your-duckparq.up.railway.app/mcp`) for AI coding agents using scoped `dpqa_...` agent keys.

## Dependencies for duckparq Hosting

### Deployment Dependencies

| Resource | Kind | Details |
| :--- | :--- | :--- |
| **`duckparq`** | Service | Go server + embedded DuckDB/DuckLake + React/uPlot web UI (1 replica, port `8080`, healthcheck `/api/v1/health`, auto-generated `*.up.railway.app` HTTPS domain) |
| **`otel-collector`** | Service | Private internal OpenTelemetry Collector + Datadog APM (`8126`) + DogStatsD (`8125/udp`) + OTLP gRPC (`4317`) & HTTP (`4318`) ingress forwarding to `http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080` |
| **`duckparq-storage`** | Bucket | Railway Storage Bucket (Tigris S3-compatible) wired via `${{duckparq-storage.*}}` references for cold Parquet storage and catalog backups |
| **`duckparq-data`** | Volume | Persistent volume mounted at `/app/data` for `catalog.ducklake` and `duckparq_auth.db` |

## First-Time Setup

duckparq enforces ingest authentication by default using named, revocable keys stored in `duckparq_auth.db`.

1. **Set your admin password:** Open your generated `duckparq` `*.up.railway.app` HTTPS URL and set your admin password on first visit (Trust on First Use).
2. **Create an ingest key:** Open **Config → Connect → Ingestion** and create a named ingest key called `otel-collector` (`dpq_...`).
3. **Wire the collector:** Set `DUCKPARQ_INGEST_TOKEN` to that `dpq_...` key on the **`otel-collector` service** (never on `duckparq`) and redeploy `otel-collector`.

## Connecting Apps & AI Agents

### Same-Project Railway Services (Private Network)

Send telemetry from other services in the same Railway project to `otel-collector.railway.internal` with zero public egress:

```env
# OpenTelemetry SDKs (OTLP/HTTP)
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf

# Or OTLP/gRPC
# OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4317
# OTEL_EXPORTER_OTLP_PROTOCOL=grpc

# Datadog APM & DogStatsD
DD_TRACE_AGENT_URL=http://otel-collector.railway.internal:8126
DD_DOGSTATSD_URL=udp://otel-collector.railway.internal:8125
```

### External Workloads (Public HTTPS)

Create a separate named ingest key per application in **Config → Connect → Ingestion** and send OTLP/HTTP or Datadog HTTP traffic directly to `https://your-duckparq.up.railway.app`:

```env
OTEL_EXPORTER_OTLP_ENDPOINT=https://your-duckparq.up.railway.app
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer YOUR_DPQ_INGEST_TOKEN
```

### Read-Only MCP Access for AI Agents

Create a read-only agent key (`dpqa_...`) under **Config → Connect → MCP** to connect Claude Code, Codex, or other MCP clients to `https://your-duckparq.up.railway.app/mcp`.

## Documentation & Source

- **Railway Deployment Guide:** https://duckparq.com/install/railway/
- **GitHub Repository:** https://github.com/championswimmer/duckparq
