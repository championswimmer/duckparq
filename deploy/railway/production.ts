import { defineRailway, github, service } from "railway/iac";
import { buildDuckparqProject } from "./template.ts";

// Personal production Railway IaC configuration with custom domains and marketing site.
export default defineRailway((ctx) =>
  buildDuckparqProject(ctx, {
    volumeRegion: "us-east4-eqdc4a",
    customDomain: "app.duckparq.com",
    extraResources: [
      service("duckparq-site", {
        source: github("championswimmer/duckparq", {
          branch: "main",
          rootDirectory: "site",
        }),
        build: {
          builder: "DOCKERFILE",
          dockerfilePath: "Dockerfile",
        },
        networking: {
          customDomains: {
            "duckparq.com": {
              port: 8080,
            },
          },
        },
        env: {
          PORT: "8080",
        },
        deploy: {
          numReplicas: 1,
          healthcheckPath: "/",
          healthcheckTimeout: 30,
          restartPolicyType: "ON_FAILURE",
          restartPolicyMaxRetries: 3,
        },
        cdn: {
          enabled: true,
        },
      }),
      // Standalone demo service: stores SQLite + DuckLake Parquet on local disk,
      // reseeds hourly in-process, and is completely isolated from prod S3/volume/collector.
      service("demo.duckparq.com", {
        source: github("championswimmer/duckparq", {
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
            "demo.duckparq.com": {
              port: 8080,
            },
          },
        },
        env: {
          PORT: "8080",
          DUCKPARQ_HTTP_ADDR: ":8080",
          DUCKPARQ_STATIC_DIR: "/app/web/dist",
          DUCKPARQ_DB_PATH: "/app/data/duckparq.duckdb",
          DUCKPARQ_DEMO_MODE: "true",
          DUCKPARQ_ADMIN_PASSWORD: "duckparq",
        },
      }),
    ],
  }),
);
