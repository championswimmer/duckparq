#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-duckparq-e2e-$$}"
export COMPOSE_PROJECT_NAME

DUCKPARQ_BIND_ADDR="${DUCKPARQ_BIND_ADDR:-127.0.0.1}"
DUCKPARQ_HTTP_PORT="${DUCKPARQ_HTTP_PORT:-8080}"
DUCKPARQ_INGEST_TOKEN="${DUCKPARQ_INGEST_TOKEN:-e2e-parity-ingest-token}"
DUCKPARQ_ADMIN_PASSWORD="${DUCKPARQ_ADMIN_PASSWORD:-e2e-parity-admin-password}"
DUCKPARQ_FLUSH_INTERVAL="${DUCKPARQ_FLUSH_INTERVAL:-1s}"
DUCKPARQ_RETENTION="${DUCKPARQ_RETENTION:-720h}"
DUCKPARQ_S3_BUCKET="${DUCKPARQ_S3_BUCKET:-duckparq}"
DUCKPARQ_S3_PREFIX="${DUCKPARQ_S3_PREFIX:-telemetry}"
MINIO_ROOT_USER="${MINIO_ROOT_USER:-minioadmin}"
MINIO_ROOT_PASSWORD="${MINIO_ROOT_PASSWORD:-minioadmin}"

export DUCKPARQ_BIND_ADDR DUCKPARQ_HTTP_PORT DUCKPARQ_INGEST_TOKEN \
  DUCKPARQ_ADMIN_PASSWORD \
  DUCKPARQ_FLUSH_INTERVAL DUCKPARQ_RETENTION \
  DUCKPARQ_S3_BUCKET DUCKPARQ_S3_PREFIX \
  MINIO_ROOT_USER MINIO_ROOT_PASSWORD

COMPOSE_ARGS=(--profile local-s3 -f docker-compose.yml -f deploy/compose/docker-compose.local-s3.yml)
DUCKPARQ_URL="http://${DUCKPARQ_BIND_ADDR}:${DUCKPARQ_HTTP_PORT}"
COLLECTOR_HEALTH_URL="http://${DUCKPARQ_BIND_ADDR}:13133/"
COLLECTOR_OTLP_GRPC_ADDR="${DUCKPARQ_BIND_ADDR}:4317"
COLLECTOR_OTLP_HTTP_URL="http://${DUCKPARQ_BIND_ADDR}:4318"
COLLECTOR_DD_URL="http://${DUCKPARQ_BIND_ADDR}:8126"
COLLECTOR_STATSD_HOST="${DUCKPARQ_BIND_ADDR}"
COLLECTOR_STATSD_PORT="8125"
MINIO_READY_URL="http://${DUCKPARQ_BIND_ADDR}:9000/minio/health/ready"

TMP_DIR="$(mktemp -d)"
COOKIE_JAR="${TMP_DIR}/cookies.txt"

# Fallback to Chainguard MinIO if Docker Hub's deprecated minio/minio:latest cannot be pulled.
if ! docker image inspect minio/minio:latest >/dev/null 2>&1 || ! docker image inspect minio/mc:latest >/dev/null 2>&1; then
  if ! docker pull minio/minio:latest >/dev/null 2>&1 || ! docker pull minio/mc:latest >/dev/null 2>&1; then
    FALLBACK_MINIO_IMAGE="${DUCKPARQ_MINIO_IMAGE:-cgr.dev/chainguard/minio:latest}"
    echo "[setup] minio/minio:latest unavailable on Docker Hub; using ${FALLBACK_MINIO_IMAGE} override"
    cat > "${TMP_DIR}/compose.minio.yml" <<YML
services:
  minio:
    image: ${FALLBACK_MINIO_IMAGE}
  minio-init:
    image: ${FALLBACK_MINIO_IMAGE}
YML
    COMPOSE_ARGS+=(-f "${TMP_DIR}/compose.minio.yml")
  fi
fi

cleanup() {
  local exit_code=$?
  if [[ $exit_code -ne 0 ]]; then
    echo "=== E2E FAILED (exit=$exit_code); dumping recent container logs ===" >&2
    docker compose "${COMPOSE_ARGS[@]}" logs --tail=80 >&2 || true
  fi
  if [[ "${KEEP_STACK:-0}" != "1" ]]; then
    echo "[cleanup] tearing down compose stack (${COMPOSE_PROJECT_NAME})..."
    docker compose "${COMPOSE_ARGS[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_DIR"
  exit "$exit_code"
}
trap cleanup EXIT

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "missing required command: $1" >&2
    exit 1
  fi
}

