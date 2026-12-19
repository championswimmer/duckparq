# Railway.com Infrastructure as Code (`deploy/railway/`)

`duckparq` is available as an official one-click Railway template and also ships Railway's native Infrastructure as Code ([`deploy/railway/railway.ts`](railway.ts)) via the `railway/iac` TypeScript SDK rather than legacy single-service `railway.toml`.

## One-Click Deploy

[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/duckparq?utm_medium=integration&utm_source=button&utm_campaign=duckparq)

Deploying the template provisions `duckparq-storage`, `duckparq-data`, `duckparq` (with an auto-generated `*.up.railway.app` HTTPS domain), and `otel-collector`, then only requires setting your admin password on first visit and pasting a named ingest key into `otel-collector` (see [Secure-by-Default Ingest Auth](#secure-by-default-ingest-auth)).

## Files

- [`template.ts`](template.ts) — Parameterized `buildDuckparqProject` builder.
- [`railway.ts`](railway.ts) — Turnkey generic Railway template (no personal custom domains or landing page service).
- [`TEMPLATE_README.md`](TEMPLATE_README.md) — Railway Marketplace template overview markdown.
- [`production.ts`](production.ts) — Personal production overrides (`app.duckparq.com`, `duckparq-site` on `duckparq.com`, standalone local-disk `demo.duckparq.com` with hourly reseed, `us-east4-eqdc4a` volume region, co-located with the `iad` bucket).
- [`validate.ts`](validate.ts) — Offline graph validation for both `railway.ts` and `production.ts`.

## Provisioned Resources (Generic Template)

1. **`duckparq-storage`** (`bucket`): Railway Storage Bucket (Tigris S3-compatible) for DuckLake Parquet data files and catalog backup.
2. **`duckparq-data`** (`volume`): 5 GB persistent volume mounted at `/app/data` for the embedded DuckLake metadata catalog (`catalog.ducklake`) and auth DB.
3. **`duckparq`** (`service`): Built from root `Dockerfile`, single replica (`numReplicas: 1`), `/api/v1/health` healthcheck on port `8080`, wired to `duckparq-storage` via `ref(...)`.
4. **`otel-collector`** (`service`): Private internal service built from `collector/Dockerfile`, healthcheck `/` on port `13133`, forwarding OTLP/Datadog/DogStatsD to `http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080`.

### Secure-by-Default Ingest Auth

duckparq always enforces ingest authentication (there is no open mode and no `DUCKPARQ_INGEST_AUTH_REQUIRED` switch), and every key is a **named, revocable key stored in the auth DB**: there are no env-based server keys. A fresh deploy therefore rejects all ingest until you:

1. Open the duckparq URL and set the admin password (first visit).
2. Create an ingest key named `otel-collector` in the **Connect** tab (or `POST /api/v1/auth/ingest-keys`).
3. Paste it into the `otel-collector` service's `DUCKPARQ_INGEST_TOKEN` variable and redeploy that service.

Create one named key per app or collector, and revoke any of them individually in the UI.

## Usage

```bash
# Authenticate and link (or create) a Railway project
railway login
railway init

# Preview infrastructure diff (generic template)
make deploy:railway:plan
# or: railway config plan --file deploy/railway/railway.ts

# Provision / update services, volume, and bucket
make deploy:railway
# or: railway config apply --file deploy/railway/railway.ts

# Generate a public *.up.railway.app domain for the duckparq service (port 8080)
railway domain --service duckparq
```

For personal production with custom domains and `duckparq-site`:

```bash
railway config plan --file deploy/railway/production.ts
railway config apply --file deploy/railway/production.ts
make deploy:site
```

To sync Marketplace metadata for the published `duckparq` template:

```bash
railway templates update duckparq \
  --category Observability \
  --description "OTel & Datadog observability backed by DuckDB, DuckLake & Parquet on S3" \
  --image "https://duckparq.com/duckparq-icon.svg" \
  --readme-file deploy/railway/TEMPLATE_README.md
```

## Connecting Apps & Telemetry Sources

### 1. Apps in the Same Railway Project (Private Network)

Point services in the same Railway project at `otel-collector` over Railway's private network (no public internet hop required):

```env
# OpenTelemetry SDKs (OTLP/HTTP or OTLP/gRPC)
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
# Or for OTLP gRPC:
# OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4317
# OTEL_EXPORTER_OTLP_PROTOCOL=grpc

# Datadog APM / Metrics / DogStatsD
DD_TRACE_AGENT_URL=http://otel-collector.railway.internal:8126
DD_DOGSTATSD_URL=udp://otel-collector.railway.internal:8125
```

### 2. External Webapps & Servers (Public HTTPS)

External workloads send telemetry directly over HTTPS to your `duckparq` public URL (`https://<duckparq-domain>`).

1. Sign in to the `duckparq` web UI and open the **Connect** tab.
2. Create a named ingest API key (`dpq_...`) for your app.
3. Copy the pre-filled **OTLP/HTTP**, **External OTel Collector**, or **Datadog HTTP** snippet (authenticates with `Authorization: Bearer <token>`, `X-API-Key: <token>`, or `DD-API-KEY: <token>`).

```env
OTEL_EXPORTER_OTLP_ENDPOINT=https://<duckparq-domain>
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer <dpq_ingest_token>
```

### 3. External OTLP gRPC (Optional Collector TCP Proxy)

If external services require **OTLP gRPC** (`4317`) instead of OTLP/HTTP (`4318`):

1. Enable a Railway **TCP Proxy** on `otel-collector` targeting port `4317` (via Railway dashboard networking or `tcpProxies: { "4317": {} }`).
2. Configure `OTEL_COLLECTOR_BEARER_TOKEN` (see `collector/README.md`) so public collector ingress requires bearer authentication.
3. Point external OTLP gRPC clients at the Railway TCP proxy host and port with `Authorization: Bearer <OTEL_COLLECTOR_BEARER_TOKEN>`.

## Local Validation

```bash
cd deploy/railway && bun install && bun run check
```
