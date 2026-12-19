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

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/architecture/duckparq-architecture-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="assets/architecture/duckparq-architecture-light.png" />
    <img alt="OTLP and Datadog telemetry flows through the Go buffer into DuckLake. The web dashboard and MCP clients query the same tables through REST." src="assets/architecture/duckparq-architecture-light.png" width="100%" />
  </picture>
</p>

### How data flows

1. **Ingest.** Send OTLP or Datadog HTTP directly to the Go server, or use the optional [OTel Collector](collector/) for OTLP, Datadog traces and metrics, and DogStatsD. Both paths require an ingest key (`dpq_`) at the server.
2. **Buffer and commit.** The server queues records in memory. By default it flushes every minute or at 5,000 records, committing spans, metrics and logs in one DuckLake transaction.
3. **Store.** DuckDB uses a local DuckLake catalog to find daily Parquet partitions on disk or in S3-compatible storage without bucket listings. Daily maintenance enforces retention, compacts files and backs up the catalog when S3 is enabled.
4. **Query.** The React + uPlot dashboard uses a browser session. [MCP clients](docs/mcp.md) use a read-only agent key (`dpqa_`). Both query committed telemetry through the same REST API.

A separate local SQLite file holds users, sessions, API key hashes, service tags, dashboards and widgets. Back it up separately from the DuckLake catalog.

See [docs/architecture.md](docs/architecture.md) for the full design breakdown.
The query contracts are documented in [docs/trace-api.md](docs/trace-api.md)
and [docs/log-api.md](docs/log-api.md).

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

Or deploy with one click on Railway, or via Fly.io, Docker Compose, Kubernetes, or Railway IaC (see [deploy/README.md](deploy/README.md)):

[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/duckparq?utm_medium=integration&utm_source=button&utm_campaign=duckparq)

```bash
# Fly.io (1-command launch from GitHub)
fly launch --from https://github.com/championswimmer/duckparq --copy-config --ha=false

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
make test:e2e
```

### Verify a hosted trace end to end

The **Config → Connect → Ingestion** page's **Quick Verification (curl)** card exports a failed child and
its root separately. The expected trace ID is
`0102030405060708090a0b0c0d0e0f10`; open **Traces**, filter by service
`curl-smoke-child`, and select that ID. The first query can appear after the
configured flush interval (one minute by default; **Config → Settings**), plus the
collector's batch window when traffic is sent through the collector.

For a deployed workspace, the same check can be run with a fresh, unique trace
without putting credentials in the command history:

```bash
export DUCKPARQ_URL=https://app.duckparq.com
read -rsp "Admin password: " DUCKPARQ_ADMIN_PASSWORD && echo
export DUCKPARQ_ADMIN_PASSWORD
scripts/smoke-hosted-trace.sh   # mints a short-lived named ingest key, then revokes it
unset DUCKPARQ_ADMIN_PASSWORD
```

The script prints the fresh trace ID, both service names, and an exact
authenticated app link after verifying two spans, the parent relationship,
the failed child, its exception event, and 250 ms elapsed time.

## Authentication & First-Time Onboarding

`duckparq` uses a single-admin authentication model tailored for individual developers and small self-hosted deployments. Under the hood, the embedded auth database uses a `users` + `sessions` schema so multi-user support can be added in the future without breaking migrations.

There are two ways to initialize the admin password:

### 1. Trust on First Use (Recommended)
Leave `DUCKPARQ_ADMIN_PASSWORD` unset. On your first visit to the web UI, you will be prompted to set your admin password directly. That password is immediately salted and hashed with **Argon2id** and stored in the embedded auth database (`duckparq_auth.db`), ensuring no plaintext secret ever sits in environment variables, `.env` files, or deployment configs.

### 2. Environment Variable (`DUCKPARQ_ADMIN_PASSWORD`)
For headless or automated deployments, you can optionally pre-configure the initial admin password by setting `DUCKPARQ_ADMIN_PASSWORD`.

> **Security Warning:** Pre-configuring `DUCKPARQ_ADMIN_PASSWORD` is **insecure compared to Trust on First Use**. Anyone with access to the host environment, container configuration, CI/CD logs, or cloud platform dashboard (e.g., Railway, Kubernetes Secrets, Docker inspect) can read the plaintext password from the environment variable. If you must bootstrap via `DUCKPARQ_ADMIN_PASSWORD`, prefer Trust on First Use instead or unset `DUCKPARQ_ADMIN_PASSWORD` after initial startup once the salted Argon2id hash has been persisted to `duckparq_auth.db`.

## AI Agent Access (MCP)

`duckparq` exposes a **read-only MCP server** so Claude Code, Codex, agy or any MCP client can query your own instance (services, metrics, logs, traces) from a local agent. Create a revocable read-only *agent key* under **Config → Connect → MCP**, then:

