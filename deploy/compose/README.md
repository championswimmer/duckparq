# Provider-Agnostic Docker Compose Deployment

`docker-compose.yml` has zero hardcoded cloud storage dependencies. Configure your S3-compatible bucket in `.env` and run:

```bash
cp .env.example .env
# Edit .env with your S3/Tigris/R2/B2 credentials
make deploy:compose
```

For remote/VPS deployments where telemetry comes from external hosts, set:
```env
DUCKPARQ_BIND_ADDR=0.0.0.0
```

## Local Development with MinIO (`local-s3` profile)

To run a self-contained stack with local MinIO instead of an external bucket:

```bash
docker compose --profile local-s3 -f docker-compose.yml -f deploy/compose/docker-compose.local-s3.yml up --build -d
# or: make deploy:compose:dev
```

MinIO Console will be available at `http://127.0.0.1:9001` (`minioadmin` / `minioadmin`).

---

## S3 Provider `.env` Presets

### Tigris (Global S3 / Railway Buckets)
```env
DUCKPARQ_S3_ENDPOINT=https://t3.storageapi.dev
DUCKPARQ_S3_BUCKET=my-duckparq-bucket
DUCKPARQ_S3_REGION=auto
DUCKPARQ_S3_ACCESS_KEY_ID=tid_...
DUCKPARQ_S3_SECRET_ACCESS_KEY=tsec_...
DUCKPARQ_S3_FORCE_PATH_STYLE=false
```

### Cloudflare R2
```env
DUCKPARQ_S3_ENDPOINT=https://<ACCOUNT_ID>.r2.cloudflarestorage.com
DUCKPARQ_S3_BUCKET=my-duckparq-bucket
DUCKPARQ_S3_REGION=auto
DUCKPARQ_S3_ACCESS_KEY_ID=...
DUCKPARQ_S3_SECRET_ACCESS_KEY=...
DUCKPARQ_S3_FORCE_PATH_STYLE=false
```

### AWS S3
```env
# Leave endpoint empty to use AWS default regional endpoint
DUCKPARQ_S3_ENDPOINT=
DUCKPARQ_S3_BUCKET=my-duckparq-bucket
DUCKPARQ_S3_REGION=us-east-1
DUCKPARQ_S3_ACCESS_KEY_ID=...
DUCKPARQ_S3_SECRET_ACCESS_KEY=...
DUCKPARQ_S3_FORCE_PATH_STYLE=false
```

### Backblaze B2 / DigitalOcean Spaces / Garage / Ceph
```env
DUCKPARQ_S3_ENDPOINT=https://s3.us-west-004.backblazeb2.com
DUCKPARQ_S3_BUCKET=my-duckparq-bucket
DUCKPARQ_S3_REGION=us-west-004
DUCKPARQ_S3_ACCESS_KEY_ID=...
DUCKPARQ_S3_SECRET_ACCESS_KEY=...
DUCKPARQ_S3_FORCE_PATH_STYLE=true
```
