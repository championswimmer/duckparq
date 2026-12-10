#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-duckparq-e2e-$$}"
export COMPOSE_PROJECT_NAME

DUCKPARQ_BIND_ADDR="${DUCKPARQ_BIND_ADDR:-127.0.0.1}"
DUCKPARQ_HTTP_PORT="${DUCKPARQ_HTTP_PORT:-8080}"
DUCKPARQ_INGEST_TOKEN="${DUCKPARQ_INGEST_TOKEN:-e2e-parity-ingest-token}"
DUCKPARQ_INGEST_AUTH_REQUIRED="${DUCKPARQ_INGEST_AUTH_REQUIRED:-true}"
DUCKPARQ_ADMIN_PASSWORD="${DUCKPARQ_ADMIN_PASSWORD:-e2e-parity-admin-password}"
DUCKPARQ_FLUSH_INTERVAL="${DUCKPARQ_FLUSH_INTERVAL:-1s}"
DUCKPARQ_PARQUET_FLUSH_INTERVAL="${DUCKPARQ_PARQUET_FLUSH_INTERVAL:-2s}"
DUCKPARQ_PARQUET_EXPORT_GRACE="${DUCKPARQ_PARQUET_EXPORT_GRACE:-5m}"
DUCKPARQ_HOT_RETENTION="${DUCKPARQ_HOT_RETENTION:-0s}"
DUCKPARQ_S3_BUCKET="${DUCKPARQ_S3_BUCKET:-duckparq}"
DUCKPARQ_S3_PREFIX="${DUCKPARQ_S3_PREFIX:-telemetry}"
MINIO_ROOT_USER="${MINIO_ROOT_USER:-minioadmin}"
MINIO_ROOT_PASSWORD="${MINIO_ROOT_PASSWORD:-minioadmin}"

export DUCKPARQ_BIND_ADDR DUCKPARQ_HTTP_PORT DUCKPARQ_INGEST_TOKEN \
  DUCKPARQ_INGEST_AUTH_REQUIRED DUCKPARQ_ADMIN_PASSWORD \
  DUCKPARQ_FLUSH_INTERVAL DUCKPARQ_PARQUET_FLUSH_INTERVAL \
  DUCKPARQ_PARQUET_EXPORT_GRACE DUCKPARQ_HOT_RETENTION \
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
# Stamp explicit-timestamp payloads in a closed UTC hour (now - 2h) so they archive
# immediately under closed-hour Parquet export, while DogStatsD stays in the open hour.
CLOSED_NS="$((NOW_NS - 7200 * 1000000000))"
CLOSED_S="$((CLOSED_NS / 1000000000))"
CLOSED_ISO="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${CLOSED_S}, datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'))")"

# 4a. OTLP/gRPC -> otel-collector:4317 (service: smoke-otlp-grpc)
cat > "${TMP_DIR}/send_otlp_grpc.go" <<'GOEOF'
package main

import (
	"context"
	"flag"
	"log"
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
)

func kv(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{
		Key:   k,
		Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}},
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:4317", "OTLP gRPC endpoint")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(*addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("grpc.NewClient: %v", err)
	}
	defer conn.Close()

	now := uint64(time.Now().UTC().Add(-2 * time.Hour).UnixNano())
	traceID := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x01}
	spanID := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	res := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{kv("service.name", "smoke-otlp-grpc")}}

	if _, err := coltracepb.NewTraceServiceClient(conn).Export(ctx, &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: res,
			ScopeSpans: []*tracepb.ScopeSpans{{
				Spans: []*tracepb.Span{{
					TraceId:           traceID,
					SpanId:            spanID,
					Name:              "grpc.smoke.call",
					Kind:              tracepb.Span_SPAN_KIND_SERVER,
					StartTimeUnixNano: now - 10_000_000,
					EndTimeUnixNano:   now,
					Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
					Events: []*tracepb.Span_Event{{
						TimeUnixNano: now - 5_000_000,
						Name:         "grpc.event",
					}},
				}},
			}},
		}},
	}); err != nil {
		log.Fatalf("Export traces: %v", err)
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
					SpanId:               spanID,
				}},
			}},
		}},
	}); err != nil {
		log.Fatalf("Export logs: %v", err)
	}
}
GOEOF
go run "${TMP_DIR}/send_otlp_grpc.go" -addr "$COLLECTOR_OTLP_GRPC_ADDR"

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
  local id_format="$3" # "hex" for OTLP Collector pjson, "b64" for protojson
  local auth_header="${4:-}"
  local trace_id="22222222222222222222222222222222"
  local span_id="3333333333333333"
  if [[ "$id_format" == "b64" ]]; then
    trace_id="IiIiIiIiIiIiIiIiIiIiIg==" # 16 bytes
    span_id="MzMzMzMzMzM="              # 8 bytes
  fi
  local -a hdrs=()
  if [[ -n "$auth_header" ]]; then
    hdrs+=(-H "$auth_header")
  fi

  post_json "otlp-traces(${service})" "${endpoint}/v1/traces" "{
    \"resourceSpans\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}\"}}]},
      \"scopeSpans\": [{\"spans\": [{\"traceId\": \"${trace_id}\", \"spanId\": \"${span_id}\", \"name\": \"${service}.op\", \"kind\": 2, \"startTimeUnixNano\": \"$((CLOSED_NS - 5000000))\", \"endTimeUnixNano\": \"${CLOSED_NS}\", \"status\": {\"code\": 1}}]}]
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