```bash
claude mcp add --transport http duckparq https://your-duckparq.example.com/mcp \
  --header "Authorization: Bearer $DUCKPARQ_AGENT_KEY"
```

See [docs/mcp.md](docs/mcp.md) for Codex and agy setup, the stdio proxy (`duckparq-mcp`), key rotation, the tool list and the security model.

## Runtime Settings

Tuning that an admin may want to change while the server runs lives in the
metadata database, not in env vars. Edit it under **Config → Settings** (or
`GET`/`PUT /api/v1/settings` with an admin session); changes apply immediately
without a restart.

| Setting | Default | Description |
| :--- | :--- | :--- |
| `flush_interval` | `1m` | In-memory buffer flush cadence to DuckLake |
| `flush_max_batch` | `5000` | Records buffered before an immediate flush |
| `buffer_max_records` | `100000` | Buffer capacity; ingest beyond it gets HTTP 429 |
| `retention` | `720h` (`30d`) | Retention window for daily DuckLake maintenance (`0` disables pruning) |
| `compaction_interval` | `1h` | UTC-aligned merge-only compaction cadence (`0` disables; longer intervals lower write amplification but leave more small files for queries to read) |
| `compaction_min_files` | `8` | Minimum small files in a table before a compaction pass runs |
| `compaction_max_file_size` | `67108864` (64 MiB) | Files smaller than this (bytes) are merged; larger files are left alone |
| `compaction_max_files` | `64` | Maximum candidate files merged per table in one pass |
| `session_ttl` | `168h` (`7d`) | Admin session lifetime (applies to new logins) |
| `dashboard_refresh_interval` | `1m` | Dashboard auto-refresh in the web UI (`0` disables) |
| `logs_follow_interval` | `5s` | Logs explorer live-tail polling interval |

Upgrading from an older version: the former `DUCKPARQ_FLUSH_INTERVAL`,
`DUCKPARQ_FLUSH_MAX_BATCH`, `DUCKPARQ_BUFFER_MAX_RECORDS`, `DUCKPARQ_RETENTION`,
`DUCKPARQ_COMPACTION_*` and `DUCKPARQ_SESSION_TTL` variables are read once to
seed a fresh database, then ignored (the server logs a warning if one still
differs from the stored value). You can remove them.

## Environment Variables

Env vars hold infrastructure configuration only: addresses, paths, storage
credentials and CORS.

| Variable | Default | Description |
| :--- | :--- | :--- |
| `DUCKPARQ_HTTP_ADDR` | `:8080` | HTTP listen address for ingest, API, and static UI |
| `DUCKPARQ_STATIC_DIR` | `./web/dist` | Directory containing built React assets |
| `DUCKPARQ_DB_PATH` | `./data/duckparq.duckdb` | Local data directory anchor used to derive default DuckLake catalog/data paths |
| `DUCKPARQ_DUCKLAKE_CATALOG_PATH` | `<dir(DUCKPARQ_DB_PATH)>/catalog.ducklake` | Embedded DuckLake metadata catalog path (`:memory:` when `DUCKPARQ_DB_PATH=:memory:`) |
| `DUCKPARQ_DUCKLAKE_DATA_PATH` | `<dir(catalogPath)>/ducklake_data` | Local Parquet data directory when S3 is unconfigured (S3 uses `s3://<bucket>/<prefix>/`) |
| `DUCKPARQ_DUCKDB_EXTENSION_DIR` | `""` (`/app/extensions` in Docker) | Pre-installed DuckDB `httpfs` + `ducklake` extension directory |
| `DUCKPARQ_DUCKDB_READ_CONCURRENCY` | `2` | Maximum concurrent DuckLake reads (bounded to 8); writers remain serialized and exclusive with reads |
| `DUCKPARQ_AUTH_DB_PATH` | `<dir(DUCKPARQ_DB_PATH)>/duckparq_auth.db` | Embedded SQLite path for salted password hashes and sessions |
| `DUCKPARQ_ADMIN_PASSWORD` | `""` | Optional initial admin password (insecure plaintext env var; leave unset for recommended Trust-on-First-Use UI setup) |
| `DUCKPARQ_S3_ENDPOINT` | `""` | S3-compatible endpoint (falls back to `AWS_ENDPOINT_URL_S3` / `AWS_ENDPOINT_URL` / `ENDPOINT`) |
| `DUCKPARQ_S3_BUCKET` | `""` | Target bucket name (falls back to `AWS_S3_BUCKET` / `BUCKET_NAME` / `BUCKET`) |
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
- [ ] **Phase 4**: Live React + uPlot dashboards (Overview, Traces waterfall, Metrics explorer, searchable Logs explorer)

## License

[MIT](LICENSE)
