# AGENTS.md — duckparq

## Project Overview

`duckparq` is a lightweight, self-contained observability tool (OTel + Datadog replacement for 2–3 side projects on Railway).

Pipeline: `OTel Collector (+ DD compat) -> Go Server (In-Memory Buffer -> DuckLake Catalog + Parquet on S3/Tigris/R2 or local disk) -> React + uPlot UI`.

## Repository Layout

- `cmd/duckparq/` — Go entrypoint (`main.go`, including `-install-extensions`)
- `internal/config/` — Env-based configuration (server, buffer, DuckLake, S3/Tigris/R2)
- `internal/ingest/` — OTLP & Datadog HTTP handlers, domain models, in-memory flush buffer
- `internal/storage/` — Storage `Engine` interface (`engine.go`), DuckLake lakehouse engine (`ducklake.go`), S3 object store (`s3.go`)
- `internal/query/` — REST API handlers (`/api/v1/*`)
- `internal/mcp/` — Read-only MCP server (official Go SDK): tools, result envelope, REST `Backend`s. Must not import `storage`/`query`/`ingest`/duckdb; it talks to the REST API only
- `cmd/duckparq-mcp/` — stdio MCP proxy binary (`DUCKPARQ_URL`, `DUCKPARQ_AGENT_KEY`), CGO-free
- `internal/settings/` — Admin-tunable runtime settings in the SQLite metadata DB (`app_settings`), seeded with defaults, `GET`/`PUT /api/v1/settings`
- `internal/server/` — HTTP mux, CORS, static SPA serving
- `collector/` — OpenTelemetry Collector Contrib config (OTLP + Datadog + DogStatsD) & Dockerfile
- `web/` — React + TypeScript + Vite + Tailwind CSS v4 + uPlot frontend
- `deploy/` — Deployment configs for Docker Compose (`deploy/compose/`), Kubernetes Kustomize (`deploy/k8s/`), and Railway.com IaC (`deploy/railway/railway.ts`)
- `docs/` — Architecture notes and API/MCP docs (`mcp.md`, `metrics-api.md`, `log-api.md`, `trace-api.md`)
- `assets/` — Brand logos (SVG + PNG) and visual identity guidelines
- `.agents/skills/` — Task-specific agent runbooks

## Key Invariants

1. **Zero external DB servers**: All query/storage state lives in an embedded DuckLake metadata catalog (`catalog.ducklake`) + Parquet files on S3-compatible storage (Tigris, R2, S3, MinIO) or local disk.
2. **Keep the hot path non-blocking**: Ingest handlers write to the in-memory buffer; DuckLake flushes happen on batch intervals (`flush_interval` runtime setting, default `1m`).
8. **Runtime settings live in the DB, not env**: admin-tunable values (flush/buffer, retention, compaction, session TTL, UI refresh) are rows in `app_settings` managed by `internal/settings` and the **Config → Settings** page; they apply live via `Store.Subscribe`. Env vars are for infrastructure only (addresses, paths, S3, CORS). Do not add new tuning env vars.
3. **DuckLake zero-LIST layout**: `ATTACH` with `DATA_INLINING_ROW_LIMIT 0` and `(year(ts), month(ts), day(ts))` partitioning so queries prune via local catalog metadata with zero S3 `LIST` calls.
4. **S3 provider neutrality**: Support `DUCKPARQ_S3_*` first, falling back to `AWS_*` and Railway Bucket env vars (`ENDPOINT`, `BUCKET`, `ACCESS_KEY_ID`, `SECRET_ACCESS_KEY`, `REGION`).
5. **High-performance charts**: Use `uplot` for time-series charts in `web/`; pass columnar arrays (`[unixSeconds, ...values]`) and always clean up `uPlot` instances on unmount.

7. **No env-based API keys**: Ingest (`dpq_`) and agent (`dpqa_`) keys live only in the auth DB as named rows with creation/revocation times. The server reads no key env vars (`DUCKPARQ_INGEST_TOKEN` etc. are only the *collector's* outbound credential). Tests seed known tokens with `internal/auth/authtest`, never via production code.

6. **Read-only agent access**: Agent keys (`dpqa_`) authenticate only `GET` query routes and `POST /api/v1/query` (`RequireReadAuth`); ingest keys never read and agent keys never ingest. `/mcp` is bearer-only and re-enters the REST API with the caller's credential, so permissions are enforced at the API boundary.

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

Always load the `worktrees` skill first for every repository task. Its worktree
workflow is mandatory, not an optional or domain-specific skill. After that,
activate any relevant skill before making deep changes in its area:
- `worktrees`: Mandatory Clove → Worktrunk → Git worktree workflow for every task
- `otel-datadog-ingest`: Collector config, Datadog/StatsD compatibility, and `internal/ingest/`
- `duckdb-parquet-storage`: In-memory flush, DuckDB schema, Parquet export, and S3/Tigris/R2 integration
- `frontend-charts`: `web/` React + Tailwind + uPlot components and Vite API proxy
- `design-guidelines`: Brand visual identity, dark/light 3-color palette tokens, typography, and UI/uPlot guidelines for `site/` and `web/`
- `railway-deploy`: Multi-stage `Dockerfile`, `deploy/railway/railway.ts` IaC, `docker-compose.yml`, `deploy/k8s/`, and S3/Tigris/R2 env wiring
