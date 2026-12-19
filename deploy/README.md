# Deploying duckparq

`duckparq` ships four provider-agnostic deployment options:

| Target | Location | Best For | Object Storage |
| :--- | :--- | :--- | :--- |
| **Docker Compose** | [`docker-compose.yml`](../docker-compose.yml), [`deploy/compose/`](compose/README.md) | Any VPS, VM, Coolify, Dokploy, local dev | Any S3-compatible bucket via `.env` (or `local-s3` MinIO profile) |
| **Fly.io** | [`fly.toml`](../fly.toml) | 1-command cloud deploy via `fly launch --from https://github.com/championswimmer/duckparq --copy-config --ha=false` | Native Fly Tigris (`fly storage create`) or external R2/S3 |
| **Kubernetes (Kustomize)** | [`deploy/k8s/`](k8s/README.md) | k3s, EKS, GKE, AKS, homelab clusters | External S3 overlay (`external-s3`) or in-cluster MinIO (`local-minio`) |
| **Railway.com (IaC)** | [`deploy/railway/railway.ts`](railway/railway.ts) | Zero-ops cloud deploy via `make deploy:railway` | Native Railway Storage Bucket (Tigris) or external R2/S3 |

## Key Invariant Across All Targets

Embedded DuckDB allows a single writer at a time on its local `.duckdb` file. Always run the `duckparq` server at **1 replica** with a persistent volume/PVC mounted at `/app/data`.