require_cmd docker
require_cmd curl
require_cmd python3
require_cmd go

echo "[1/7] Starting docker compose stack (duckparq + otel-collector + local-s3 MinIO)..."
docker compose "${COMPOSE_ARGS[@]}" up --build -d

wait_http_200() {
  local name="$1"
  local url="$2"
  local deadline=$((SECONDS + 90))
  until curl -fsS "$url" >/dev/null 2>&1; do
    if (( SECONDS >= deadline )); then
      echo "timed out waiting for $name at $url" >&2
      return 1
    fi
    sleep 1
  done
}

echo "[2/7] Verifying healthchecks (MinIO, duckparq :${DUCKPARQ_HTTP_PORT}/api/v1/health, otel-collector :13133)..."
wait_http_200 "MinIO" "$MINIO_READY_URL"
wait_http_200 "duckparq" "${DUCKPARQ_URL}/api/v1/health"
wait_http_200 "otel-collector" "$COLLECTOR_HEALTH_URL"

health_json="$(curl -fsS "${DUCKPARQ_URL}/api/v1/health")"
python3 - "$health_json" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
assert data.get("status") == "ok", f"unexpected health: {data}"
assert data.get("s3Enabled") is True, f"expected s3Enabled=true, got {data}"
print("  duckparq health ok:", data["status"], "s3Enabled=", data["s3Enabled"])
PY

echo "[3/7] Verifying ingest auth parity and logging into Query API..."
unauth_code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${DUCKPARQ_URL}/v1/traces" -H 'Content-Type: application/json' -d '{}')"
if [[ "$unauth_code" != "401" ]]; then
  echo "expected 401 on unauthenticated POST /v1/traces, got $unauth_code" >&2
  exit 1
fi

validate_body="$(curl -fsS -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}" "${DUCKPARQ_URL}/api/v1/validate")"
python3 - "$validate_body" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
assert data.get("valid") is True, f"unexpected /api/v1/validate: {data}"
PY

login_code="$(curl -s -o /dev/null -w '%{http_code}' -c "$COOKIE_JAR" -X POST "${DUCKPARQ_URL}/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"password\":\"${DUCKPARQ_ADMIN_PASSWORD}\"}")"
if [[ "$login_code" != "200" ]]; then
  echo "admin login failed with HTTP $login_code" >&2
  exit 1
fi

echo "[4/7] Sending telemetry via OTLP gRPC (:4317), OTLP HTTP (:4318), Direct OTLP HTTP (:8080), Datadog (:8126 & :8080), and DogStatsD (:8125/udp)..."

NOW_NS="$(python3 -c 'import time; print(time.time_ns())')"
# Stamp explicit-timestamp payloads at now - 2h, while DogStatsD stays at current time.
CLOSED_NS="$((NOW_NS - 7200 * 1000000000))"
CLOSED_S="$((CLOSED_NS / 1000000000))"
CLOSED_ISO="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${CLOSED_S}, datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'))")"
LOG_SEARCH_TOKEN="logs-explorer-${NOW_NS}"

# 4a. OTLP/gRPC -> otel-collector:4317 (service: smoke-otlp-grpc)
cat > "${TMP_DIR}/send_otlp_grpc.go" <<'GOEOF'
package main

import (
	"bytes"
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
)

