---
name: railway-deploy
description: >-
  Use when modifying Dockerfile, docker-compose.yml, railway.toml, or
  deployment/environment variable mappings for Railway, Tigris, Cloudflare R2,
  or local Docker Compose stacks.
---

# Railway & Container Deployment Skill

## Scope

- `Dockerfile`, `railway.toml`, `docker-compose.yml`, `.env.example`

## Guidelines

1. **Multi-Stage Docker Build**:
   - Stage 1 (`oven/bun:1`): builds `web/dist`.
   - Stage 2 (`golang:1.26`): builds `duckparq` binary. (When `duckdb-go` is enabled later, ensure `CGO_ENABLED=1` and `gcc`/`g++` are installed in the builder stage.)
   - Stage 3 (`debian:bookworm-slim`): runtime image with CA certificates, `duckparq` binary, and `web/dist` at `/app/web/dist`.
2. **Railway & Tigris Env Mapping**:
   - Railway Storage Buckets (Tigris) inject `BUCKET`, `ENDPOINT`, `ACCESS_KEY_ID`, `SECRET_ACCESS_KEY`, and `REGION`.
   - `internal/config/config.go` checks `DUCKPARQ_S3_*` first, then `AWS_*`, then Railway's bare bucket vars so zero manual glue is required on Railway.
3. **Healthcheck**:
   - Keep `GET /api/v1/health` returning `200 OK` JSON quickly for Railway's `healthcheckPath`.

## Verification

- Verify `docker compose config` (if Docker is running) and `go test ./internal/config/...`.
