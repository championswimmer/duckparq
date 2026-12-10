# AGENTS.md — duckparq

## Project Overview

`duckparq` is a lightweight, self-contained observability tool (OTel + Datadog replacement for 2–3 side projects on Railway).

Pipeline: `OTel Collector (+ DD compat) -> Go Server (In-Memory Buffer -> DuckDB) -> Parquet on S3/Tigris/R2 -> React + uPlot UI`.

## Repository Layout

- `cmd/duckparq/` — Go entrypoint (`main.go`)
- `internal/config/` — Env-based configuration (server, buffer, DuckDB, S3/Tigris/R2)
- `internal/ingest/` — OTLP HTTP handlers, domain models, in-memory flush buffer
- `internal/storage/` — DuckDB engine interface, Parquet Hive partitioning, S3 object store interface
- `internal/query/` — REST API handlers (`/api/v1/*`)
- `internal/server/` — HTTP mux, CORS, static SPA serving
- `collector/` — OpenTelemetry Collector Contrib config (OTLP + Datadog + DogStatsD) & Dockerfile
- `web/` — React + TypeScript + Vite + Tailwind CSS v4 + uPlot frontend
- `deploy/` — Deployment configs for Docker Compose (`deploy/compose/`), Kubernetes Kustomize (`deploy/k8s/`), and Railway.com IaC (`deploy/railway/railway.ts`)
- `docs/` — Architecture notes
- `assets/` — Brand logos (SVG + PNG) and visual identity guidelines
- `.agents/skills/` — Task-specific agent runbooks

## Key Invariants

1. **Zero external DB servers**: All query/storage state lives in embedded DuckDB + Parquet files on S3-compatible storage (Tigris, R2, S3, MinIO).
2. **Keep the hot path non-blocking**: Ingest handlers write to the in-memory buffer; DuckDB writes happen on batch flushes.
3. **Hive-partitioned Parquet keys**: Always use `<prefix>/<signal>/dt=YYYY-MM-DD/hr=HH/<batch_id>.parquet` so DuckDB partition pruning works automatically.
4. **S3 provider neutrality**: Support `DUCKPARQ_S3_*` first, falling back to `AWS_*` and Railway Bucket env vars (`ENDPOINT`, `BUCKET`, `ACCESS_KEY_ID`, `SECRET_ACCESS_KEY`, `REGION`).
5. **High-performance charts**: Use `uplot` for time-series charts in `web/`; pass columnar arrays (`[unixSeconds, ...values]`) and always clean up `uPlot` instances on unmount.

## Common Commands

```bash
make test        # go vet ./... && go test -v ./...
make build       # go build -o bin/duckparq ./cmd/duckparq
make ui-install  # cd web && bun install
make ui-dev      # cd web && bun run dev
make ui-build    # cd web && bun run typecheck && bun run build
make check       # run all Go + frontend checks
```

## Project Skills (`.agents/skills/`)

Activate the relevant skill before making deep changes in its area:
- `otel-datadog-ingest`: Collector config, Datadog/StatsD compatibility, and `internal/ingest/`
- `duckdb-parquet-storage`: In-memory flush, DuckDB schema, Parquet export, and S3/Tigris/R2 integration
- `frontend-charts`: `web/` React + Tailwind + uPlot components and Vite API proxy
- `design-guidelines`: Brand visual identity, dark/light 3-color palette tokens, typography, and UI/uPlot guidelines for `site/` and `web/`
- `railway-deploy`: Multi-stage `Dockerfile`, `deploy/railway/railway.ts` IaC, `docker-compose.yml`, `deploy/k8s/`, and S3/Tigris/R2 env wiring