func kv(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}},
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:4317", "OTLP gRPC endpoint")
	directURL := flag.String("direct-url", "", "direct OTLP/HTTP endpoint")
	directToken := flag.String("direct-token", "", "direct OTLP/HTTP ingest token")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(*addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("grpc.NewClient: %v", err)
	}
	defer conn.Close()

	now := uint64(time.Now().UTC().Add(-2 * time.Hour).UnixNano())
	traceID := []byte{0x11, 0x11, 0x22, 0x22, 0x33, 0x33, 0x44, 0x44, 0x55, 0x55, 0x66, 0x66, 0x77, 0x77, 0x88, 0x88}
	rootSpanID := []byte{0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01}
	childSpanID := []byte{0x02, 0x02, 0x02, 0x02, 0x02, 0x02, 0x02, 0x02}
	linkedTraceID := []byte{0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb}
	linkedSpanID := []byte{0x03, 0x03, 0x03, 0x03, 0x03, 0x03, 0x03, 0x03}
	res := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{kv("service.name", "smoke-otlp-grpc")}}
	traceReq := func(service string, span *tracepb.Span) *coltracepb.ExportTraceServiceRequest {
		return &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{kv("service.name", service)}},
			ScopeSpans: []*tracepb.ScopeSpans{{
				Scope: &commonpb.InstrumentationScope{Name: "e2e-tracer", Version: "1.0.0"},
				Spans: []*tracepb.Span{span},
			}},
		}}}
	}
	child := &tracepb.Span{
		TraceId: traceID, SpanId: childSpanID, ParentSpanId: rootSpanID,
		Name: "grpc.smoke.child", Kind: tracepb.Span_SPAN_KIND_CLIENT,
		StartTimeUnixNano: now - 8_000_000, EndTimeUnixNano: now - 1_000_000,
		Status:     &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "expected smoke error"},
		Attributes: []*commonpb.KeyValue{kv("transport", "grpc")},
		Events:     []*tracepb.Span_Event{{TimeUnixNano: now - 4_000_000, Name: "grpc.event"}},
		Links:      []*tracepb.Span_Link{{TraceId: linkedTraceID, SpanId: linkedSpanID}},
	}
	root := &tracepb.Span{
		TraceId: traceID, SpanId: rootSpanID,
		Name: "grpc.smoke.root", Kind: tracepb.Span_SPAN_KIND_SERVER,
		StartTimeUnixNano: now - 10_000_000, EndTimeUnixNano: now,
		Status:     &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
		Attributes: []*commonpb.KeyValue{kv("transport", "grpc")},
	}
	grpcExports := []*coltracepb.ExportTraceServiceRequest{
		traceReq("smoke-otlp-grpc-child", child),
		traceReq("smoke-otlp-grpc", root),
	}
	traceClient := coltracepb.NewTraceServiceClient(conn)
	for _, export := range grpcExports {
		if _, err := traceClient.Export(ctx, export); err != nil {
			log.Fatalf("Export traces: %v", err)
		}
	}

	if *directURL != "" {
		for _, export := range []*coltracepb.ExportTraceServiceRequest{
			traceReq("smoke-otlp-direct-protobuf-child", child),
			traceReq("smoke-otlp-direct-protobuf", root),
		} {
			payload, err := proto.Marshal(export)
			if err != nil {
				log.Fatalf("marshal direct protobuf trace: %v", err)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, *directURL+"/v1/traces", bytes.NewReader(payload))
			if err != nil {
				log.Fatalf("create direct protobuf request: %v", err)
			}
			req.Header.Set("Content-Type", "application/x-protobuf")
			req.Header.Set("Authorization", "Bearer "+*directToken)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				log.Fatalf("send direct protobuf trace: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				log.Fatalf("direct protobuf trace returned %s", resp.Status)
			}
		}
	}

	if _, err := colmetricspb.NewMetricsServiceClient(conn).Export(ctx, &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			Resource: res,
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Metrics: []*metricspb.Metric{{
					Name: "smoke.grpc.requests",
					Unit: "1",
					Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
						AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
						IsMonotonic:            true,
						DataPoints: []*metricspb.NumberDataPoint{{
							StartTimeUnixNano: now - 10_000_000,
							TimeUnixNano:      now,
							Value:             &metricspb.NumberDataPoint_AsInt{AsInt: 3},
						}},
					}},
				}},
			}},
		}},
	}); err != nil {
		log.Fatalf("Export metrics: %v", err)
	}

	if _, err := collogspb.NewLogsServiceClient(conn).Export(ctx, &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: res,
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{{
					TimeUnixNano:         now,
					ObservedTimeUnixNano: now,
					SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
					SeverityText:         "ERROR",
					EventName:            "smoke.grpc.log",
					Body:                 &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "otlp grpc smoke log"}},
					TraceId:              traceID,
					SpanId:               rootSpanID,
				}},
			}},
		}},
	}); err != nil {
		log.Fatalf("Export logs: %v", err)
	}
}
GOEOF
go run "${TMP_DIR}/send_otlp_grpc.go" \
  -addr "$COLLECTOR_OTLP_GRPC_ADDR" \
  -direct-url "$DUCKPARQ_URL" \
  -direct-token "$DUCKPARQ_INGEST_TOKEN"

post_json() {
  local label="$1"
  local url="$2"
  local payload="$3"
  shift 3
  local resp_file="${TMP_DIR}/resp.txt"
  local code
  code="$(curl -sS -o "$resp_file" -w '%{http_code}' -H "Content-Type: application/json" "$@" -X POST "$url" -d "$payload")"
  if [[ "$code" != 2* ]]; then
    echo "FAILED $label ($url): HTTP $code: $(cat "$resp_file")" >&2
    return 1
  fi
}

