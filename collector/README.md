# duckparq Collector (OTel + Datadog Compatibility)

This directory configures `otel/opentelemetry-collector-contrib` as the unified telemetry ingress for `duckparq`.

## Supported Endpoints

| Protocol | Port | Transport | Use Case |
| :--- | :--- | :--- | :--- |
| OTLP gRPC | `4317` | TCP | Standard OpenTelemetry SDKs |
| OTLP HTTP | `4318` | HTTP | Browser/edge OTel SDKs & serverless |
| Datadog Agent | `8126` | HTTP | `dd-trace` APM, Datadog metrics, Datadog logs |
| DogStatsD | `8125` | UDP | StatsD / DogStatsD counters, gauges, histograms |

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

## Future Sidecar / Translator Notes

If an application relies on Datadog endpoints not covered by `datadogreceiver` (e.g., proprietary RUM, continuous profiler, or custom intake paths), a lightweight sidecar or Go HTTP translator in `internal/ingest/` can normalize those payloads into `duckparq`'s internal `Span`, `MetricPoint`, and `LogRecord` types.
