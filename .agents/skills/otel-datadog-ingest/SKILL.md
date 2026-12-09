---
name: otel-datadog-ingest
description: >-
  Use when modifying telemetry ingestion, OpenTelemetry Collector config,
  Datadog/DogStatsD compatibility receivers or sidecar translators, or the Go
  OTLP HTTP handlers in internal/ingest/.
---

# OTel & Datadog Ingestion Skill

## Scope

- Collector configuration: `collector/otel-collector-config.yaml` and `collector/Dockerfile`
- Go ingest models & handlers: `internal/ingest/models.go`, `internal/ingest/otlp_handler.go`, `internal/ingest/buffer.go`

## Guidelines

1. **Collector Receivers**:
   - Keep `otlp` listening on `0.0.0.0:4317` (gRPC) and `0.0.0.0:4318` (HTTP).
   - Keep `datadog` receiver on `0.0.0.0:8126` and `statsd` on `0.0.0.0:8125` with `enable_metric_type: true` and `is_monotonic_counter: true` for DogStatsD compatibility.
   - Always include `memory_limiter` before `batch` in every pipeline (`traces`, `metrics`, `logs`).
   - Export to `otlphttp/duckparq` using `${env:DUCKPARQ_ENDPOINT}`.
2. **Go Ingest Path**:
   - `/v1/traces`, `/v1/metrics`, `/v1/logs` must support both `application/x-protobuf` and `application/json` OTLP payloads.
   - Handlers must only decode and enqueue into `ingest.Buffer`; never block HTTP ingest on DuckDB or S3 I/O.
3. **Datadog Edge Cases**:
   - When a Datadog client payload isn't supported by `datadogreceiver`, add a focused adapter route in `internal/ingest/` (or a collector processor) that maps it into `Span`, `MetricPoint`, or `LogRecord`.

## Verification

- Validate collector YAML syntax and Go ingest tests:
  ```bash
  go test -v ./internal/ingest/...
  ```