# 4b. OTLP/HTTP -> otel-collector:4318 (service: smoke-otlp-http)
send_otlp_http() {
  local endpoint="$1"
  local service="$2"
  local auth_header="${3:-}"
  local trace_id="11112222333344445555666677778888"
  local root_span_id="0101010101010101"
  local child_span_id="0202020202020202"
  local linked_trace_id="aaaaaaaaaaaaaaaabbbbbbbbbbbbbbbb"
  local linked_span_id="0303030303030303"
  local -a hdrs=()
  if [[ -n "$auth_header" ]]; then
    hdrs+=(-H "$auth_header")
  fi

  # The child arrives in a separate export before its root, from a different service.
  post_json "otlp-traces(${service}-child)" "${endpoint}/v1/traces" "{
    \"resourceSpans\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}-child\"}}]},
      \"scopeSpans\": [{\"scope\": {\"name\": \"e2e-tracer\", \"version\": \"1.0.0\"}, \"spans\": [{
        \"traceId\": \"${trace_id}\", \"spanId\": \"${child_span_id}\", \"parentSpanId\": \"${root_span_id}\",
        \"name\": \"${service}.child\", \"kind\": 3, \"startTimeUnixNano\": \"$((CLOSED_NS - 4000000))\", \"endTimeUnixNano\": \"$((CLOSED_NS - 1000000))\",
        \"status\": {\"code\": 2, \"message\": \"expected smoke error\"},
        \"attributes\": [{\"key\": \"transport\", \"value\": {\"stringValue\": \"http\"}}],
        \"events\": [{\"timeUnixNano\": \"$((CLOSED_NS - 3000000))\", \"name\": \"http.event\"}],
        \"links\": [{\"traceId\": \"${linked_trace_id}\", \"spanId\": \"${linked_span_id}\"}]
      }]}]
    }]
  }" "${hdrs[@]}"

  post_json "otlp-traces(${service})" "${endpoint}/v1/traces" "{
    \"resourceSpans\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}\"}}]},
      \"scopeSpans\": [{\"scope\": {\"name\": \"e2e-tracer\", \"version\": \"1.0.0\"}, \"spans\": [{
        \"traceId\": \"${trace_id}\", \"spanId\": \"${root_span_id}\", \"name\": \"${service}.root\", \"kind\": 2,
        \"startTimeUnixNano\": \"$((CLOSED_NS - 5000000))\", \"endTimeUnixNano\": \"${CLOSED_NS}\", \"status\": {\"code\": 1},
        \"attributes\": [{\"key\": \"transport\", \"value\": {\"stringValue\": \"http\"}}]
      }]}]
    }]
  }" "${hdrs[@]}"

  post_json "otlp-metrics(${service})" "${endpoint}/v1/metrics" "{
    \"resourceMetrics\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}\"}}]},
      \"scopeMetrics\": [{\"metrics\": [{\"name\": \"${service}.gauge\", \"unit\": \"1\", \"gauge\": {\"dataPoints\": [{\"timeUnixNano\": \"${CLOSED_NS}\", \"asDouble\": 42}]}}]}]
    }]
  }" "${hdrs[@]}"

  post_json "otlp-logs(${service})" "${endpoint}/v1/logs" "{
    \"resourceLogs\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}\"}}]},
      \"scopeLogs\": [{\"logRecords\": [{\"timeUnixNano\": \"${CLOSED_NS}\", \"severityNumber\": 9, \"severityText\": \"INFO\", \"body\": {\"stringValue\": \"${service} smoke log\"}}]}]
    }]
  }" "${hdrs[@]}"
}

send_otlp_http "$COLLECTOR_OTLP_HTTP_URL" "smoke-otlp-http" ""

# 4c. Direct OTLP/HTTP -> duckparq:8080 with ingest key (service: smoke-otlp-direct)
send_otlp_http "$DUCKPARQ_URL" "smoke-otlp-direct" "Authorization: Bearer ${DUCKPARQ_INGEST_TOKEN}"

