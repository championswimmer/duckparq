import {
  bucket,
  defineRailway,
  github,
  preserve,
  project,
  ref,
  service,
  volume,
} from "railway/iac";

const REPO = "championswimmer/duckparq";

export default defineRailway((ctx) => {
  // 1. Railway Storage Bucket (Tigris S3-compatible) for Parquet cold tier.
  //    To use Cloudflare R2 or AWS S3 instead, remove `storage` and override
  //    DUCKPARQ_S3_* variables on the `duckparq` service.
  const storage = bucket("duckparq-storage", {
    region: "iad",
  });

  // 2. Persistent block volume for hot embedded DuckDB storage.
  //    Single-replica stateful mount prevents concurrent DuckDB writer conflicts.
  const dataVolume = volume("duckparq-data", {
    sizeMB: 5000,
    region: "europe-west4-drams3a",
  });

  // 3. Main duckparq Go server + embedded DuckDB + React/uPlot UI
  const duckparq = service("duckparq", {
    source: github(REPO, {
      branch: "main",
    }),
    build: {
      builder: "DOCKERFILE",
      dockerfilePath: "Dockerfile",
    },
    deploy: {
      numReplicas: 1,
      healthcheckPath: "/api/v1/health",
      healthcheckTimeout: 60,
      restartPolicyType: "ON_FAILURE",
      restartPolicyMaxRetries: 3,
    },
    networking: {
      customDomains: {
        "app.duckparq.com": {
          port: 8080,
        },
      },
    },
    volumeMounts: {
      "/app/data": dataVolume,
    },
    env: {
      DUCKPARQ_HTTP_ADDR: ":8080",
      DUCKPARQ_STATIC_DIR: "/app/web/dist",
      DUCKPARQ_DB_PATH: "/app/data/duckparq.duckdb",
      DUCKPARQ_FLUSH_INTERVAL: "5s",
      DUCKPARQ_FLUSH_MAX_BATCH: "5000",
      DUCKPARQ_PARQUET_FLUSH_INTERVAL: "5m",
      DUCKPARQ_S3_PREFIX: "telemetry",
      DUCKPARQ_S3_FORCE_PATH_STYLE: "false",
      DUCKPARQ_S3_ENDPOINT: ref(storage, "ENDPOINT"),
      DUCKPARQ_S3_BUCKET: ref(storage, "BUCKET"),
      DUCKPARQ_S3_REGION: ref(storage, "REGION"),
      DUCKPARQ_S3_ACCESS_KEY_ID: ref(storage, "ACCESS_KEY_ID"),
      DUCKPARQ_S3_SECRET_ACCESS_KEY: ref(storage, "SECRET_ACCESS_KEY"),
      // Optional ingest API key auth for public /v1/{traces,metrics,logs} endpoints.
      // Either set a shared DUCKPARQ_INGEST_TOKEN on duckparq + otel-collector,
      // or manage DB-backed keys via /api/v1/auth/ingest-keys.
      DUCKPARQ_INGEST_TOKEN: preserve(),
      DUCKPARQ_INGEST_API_KEYS: preserve(),
      DUCKPARQ_INGEST_AUTH_REQUIRED: preserve(),
    },
  });

  // 4. Unified OTel Collector + Datadog / DogStatsD ingress
  //    Apps in the same Railway project send telemetry over private networking:
  //      OTLP HTTP:  http://otel-collector.railway.internal:4318
  //      OTLP gRPC:  http://otel-collector.railway.internal:4317
  //      Datadog:    http://otel-collector.railway.internal:8126
  const collector = service("otel-collector", {
    source: github(REPO, {
      branch: "main",
      rootDirectory: "collector",
    }),
    build: {
      builder: "DOCKERFILE",
      dockerfilePath: "Dockerfile",
    },
    deploy: {
      numReplicas: 1,
      restartPolicyType: "ON_FAILURE",
      restartPolicyMaxRetries: 3,
    },
    env: {
      DUCKPARQ_ENDPOINT: "http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080",
      DUCKPARQ_INGEST_TOKEN: preserve(),
    },
  });

  // 5. Static landing page served from Railway's edge as a Website service.
  //    Initially created via `railway up ./site --path-as-root --website --service duckparq-site`
  //    and wired to GitHub `site/` with edge CDN enabled for future deploys.
  const site = service("duckparq-site", {
    source: github(REPO, {
      branch: "main",
      rootDirectory: "site",
    }),
    build: {
      builder: "RAILPACK",
    },
    networking: {
      customDomains: {
        "duckparq.com": {},
      },
    },
    cdn: {
      enabled: true,
    },
  });

  return project(ctx.projectName ?? "duckparq", {
    resources: [storage, dataVolume, duckparq, collector, site],
    variables: {
      managed: true,
    },
  });
});