send_otlp_http "$COLLECTOR_OTLP_HTTP_URL" "smoke-otlp-http" "hex" ""

# 4c. Direct OTLP/HTTP -> duckparq:8080 with ingest key (service: smoke-otlp-direct)
send_otlp_http "$DUCKPARQ_URL" "smoke-otlp-direct" "b64" "Authorization: Bearer ${DUCKPARQ_INGEST_TOKEN}"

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

echo "[5/7] Waiting for all 7 services (including DogStatsD #service:smoke-statsd) to ingest and flush..."
EXPECTED_SERVICES="smoke-otlp-grpc,smoke-otlp-http,smoke-otlp-direct,smoke-dd-collector,smoke-dd-direct,smoke-dd-logs,smoke-statsd"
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

echo "[6/7] Waiting for Hive-partitioned Parquet archival to MinIO (${DUCKPARQ_S3_BUCKET}/${DUCKPARQ_S3_PREFIX})..."
deadline=$((SECONDS + 45))
while true; do
  minio_ls="$(docker compose "${COMPOSE_ARGS[@]}" exec -T minio sh -c \
    "mc alias set local http://127.0.0.1:9000 '${MINIO_ROOT_USER}' '${MINIO_ROOT_PASSWORD}' >/dev/null 2>&1 && mc ls --recursive 'local/${DUCKPARQ_S3_BUCKET}/${DUCKPARQ_S3_PREFIX}'" 2>/dev/null || true)"
  if python3 - "$minio_ls" "${DUCKPARQ_S3_PREFIX}" <<'PY'
import re, sys
listing = sys.argv[1]
has_traces = bool(re.search(r"traces/dt=\d{4}-\d{2}-\d{2}/hr=\d{2}/[^/]+\.parquet", listing))
has_metrics = bool(re.search(r"metrics/dt=\d{4}-\d{2}-\d{2}/hr=\d{2}/[^/]+\.parquet", listing))
has_logs = bool(re.search(r"logs/dt=\d{4}-\d{2}-\d{2}/hr=\d{2}/[^/]+\.parquet", listing))
if not (has_traces and has_metrics and has_logs):
    sys.exit(1)
print("  verified Hive-partitioned Parquet objects in MinIO for traces, metrics, and logs")
PY
  then
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for Parquet objects in MinIO; last listing:" >&2
    echo "$minio_ls" >&2
    exit 1
  fi
  sleep 2
done

# Allow one more Parquet flush/prune tick with DUCKPARQ_HOT_RETENTION=0s so hot rows are pruned.
sleep 3

echo "[7/7] Verifying all signals remain queryable after Parquet archival and hot pruning..."
services_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/services")"
traces_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/traces?limit=200")"
metrics_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/metrics?limit=500")"
logs_post="$(curl -fsS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/logs?limit=200")"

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

want_trace_svcs = {"smoke-otlp-grpc", "smoke-otlp-http", "smoke-otlp-direct", "smoke-dd-collector", "smoke-dd-direct"}
want_metric_svcs = {"smoke-otlp-grpc", "smoke-otlp-http", "smoke-otlp-direct", "smoke-dd-collector", "smoke-dd-direct", "smoke-statsd"}
want_log_svcs = {"smoke-otlp-grpc", "smoke-otlp-http", "smoke-otlp-direct", "smoke-dd-logs"}

assert want_trace_svcs.issubset(trace_svcs), f"missing trace services after prune: {sorted(want_trace_svcs - trace_svcs)} (got {sorted(trace_svcs)})"
assert want_metric_svcs.issubset(metric_svcs), f"missing metric services after prune: {sorted(want_metric_svcs - metric_svcs)} (got {sorted(metric_svcs)})"
assert want_log_svcs.issubset(log_svcs), f"missing log services after prune: {sorted(want_log_svcs - log_svcs)} (got {sorted(log_svcs)})"

print(f"  post-prune federated read-back ok: services={len(services)} spans={len(spans)} metrics={len(metrics)} logs={len(logs)}")
PY

echo "PASS: E2E collection parity verified across OTLP gRPC/HTTP, direct OTLP, Datadog APM/metrics/logs, DogStatsD, MinIO Parquet, and post-prune read-back."