# 4d. Datadog APM & Metrics -> otel-collector:8126 (service: smoke-dd-collector)
post_json "dd-collector-traces" "${COLLECTOR_DD_URL}/v0.4/traces" "[[{
  \"trace_id\": 9001001,
  \"span_id\": 9001002,
  \"parent_id\": 0,
  \"name\": \"dd.collector.span\",
  \"resource\": \"GET /dd-collector\",
  \"service\": \"smoke-dd-collector\",
  \"type\": \"web\",
  \"start\": ${CLOSED_NS},
  \"duration\": 12000000,
  \"error\": 0,
  \"meta\": {\"_dd.p.tid\": \"6542341200000000\"}
},{
  \"trace_id\": 9001001,
  \"span_id\": 9001003,
  \"parent_id\": 9001002,
  \"name\": \"dd.collector.child\",
  \"resource\": \"GET /dd-collector-child\",
  \"service\": \"smoke-dd-collector-child\",
  \"type\": \"http\",
  \"start\": $((CLOSED_NS + 1000000)),
  \"duration\": 5000000,
  \"error\": 1,
  \"meta\": {\"_dd.p.tid\": \"6542341200000000\", \"error.message\": \"collector child failed\"}
}],[{
  \"trace_id\": 9101001,
  \"span_id\": 9101002,
  \"parent_id\": 0,
  \"name\": \"dd.collector.64.root\",
  \"resource\": \"GET /dd-collector-64\",
  \"service\": \"smoke-dd-collector-64\",
  \"type\": \"web\",
  \"start\": $((CLOSED_NS + 10000000)),
  \"duration\": 3000000,
  \"error\": 0
},{
  \"trace_id\": 9101001,
  \"span_id\": 9101003,
  \"parent_id\": 9101002,
  \"name\": \"dd.collector.64.child\",
  \"resource\": \"GET /dd-collector-64-child\",
  \"service\": \"smoke-dd-collector-64-child\",
  \"type\": \"http\",
  \"start\": $((CLOSED_NS + 11000000)),
  \"duration\": 1000000,
  \"error\": 0
}]]"

post_json "dd-collector-series" "${COLLECTOR_DD_URL}/api/v2/series" "{
  \"series\": [{
    \"metric\": \"smoke.dd.collector.gauge\",
    \"type\": 3,
    \"points\": [{\"timestamp\": ${CLOSED_S}, \"value\": 11.5}],
    \"tags\": [\"service:smoke-dd-collector\", \"env:e2e\"]
  }]
}"

# 4e. Datadog APM, Metrics, and Logs directly -> duckparq:8080 (services: smoke-dd-direct, smoke-dd-logs)
post_json "dd-direct-traces" "${DUCKPARQ_URL}/v0.4/traces" "[[{
    \"trace_id\": 9002001,
    \"span_id\": 9002002,
    \"parent_id\": 0,
    \"name\": \"dd.direct.span\",
    \"resource\": \"POST /dd-direct\",
    \"service\": \"smoke-dd-direct\",
    \"type\": \"web\",
    \"start\": ${CLOSED_NS},
    \"duration\": 18000000,
    \"error\": 0
  }]]" -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}"

post_json "dd-direct-series" "${DUCKPARQ_URL}/api/v2/series" "{
    \"series\": [{
      \"metric\": \"smoke.dd.direct.gauge\",
      \"type\": 3,
      \"points\": [{\"timestamp\": ${CLOSED_S}, \"value\": 22.5}],
      \"tags\": [\"service:smoke-dd-direct\", \"env:e2e\"]
    }]
  }" -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}"

post_json "dd-direct-logs" "${DUCKPARQ_URL}/api/v2/logs" "[{
    \"timestamp\": \"${CLOSED_ISO}\",
    \"message\": \"datadog direct smoke log\",
    \"service\": \"smoke-dd-logs\",
    \"status\": \"info\",
    \"ddsource\": \"e2e\",
    \"ddtags\": \"env:e2e\"
  }]" -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}"

# Structured OTLP and native Datadog records exercise log search, pagination,
# body JSON fidelity, standalone events, and trace/span correlation.
post_json "logs-explorer-otlp" "${DUCKPARQ_URL}/v1/logs" "{
  \"resourceLogs\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"smoke-otlp-direct\"}}]},
    \"scopeLogs\": [{\"logRecords\": [{
      \"timeUnixNano\": \"${CLOSED_NS}\", \"observedTimeUnixNano\": \"${CLOSED_NS}\",
      \"severityNumber\": 17, \"severityText\": \"ERROR\", \"eventName\": \"payment.failed\",
      \"traceId\": \"11112222333344445555666677778888\", \"spanId\": \"0202020202020202\",
      \"body\": {\"kvlistValue\": {\"values\": [
        {\"key\": \"search\", \"value\": {\"stringValue\": \"${LOG_SEARCH_TOKEN}\"}},
        {\"key\": \"error\", \"value\": {\"stringValue\": \"payment declined\"}},
        {\"key\": \"attempt\", \"value\": {\"intValue\": \"3\"}}
      ]}},
      \"attributes\": [{\"key\": \"http.route\", \"value\": {\"stringValue\": \"/checkout\"}}]
    }]}]
  }]
}" -H "Authorization: Bearer ${DUCKPARQ_INGEST_TOKEN}"

