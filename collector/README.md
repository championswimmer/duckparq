# duckparq Collector (OTel + Datadog Compatibility)

This directory configures `otel/opentelemetry-collector-contrib:0.120.0` as the unified telemetry ingress for `duckparq`.

## Supported Endpoints

| Protocol | Port | Transport | Use Case |
| :--- | :--- | :--- | :--- |
| OTLP gRPC | `4317` | TCP | Standard OpenTelemetry SDKs |
| OTLP HTTP | `4318` | HTTP | Browser/edge OTel SDKs & serverless |
| Datadog Agent | `8126` | HTTP | `dd-trace` APM, Datadog metrics |
| DogStatsD | `8125` | UDP | StatsD / DogStatsD counters, gauges, histograms, distributions, timers |
| Healthcheck | `13133` | HTTP | Collector `health_check` extension (`GET /` returns `200 OK`) |

## Pointing Apps at the Collector

### OpenTelemetry SDKs
```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
```

### Datadog SDKs / Agents
```bash
DD_TRACE_AGENT_URL=http://localhost:8126
DD_DOGSTATSD_URL=udp://localhost:8125
```

## DogStatsD Tag & Metric Parity

DogStatsD metrics received on `:8125/udp` are processed by `transform/dogstatsd` and `groupbyattrs/dogstatsd`:
- Promotes standard Datadog tags (`service`, `env`, `version`) into OTel resource attributes (`service.name`, `deployment.environment.name`, `service.version`) whenever `service.name` is unset on the resource, so metrics land under the proper `service_name` in `duckparq` instead of `"unknown"`.
- Preserves metric types (`counter` -> monotonic `Sum`, `gauge` -> `Gauge`, and `timer`/`histogram`/`distribution` -> `ExponentialHistogram` via `timer_histogram_mapping`), sets `unit: "ms"` on DogStatsD timers (`|ms`) when unset, and retains all tags as attributes.

## Reliability & Queuing

`otlphttp/duckparq` is configured with:
- `timeout: 15s`
- `retry_on_failure` (`initial_interval: 1s`, `max_interval: 30s`, `max_elapsed_time: 5m`)
- Bounded `sending_queue` (`num_consumers: 4`, `queue_size: 1000`) alongside `memory_limiter` (`limit_mib: 256`, `spike_limit_mib: 64`) so telemetry survives brief `duckparq` restarts/deploys without unbounded memory growth.

## Healthchecks

The `health_check` extension listens on `0.0.0.0:13133` (`GET /`). It is wired into:
- `collector/Dockerfile` (`HEALTHCHECK`)
- `docker-compose.yml` (`healthcheck` + localhost port `13133`)
- `deploy/k8s/base/collector-deployment.yaml` (`readinessProbe` and `livenessProbe` on port `health` / `13133`)

## Authentication

- **Collector -> `duckparq`**: Create a named ingest key in duckparq (Connect page or `POST /api/v1/auth/ingest-keys`) and set it as `DUCKPARQ_INGEST_TOKEN` on `otel-collector` only (duckparq does not read this variable) so `otlphttp/duckparq` authenticates with `Authorization: Bearer ${env:DUCKPARQ_INGEST_TOKEN}` against `/v1/{traces,metrics,logs}`.
- **External Collector Ingress (optional)**:
  - `collector/otel-collector-config.yaml` is the private-network default (no client auth on `4317`/`4318`).
  - `collector/otel-collector-config.public.yaml` enables `bearertokenauth` on `receivers.otlp.protocols.{grpc,http}` using `${env:OTEL_COLLECTOR_BEARER_TOKEN}`.
  - Setting `OTEL_COLLECTOR_BEARER_TOKEN` in the container environment automatically causes `collector/entrypoint.sh` to select `/etc/otelcol-contrib/config.public.yaml` (override anytime via `OTEL_COLLECTOR_CONFIG` or `--config=...`).
  - In Kubernetes, switch the volume `subPath` in `deploy/k8s/base/collector-deployment.yaml` to `otel-collector-config.public.yaml` and inject `OTEL_COLLECTOR_BEARER_TOKEN` from a Secret.

## Native Datadog HTTP Intake (`duckparq` `:8080`)

For external services/webapps that cannot reach the private collector UDP/TCP ports (`:8125`/`:8126`), `duckparq` also exposes native Datadog HTTP intake endpoints directly on the main HTTP server (`:8080` / HTTPS), authenticated via `DD-API-KEY` header, `dd-api-key` query param, or `/v1/input/{apiKey}`:

- **Validation**: `GET /api/v1/validate`
- **APM Traces**: `GET /info`, `POST /v0.4/traces`, `POST /v0.3/traces` (MsgPack + JSON, gzip/deflate)
- **Metrics**: `POST /api/v2/series`, `POST /api/v1/series`, `POST /api/v1/distribution_points`, `POST /api/v1/sketches`
- **Logs**: `POST /api/v2/logs`, `POST /v1/input`, `POST /v1/input/{apiKey}` (JSON, NDJSON, plain text, gzip/deflate)

Point `DD_TRACE_AGENT_URL`, `DD_LOGS_CONFIG_LOGS_DD_URL`, or `DD_DD_URL` directly at `https://<your-duckparq-domain>` with `DD_API_KEY=<ingest-key>`.

## Future Sidecar / Translator Notes

If an application relies on Datadog endpoints not covered by `datadogreceiver` or the native `duckparq` Datadog HTTP intake (e.g., proprietary RUM or continuous profiler), a lightweight sidecar or Go HTTP translator in `internal/ingest/` can normalize those payloads into `duckparq`'s internal `Span`, `MetricPoint`, and `LogRecord` types.
