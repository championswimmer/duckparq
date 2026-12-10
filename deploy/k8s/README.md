# Kubernetes Deployment (Kustomize)

`deploy/k8s/` deploys `duckparq` (as a `StatefulSet` with `replicas: 1` and a persistent PVC for DuckDB) alongside `otel-collector` (`Deployment` + TCP/UDP `Service`s).

## Option A: External S3 (Tigris, Cloudflare R2, AWS S3, Backblaze B2)

1. Edit `deploy/k8s/overlays/external-s3/patch-config.yaml` with your bucket endpoint, name, and region.
2. Create your S3 credentials secret in the `duckparq` namespace:
   ```bash
   kubectl create namespace duckparq --dry-run=client -o yaml | kubectl apply -f -
   kubectl -n duckparq create secret generic duckparq-s3-credentials \
     --from-literal=DUCKPARQ_S3_ACCESS_KEY_ID='...' \
     --from-literal=DUCKPARQ_S3_SECRET_ACCESS_KEY='...' \
     --from-literal=DUCKPARQ_INGEST_TOKEN="$(openssl rand -hex 32)"
   ```
   Ingest authentication is always enforced. `DUCKPARQ_INGEST_TOKEN` is used by both `duckparq` and `otel-collector`; without it (and without a key created in the web UI) all ingest requests get 401.
3. Apply the overlay:
   ```bash
   make deploy:k8s
   # or: kubectl apply -k deploy/k8s/overlays/external-s3
   ```

## Option B: Self-Contained Local MinIO (k3s, kind, minikube, homelab)

```bash
make deploy:k8s:local
# or: make deploy:k8s K8S_OVERLAY=local-minio
```

## Pointing In-Cluster Apps at duckparq

- **OTLP gRPC**: `otel-collector.duckparq.svc.cluster.local:4317`
- **OTLP HTTP**: `http://otel-collector.duckparq.svc.cluster.local:4318`
- **Datadog APM / Metrics / Logs**: `http://otel-collector.duckparq.svc.cluster.local:8126`
- **DogStatsD (UDP)**: `otel-collector-udp.duckparq.svc.cluster.local:8125`

## Access UI Locally

```bash
kubectl -n duckparq port-forward svc/duckparq 8080:8080
```
