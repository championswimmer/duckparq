import {
  bucket,
  github,
  project,
  preserve,
  ref,
  service,
  volume,
  type BucketRegion,
  type ProjectDefinition,
  type RailwayContext,
  type ResourceNode,
} from "railway/iac";

const DEFAULT_REPO = "championswimmer/duckparq";

export interface DuckparqProjectOptions {
  repo?: string;
  branch?: string;
  bucketRegion?: BucketRegion;
  volumeSizeMB?: number;
  volumeRegion?: string;
  customDomain?: string;
  extraResources?: ResourceNode[];
}

/**
 * Builds the Railway IaC project graph for duckparq.
 * Defaults to a generic, self-contained template with secure-by-default ingest auth.
 */
export function buildDuckparqProject(
  ctx: RailwayContext,
  options: DuckparqProjectOptions = {},
): ProjectDefinition {
  const repo = options.repo ?? DEFAULT_REPO;
  const branch = options.branch ?? "main";

  // 1. Railway Storage Bucket (Tigris S3-compatible) for Parquet cold tier.
  //    To use Cloudflare R2 or AWS S3 instead, remove `storage` and override
  //    DUCKPARQ_S3_* variables on the `duckparq` service.
  const storage = bucket("duckparq-storage", {
    region: options.bucketRegion ?? "iad",
  });

  // 2. Persistent block volume for hot embedded DuckDB storage.
  //    Single-replica stateful mount prevents concurrent DuckDB writer conflicts.
  const dataVolume = volume("duckparq-data", {
    sizeMB: options.volumeSizeMB ?? 5000,
    ...(options.volumeRegion ? { region: options.volumeRegion } : {}),
  });

  // 3. Main duckparq Go server + embedded DuckDB + React/uPlot UI
  const duckparq = service("duckparq", {
    source: github(repo, {
      branch,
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
    ...(options.customDomain
      ? {
          networking: {
            customDomains: {
              [options.customDomain]: {
                port: 8080,
              },
            },
          },
        }
      : {}),
    volumeMounts: {
      "/app/data": dataVolume,
    },
    env: {
      PORT: "8080",
      DUCKPARQ_HTTP_ADDR: ":8080",
      DUCKPARQ_STATIC_DIR: "/app/web/dist",
      DUCKPARQ_DB_PATH: "/app/data/duckparq.duckdb",
      DUCKPARQ_FLUSH_INTERVAL: "5s",
      DUCKPARQ_FLUSH_MAX_BATCH: "5000",
      DUCKPARQ_PARQUET_FLUSH_INTERVAL: "5m",
      DUCKPARQ_PARQUET_EXPORT_GRACE: "5m",
      DUCKPARQ_PARQUET_COMPACTION_ENABLED: "true",
      DUCKPARQ_HOT_RETENTION: "24h",
      DUCKPARQ_S3_PREFIX: "telemetry",
      DUCKPARQ_S3_FORCE_PATH_STYLE: "false",
      DUCKPARQ_S3_ENDPOINT: ref(storage, "ENDPOINT"),
      DUCKPARQ_S3_BUCKET: ref(storage, "BUCKET"),
      DUCKPARQ_S3_REGION: ref(storage, "REGION"),
      DUCKPARQ_S3_ACCESS_KEY_ID: ref(storage, "ACCESS_KEY_ID"),
      DUCKPARQ_S3_SECRET_ACCESS_KEY: ref(storage, "SECRET_ACCESS_KEY"),
      DUCKPARQ_ADMIN_PASSWORD: preserve(),
      // Secure-by-default ingest auth: require a valid bearer/API key on /v1/{traces,metrics,logs}
      // and Datadog HTTP intake endpoints, with an auto-generated shared token for otel-collector.
      DUCKPARQ_INGEST_AUTH_REQUIRED: "true",
      DUCKPARQ_INGEST_TOKEN: {
        generator: "${{secret(48)}}",
        preserveExisting: true,
        description:
          "Shared ingest bearer token automatically provisioned for duckparq and otel-collector.",
      },
      DUCKPARQ_INGEST_API_KEYS: preserve(),
    },
  });

  // 4. Unified OTel Collector + Datadog / DogStatsD ingress (private internal service)
  //    Apps in the same Railway project send telemetry over private networking:
  //      OTLP gRPC:  http://otel-collector.railway.internal:4317
  //      OTLP HTTP:  http://otel-collector.railway.internal:4318
  //      Datadog:    http://otel-collector.railway.internal:8126
  //      DogStatsD:  udp://otel-collector.railway.internal:8125
  const collector = service("otel-collector", {
    source: github(repo, {
      branch,
      rootDirectory: "collector",
    }),
    build: {
      builder: "DOCKERFILE",
      dockerfilePath: "Dockerfile",
    },
    deploy: {
      numReplicas: 1,
      healthcheckPath: "/",
      healthcheckTimeout: 30,
      restartPolicyType: "ON_FAILURE",
      restartPolicyMaxRetries: 3,
    },
    env: {
      PORT: "13133",
      DUCKPARQ_ENDPOINT: "http://${{duckparq.RAILWAY_PRIVATE_DOMAIN}}:8080",
      DUCKPARQ_INGEST_TOKEN: ref(duckparq, "DUCKPARQ_INGEST_TOKEN"),
    },
  });

  const resources: ResourceNode[] = [
    storage,
    dataVolume,
    duckparq,
    collector,
    ...(options.extraResources ?? []),
  ];

  return project(ctx.projectName ?? "duckparq", {
    resources,
    variables: {
      managed: true,
    },
  });
}
