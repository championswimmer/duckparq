---
name: railway-deploy
description: >-
  Use when modifying Dockerfile, docker-compose.yml, deploy/compose/,
  deploy/k8s/, deploy/railway/railway.ts (Railway IaC), or deployment/environment
  variable mappings for Railway, Tigris, Cloudflare R2, AWS S3, Kubernetes,
  or Docker Compose stacks.
---

# Deployment & Infrastructure Skill

## Scope

- Container build: `Dockerfile`
- Docker Compose: `docker-compose.yml`, `deploy/compose/`
- Kubernetes (Kustomize): `deploy/k8s/base/`, `deploy/k8s/overlays/`
- Railway.com IaC: `deploy/railway/railway.ts`, `deploy/railway/validate.ts`, `deploy/railway/package.json`

## Guidelines

1. **Multi-Stage Docker Build**:
   - Stage 1 (`oven/bun:1`): builds `web/dist`.
   - Stage 2 (`golang:1.26`): builds `duckparq` binary. (When `duckdb-go` is enabled later, ensure `CGO_ENABLED=1` and `gcc`/`g++` are installed in the builder stage.)
   - Stage 3 (`debian:bookworm-slim`): runtime image with CA certificates, `duckparq` binary (`-healthcheck` flag), and `web/dist` at `/app/web/dist`.
2. **Single-Writer Stateful Invariant**:
   - Embedded DuckDB requires single-writer access to `/app/data/duckparq.duckdb`. Keep `duckparq` at `replicas: 1` across Kubernetes `StatefulSet` and Railway IaC (`numReplicas: 1`).
3. **Provider-Agnostic Docker Compose**:
   - Base `docker-compose.yml` must never require MinIO; keep `minio`/`minio-init` under `profiles: ["local-s3"]` and use `deploy/compose/docker-compose.local-s3.yml` for local dev.
4. **Kubernetes Services**:
   - Keep TCP (`4317`, `4318`, `8126`) and UDP (`8125`) collector ports in separate Services (`otel-collector` and `otel-collector-udp`) for cross-provider compatibility.
5. **Railway.com IaC (`deploy/railway/railway.ts`)**:
   - Use `railway/iac` (`defineRailway`, `project`, `service`, `bucket`, `volume`, `ref`), not deprecated `railway.toml`.
   - Always pass `--file deploy/railway/railway.ts` to `railway config plan|apply` (handled by `make deploy:railway:plan` and `make deploy:railway`).
   - Wire `duckparq-storage` credentials with `ref(storage, ...)` and connect `otel-collector` to `http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080`.
6. **Healthcheck**:
   - Keep `GET /api/v1/health` returning `200 OK` JSON quickly for Docker `HEALTHCHECK`, K8s probes, and Railway healthchecks.

## Verification

```bash
make infra-check
go test ./internal/config/...
```