post_json "logs-explorer-dd" "${DUCKPARQ_URL}/api/v2/logs" "[
  {\"timestamp\":\"${CLOSED_ISO}\",\"service\":\"smoke-dd-logs\",\"status\":\"error\",
   \"message\":{\"search\":\"${LOG_SEARCH_TOKEN}\",\"error\":\"payment declined\",\"provider\":\"test\"},
   \"event_name\":\"payment.failed\",\"dd.trace_id\":\"11112222333344445555666677778888\",
   \"dd.span_id\":\"0202020202020202\",\"ddtags\":\"env:e2e,http.route:/checkout\"},
  {\"timestamp\":\"${CLOSED_ISO}\",\"service\":\"smoke-dd-logs\",\"status\":\"info\",
   \"message\":\"standalone ${LOG_SEARCH_TOKEN}\"}
]" -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}"

# 4f. DogStatsD UDP -> otel-collector:8125/udp (service tag: #service:smoke-statsd)
python3 - "$COLLECTOR_STATSD_HOST" "$COLLECTOR_STATSD_PORT" <<'PY'
import socket, sys
host, port = sys.argv[1], int(sys.argv[2])
sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
for pkt in (
    b"smoke.statsd.requests:5|c|#service:smoke-statsd,env:e2e\n",
    b"smoke.statsd.latency:37|ms|#service:smoke-statsd,env:e2e\n",
    b"smoke.statsd.queue:9|g|#service:smoke-statsd,env:e2e\n",
):
    sock.sendto(pkt, (host, port))
sock.close()
PY

echo "[5/7] Waiting for all trace-pair services to ingest and flush..."
EXPECTED_SERVICES="smoke-otlp-grpc,smoke-otlp-grpc-child,smoke-otlp-http,smoke-otlp-http-child,smoke-otlp-direct,smoke-otlp-direct-child,smoke-otlp-direct-protobuf,smoke-otlp-direct-protobuf-child,smoke-dd-collector,smoke-dd-collector-child,smoke-dd-collector-64,smoke-dd-collector-64-child,smoke-dd-direct,smoke-dd-logs,smoke-statsd"
deadline=$((SECONDS + 60))
while true; do
  svcs_json="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/services")"
  if python3 - "$svcs_json" "$EXPECTED_SERVICES" <<'PY'
import json, sys
got = set(json.loads(sys.argv[1]).get("services") or [])
want = set(sys.argv[2].split(","))
missing = sorted(want - got)
if missing:
    sys.exit(1)
print("  services ready:", sorted(got))
PY
  then
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for services ($EXPECTED_SERVICES); last response: $svcs_json" >&2
    exit 1
  fi
  sleep 2
done

echo "[6/7] Waiting for DuckLake Parquet objects in MinIO (${DUCKPARQ_S3_BUCKET}/${DUCKPARQ_S3_PREFIX})..."
deadline=$((SECONDS + 45))
while true; do
  minio_ls="$(docker compose "${COMPOSE_ARGS[@]}" exec -T minio sh -c \
    "mc alias set local http://127.0.0.1:9000 '${MINIO_ROOT_USER}' '${MINIO_ROOT_PASSWORD}' >/dev/null 2>&1 && mc ls --recursive 'local/${DUCKPARQ_S3_BUCKET}/${DUCKPARQ_S3_PREFIX}'" 2>/dev/null || true)"
  if python3 - "$minio_ls" "${DUCKPARQ_S3_PREFIX}" <<'PY'
import re, sys
listing = sys.argv[1]
has_spans = bool(re.search(r"main/spans/year=\d{4}/month=\d{1,2}/day=\d{1,2}/[^/]+\.parquet", listing))
has_metrics = bool(re.search(r"main/metrics/year=\d{4}/month=\d{1,2}/day=\d{1,2}/[^/]+\.parquet", listing))
has_logs = bool(re.search(r"main/logs/year=\d{4}/month=\d{1,2}/day=\d{1,2}/[^/]+\.parquet", listing))
if not (has_spans and has_metrics and has_logs):
    sys.exit(1)
print("  verified DuckLake Parquet objects in MinIO for spans, metrics, and logs")
PY
  then
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for DuckLake Parquet objects in MinIO; last listing:" >&2
    echo "$minio_ls" >&2
    exit 1
  fi
  sleep 2
