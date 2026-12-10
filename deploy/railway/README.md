# Railway.com Infrastructure as Code (`deploy/railway/`)

`duckparq` uses Railway's native Infrastructure as Code ([`deploy/railway/railway.ts`](railway.ts)) via the `railway/iac` TypeScript SDK rather than legacy single-service `railway.toml`.

## Provisioned Resources

1. **`duckparq-storage`** (`bucket`): Railway Storage Bucket (Tigris S3-compatible) for Hive-partitioned Parquet files.
2. **`duckparq-data`** (`volume`): 5 GB persistent volume mounted at `/app/data` for embedded DuckDB.
3. **`duckparq`** (`service`): Built from root `Dockerfile`, single replica, `/api/v1/health` healthcheck, custom domain `app.duckparq.com` (port `8080`), wired to `duckparq-storage` via `ref(...)`.
4. **`otel-collector`** (`service`): Built from `collector/Dockerfile`, forwarding OTLP/Datadog/DogStatsD to `duckparq` over Railway private networking.
5. **`duckparq-site`** (`service` / Website): Static landing page built from `site/` via Railpack with Railway edge CDN (`cdn.enabled = true`) and custom domain `duckparq.com`, initially created via `railway up --website`.

## Usage

```bash
# Authenticate and link (or create) a Railway project
railway login
railway init

# Preview infrastructure diff
make deploy:railway:plan
# or: railway config plan --file deploy/railway/railway.ts

# Provision / update services, volume, and bucket
make deploy:railway
# or: railway config apply --file deploy/railway/railway.ts

# Deploy or update the static landing page directly as a Railway Website
make deploy:site
# or: railway up ./site --path-as-root --website --service duckparq-site --environment production
```

## Connecting Other Railway Services in the Same Project

Point your side-project apps at the collector over Railway's private network:

```env
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
DD_TRACE_AGENT_URL=http://otel-collector.railway.internal:8126
```

## Local Validation

```bash
cd deploy/railway && bun install && bun run check
```