done

echo "[7/7] Reopening DuckLake and verifying signals, paginated log search, and correlation..."
docker compose "${COMPOSE_ARGS[@]}" restart duckparq >/dev/null
wait_http_200 "reopened duckparq" "${DUCKPARQ_URL}/api/v1/health"
services_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/services")"
traces_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/traces?limit=200")"
metrics_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/metrics?limit=500")"
logs_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/logs?limit=200")"
search_first="$(curl -fsS -b "$COOKIE_JAR" --get \
  --data-urlencode "q=${LOG_SEARCH_TOKEN}" \
  --data-urlencode "start=${CLOSED_ISO}" \
  --data-urlencode "limit=2" \
  "${DUCKPARQ_URL}/api/v1/logs/search")"
read -r cursor effective_start effective_end < <(
  python3 - "$search_first" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
print(data.get("next_cursor", ""), data["start"], data["end"])
PY
)
if [[ -z "$cursor" ]]; then
  echo "expected a log search continuation cursor" >&2
  exit 1
fi
search_second="$(curl -fsS -b "$COOKIE_JAR" --get \
  --data-urlencode "q=${LOG_SEARCH_TOKEN}" \
  --data-urlencode "start=${effective_start}" \
  --data-urlencode "end=${effective_end}" \
  --data-urlencode "limit=2" \
  --data-urlencode "cursor=${cursor}" \
  "${DUCKPARQ_URL}/api/v1/logs/search")"

python3 - "$services_post" "$traces_post" "$metrics_post" "$logs_post" "$EXPECTED_SERVICES" <<'PY'
import json, sys

services = set(json.loads(sys.argv[1]).get("services") or [])
spans = json.loads(sys.argv[2]).get("spans") or []
metrics = json.loads(sys.argv[3]).get("metrics") or []
logs = json.loads(sys.argv[4]).get("logs") or []
want_services = set(sys.argv[5].split(","))

assert want_services.issubset(services), f"missing services after prune: {sorted(want_services - services)} (got {sorted(services)})"

trace_svcs = {s.get("service_name") for s in spans}
metric_svcs = {m.get("service_name") for m in metrics}
log_svcs = {l.get("service_name") for l in logs}

want_trace_svcs = {
    "smoke-otlp-grpc", "smoke-otlp-grpc-child",
    "smoke-otlp-http", "smoke-otlp-http-child",
    "smoke-otlp-direct", "smoke-otlp-direct-child",
    "smoke-otlp-direct-protobuf", "smoke-otlp-direct-protobuf-child",
    "smoke-dd-collector", "smoke-dd-collector-child",
    "smoke-dd-collector-64", "smoke-dd-collector-64-child",
    "smoke-dd-direct",
}
want_metric_svcs = {"smoke-otlp-grpc", "smoke-otlp-http", "smoke-otlp-direct", "smoke-dd-collector", "smoke-dd-direct", "smoke-statsd"}
want_log_svcs = {"smoke-otlp-grpc", "smoke-otlp-http", "smoke-otlp-direct", "smoke-dd-logs"}

assert want_trace_svcs.issubset(trace_svcs), f"missing trace services after prune: {sorted(want_trace_svcs - trace_svcs)} (got {sorted(trace_svcs)})"
assert want_metric_svcs.issubset(metric_svcs), f"missing metric services after prune: {sorted(want_metric_svcs - metric_svcs)} (got {sorted(metric_svcs)})"
assert want_log_svcs.issubset(log_svcs), f"missing log services after prune: {sorted(want_log_svcs - log_svcs)} (got {sorted(log_svcs)})"

otlp_pairs = [
    ("smoke-otlp-grpc", "smoke-otlp-grpc-child"),
    ("smoke-otlp-http", "smoke-otlp-http-child"),
    ("smoke-otlp-direct", "smoke-otlp-direct-child"),
    ("smoke-otlp-direct-protobuf", "smoke-otlp-direct-protobuf-child"),
]
expected_trace_id = "11112222333344445555666677778888"
expected_root_span_id = "0101010101010101"
expected_child_span_id = "0202020202020202"
for root_service, child_service in otlp_pairs:
    root_matches = [s for s in spans if s.get("service_name") == root_service and s.get("name", "").endswith(".root")]
    child_matches = [s for s in spans if s.get("service_name") == child_service and s.get("name", "").endswith(".child")]
    assert len(root_matches) == 1, f"{root_service}: expected one OTLP root, got {root_matches}"
    assert len(child_matches) == 1, f"{child_service}: expected one OTLP child, got {child_matches}"
    root, child = root_matches[0], child_matches[0]
    assert root.get("trace_id") == expected_trace_id and child.get("trace_id") == expected_trace_id, f"{root_service}: trace IDs differ: {root} / {child}"
    assert root.get("span_id") == expected_root_span_id and child.get("span_id") == expected_child_span_id, f"{root_service}: span IDs differ: {root} / {child}"
    assert child.get("parent_span_id") == expected_root_span_id, f"{root_service}: child parent mismatch: {child}"
    assert root.get("scope_name") == "e2e-tracer" and root.get("scope_version") == "1.0.0", f"{root_service}: root scope missing: {root}"
    assert child.get("status_code") == "ERROR" and child.get("status_message") == "expected smoke error", f"{child_service}: child status missing: {child}"
    assert len(child.get("events") or []) == 1, f"{child_service}: event missing: {child}"
    assert len(child.get("links") or []) == 1 and child["links"][0].get("trace_id") == "aaaaaaaaaaaaaaaabbbbbbbbbbbbbbbb", f"{child_service}: link mismatch: {child}"

dd_pairs = [
    ("smoke-dd-collector", "smoke-dd-collector-child", "6542341200000000" + f"{9001001:016x}"),
    ("smoke-dd-collector-64", "smoke-dd-collector-64-child", f"{9101001:032x}"),
]
for root_service, child_service, expected_dd_trace_id in dd_pairs:
    root_matches = [s for s in spans if s.get("service_name") == root_service]
    child_matches = [s for s in spans if s.get("service_name") == child_service]
    assert len(root_matches) == 1 and len(child_matches) == 1, f"{root_service}: Datadog pair mismatch"
    root, child = root_matches[0], child_matches[0]
    assert root.get("trace_id") == expected_dd_trace_id and child.get("trace_id") == expected_dd_trace_id, f"{root_service}: Datadog trace IDs differ: {root} / {child}"
    assert child.get("parent_span_id") == root.get("span_id"), f"{root_service}: Datadog parent mismatch: {root} / {child}"
if error_span := [s for s in spans if s.get("service_name") == "smoke-dd-collector-child"]:
    assert error_span[0].get("status_message") == "collector child failed", f"Datadog error message lost: {error_span[0]}"

print(f"  DuckLake read-back ok: services={len(services)} spans={len(spans)} metrics={len(metrics)} logs={len(logs)}")
PY

python3 - "$search_first" "$search_second" "$LOG_SEARCH_TOKEN" <<'PY'
import json, sys
pages = [json.loads(sys.argv[1]), json.loads(sys.argv[2])]
token = sys.argv[3]
logs = pages[0].get("logs") or []
logs += pages[1].get("logs") or []
assert len(logs) >= 2, f"expected paginated log matches, got {logs}"
assert pages[0].get("next_cursor") and not pages[1].get("next_cursor"), pages
assert len({log.get("id") for log in logs}) == len(logs), f"duplicate page identity: {logs}"
assert all(token in log.get("body", "") for log in logs), logs
for log in logs:
    try:
        body = json.loads(log.get("body", ""))
    except json.JSONDecodeError:
        continue
    if isinstance(body, dict) and body.get("error") == "payment declined":
        assert body.get("search") == token, body
        assert log.get("event_name") == "payment.failed", log
        assert log.get("trace_id") == "11112222333344445555666677778888", log
        assert log.get("span_id") == "0202020202020202", log
        assert log.get("attributes", {}).get("http.route") == "/checkout", log
print("  Logs explorer search/pagination/body/correlation ok")
PY

trace_detail="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/traces/11112222333344445555666677778888")"
python3 - "$trace_detail" <<'PY'
import json, sys
detail = json.loads(sys.argv[1])
assert detail.get("trace_id") == "11112222333344445555666677778888"
assert any(span.get("span_id") == "0202020202020202" for span in detail.get("spans") or []), detail
print("  Logs explorer correlation reaches the retained trace/span")
PY

SHARED_LOG_URL="${DUCKPARQ_URL}/?view=logs&q=${LOG_SEARCH_TOKEN}&start=${effective_start}&end=${effective_end}"
echo "  browser/shared search URL: ${SHARED_LOG_URL}"

echo "PASS: E2E collection parity verified across OTLP gRPC/HTTP, direct OTLP, Datadog APM/metrics/logs, DogStatsD, MinIO DuckLake Parquet, and read-back."
