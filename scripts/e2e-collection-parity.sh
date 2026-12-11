#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-duckparq-e2e-$$}"
export COMPOSE_PROJECT_NAME
E2E_RUN_ID="${E2E_RUN_ID:-$(date -u +%Y%m%d%H%M%S)-$$}"
E2E_FLUSH_TIMEOUT="${E2E_FLUSH_TIMEOUT:-60}"
E2E_BROWSER_REQUIRED="${E2E_BROWSER_REQUIRED:-1}"

DUCKPARQ_BIND_ADDR="${DUCKPARQ_BIND_ADDR:-127.0.0.1}"
DUCKPARQ_HTTP_PORT="${DUCKPARQ_HTTP_PORT:-8080}"
# The ingest key is minted via the admin API in step 3 (no env-based server keys exist).
DUCKPARQ_INGEST_TOKEN=""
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

TMP_DIR="${ROOT_DIR}/.e2e-work/run-$$"
mkdir -p "$TMP_DIR"
COOKIE_JAR="${TMP_DIR}/cookies.txt"
METRIC_PREFIX="e2e.metric.${E2E_RUN_ID}"
DIRECT_SERVICE="metric-direct-${E2E_RUN_ID}"
COLLECTOR_SERVICE="metric-collector-${E2E_RUN_ID}"
GRPC_SERVICE="metric-grpc-${E2E_RUN_ID}"
DD_DIRECT_SERVICE="metric-dd-direct-${E2E_RUN_ID}"
STATSD_SERVICE="metric-statsd-${E2E_RUN_ID}"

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
  rmdir "${ROOT_DIR}/.e2e-work" 2>/dev/null || true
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
if [[ "${E2E_BROWSER_REQUIRED}" == "1" ]]; then
  require_cmd node
fi

echo "[1/8] Starting docker compose stack (duckparq + otel-collector + local-s3 MinIO)..."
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

echo "[2/8] Verifying healthchecks (MinIO, duckparq :${DUCKPARQ_HTTP_PORT}/api/v1/health, otel-collector :13133)..."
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

echo "[3/8] Verifying ingest auth parity and logging into Query API..."
unauth_code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${DUCKPARQ_URL}/v1/traces" -H 'Content-Type: application/json' -d '{}')"
if [[ "$unauth_code" != "401" ]]; then
  echo "expected 401 on unauthenticated POST /v1/traces, got $unauth_code" >&2
  exit 1
fi

login_code="$(curl -s -o /dev/null -w '%{http_code}' -c "$COOKIE_JAR" -X POST "${DUCKPARQ_URL}/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"password\":\"${DUCKPARQ_ADMIN_PASSWORD}\"}")"
if [[ "$login_code" != "200" ]]; then
  echo "admin login failed with HTTP $login_code" >&2
  exit 1
fi

# Mint a named ingest key through the admin API and hand it to the collector.
key_code="$(curl -s -o "${TMP_DIR}/ingest-key.json" -w '%{http_code}' -b "$COOKIE_JAR" -X POST "${DUCKPARQ_URL}/api/v1/auth/ingest-keys" \
  -H 'Content-Type: application/json' -d '{"name":"e2e-parity"}')"
if [[ "$key_code" != "201" ]]; then
  echo "creating ingest key failed with HTTP $key_code" >&2
  exit 1
fi
DUCKPARQ_INGEST_TOKEN="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["token"])' "${TMP_DIR}/ingest-key.json")"
export DUCKPARQ_INGEST_TOKEN
docker compose "${COMPOSE_ARGS[@]}" up -d --no-deps --force-recreate otel-collector
wait_http_200 "otel-collector with ingest key" "$COLLECTOR_HEALTH_URL"

validate_body="$(curl -fsS -H "DD-API-KEY: ${DUCKPARQ_INGEST_TOKEN}" "${DUCKPARQ_URL}/api/v1/validate")"
python3 - "$validate_body" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
assert data.get("valid") is True, f"unexpected /api/v1/validate: {data}"
PY


echo "[4/8] Sending telemetry via OTLP gRPC (:4317), OTLP HTTP (:4318), Direct OTLP HTTP (:8080), Datadog (:8126 & :8080), and DogStatsD (:8125/udp)..."

NOW_NS="$(python3 -c 'import time; print(time.time_ns())')"
# Stamp explicit-timestamp payloads at now - 2h, while DogStatsD stays at current time.
CLOSED_NS="$((NOW_NS - 7200 * 1000000000))"
CLOSED_S="$((CLOSED_NS / 1000000000))"
CLOSED_ISO="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${CLOSED_S}, datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'))")"
LOG_SEARCH_TOKEN="logs-explorer-${NOW_NS}"
METRIC_BASE_S="$((NOW_NS / 1000000000 - 120))"
METRIC_BASE_NS="$((METRIC_BASE_S * 1000000000))"
TRACE_ID="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
TRACE_ROOT_SPAN_ID="$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
TRACE_CHILD_SPAN_ID="$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
TRACE_ROOT_SERVICE="trace-e2e-root-${E2E_RUN_ID}"
TRACE_CHILD_SERVICE="trace-e2e-child-${E2E_RUN_ID}"
TRACE_ROOT_OPERATION="POST /trace-e2e/checkout-${E2E_RUN_ID}"
TRACE_CHILD_OPERATION="payments.charge-${E2E_RUN_ID}"
TRACE_START_NS="$NOW_NS"
TRACE_END_NS="$((TRACE_START_NS + 250000000))"
TRACE_CHILD_START_NS="$((TRACE_START_NS + 50000000))"
TRACE_CHILD_END_NS="$((TRACE_START_NS + 200000000))"
TRACE_EXCEPTION_NS="$((TRACE_START_NS + 125000000))"

# 4a. OTLP/gRPC -> otel-collector:4317 (service: smoke-otlp-grpc)
cat > "${TMP_DIR}/send_otlp_grpc.go" <<'GOEOF'
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/DataDog/agent-payload/v5/gogen"
	"github.com/klauspost/compress/zstd"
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
	metricPrefix := flag.String("metric-prefix", "e2e.metric", "unique metric prefix")
	metricService := flag.String("metric-service", "metric-grpc", "collector OTLP metric service")
	ddService := flag.String("dd-service", "metric-dd-direct", "direct Datadog metric service")
	metricBase := flag.Int64("metric-base", time.Now().Unix()-120, "metric timestamp in Unix seconds")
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
	metricRes := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{kv("service.name", *metricService)}}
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

	metricStart := uint64(*metricBase * int64(time.Second))
	fastSum, slowSum := 600.0, 3000.0
	fastMin, fastMax, slowMin, slowMax := 10.0, 50.0, 100.0, 200.0
	if _, err := colmetricspb.NewMetricsServiceClient(conn).Export(ctx, &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			Resource: metricRes,
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Metrics: []*metricspb.Metric{
					{
						Name: *metricPrefix + ".grpc.level", Unit: "item",
						Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
							DataPoints: []*metricspb.NumberDataPoint{{
								TimeUnixNano: metricStart,
								Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 31},
							}},
						}},
					},
					{
						Name: *metricPrefix + ".grpc.requests", Unit: "request",
						Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
							IsMonotonic:            true,
							DataPoints: []*metricspb.NumberDataPoint{
								{StartTimeUnixNano: metricStart, TimeUnixNano: metricStart, Value: &metricspb.NumberDataPoint_AsInt{AsInt: 10}},
								{StartTimeUnixNano: metricStart, TimeUnixNano: metricStart + uint64(10*time.Second), Value: &metricspb.NumberDataPoint_AsInt{AsInt: 30}},
							},
						}},
					},
					{
						Name: *metricPrefix + ".grpc.latency", Unit: "ms",
						Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
							AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
							DataPoints: []*metricspb.HistogramDataPoint{
								{
									Attributes: []*commonpb.KeyValue{kv("http.route", "/fast")},
									TimeUnixNano: metricStart + uint64(2*time.Second), Count: 20,
									Sum: &fastSum, Min: &fastMin, Max: &fastMax,
									ExplicitBounds: []float64{10, 50}, BucketCounts: []uint64{0, 20, 0},
								},
								{
									Attributes: []*commonpb.KeyValue{kv("http.route", "/slow")},
									TimeUnixNano: metricStart + uint64(12*time.Second), Count: 20,
									Sum: &slowSum, Min: &slowMin, Max: &slowMax,
									ExplicitBounds: []float64{10, 50}, BucketCounts: []uint64{0, 0, 20},
								},
							},
						}},
					},
				},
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

	postCompressed := func(path, encoding string, payload []byte) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, *directURL+path, bytes.NewReader(payload))
		if err != nil {
			log.Fatalf("create direct Datadog request: %v", err)
		}
		req.Header.Set("Content-Type", "application/x-protobuf")
		req.Header.Set("Content-Encoding", encoding)
		req.Header.Set("DD-API-KEY", *directToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Fatalf("send direct Datadog request: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			log.Fatalf("direct Datadog %s returned %s", path, resp.Status)
		}
	}
	series, err := (&gogen.MetricPayload{Series: []*gogen.MetricPayload_MetricSeries{
		{
			Metric: *metricPrefix + ".dd.level", Type: gogen.MetricPayload_GAUGE, Unit: "item",
			Tags: []string{"service:" + *ddService},
			Points: []*gogen.MetricPayload_MetricPoint{{Timestamp: *metricBase, Value: 22}},
		},
		{
			Metric: *metricPrefix + ".dd.requests", Type: gogen.MetricPayload_COUNT, Unit: "request",
			Tags: []string{"service:" + *ddService}, Interval: 10,
			Points: []*gogen.MetricPayload_MetricPoint{
				{Timestamp: *metricBase, Value: 4},
				{Timestamp: *metricBase + 10, Value: 6},
			},
		},
	}}).Marshal()
	if err != nil {
		log.Fatalf("marshal direct Datadog series: %v", err)
	}
	var compressedSeries bytes.Buffer
	zw := gzip.NewWriter(&compressedSeries)
	if _, err := zw.Write(series); err != nil {
		log.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		log.Fatal(err)
	}
	postCompressed("/api/v2/series", "gzip", compressedSeries.Bytes())

	sketch, err := (&gogen.SketchPayload{Sketches: []gogen.SketchPayload_Sketch{
		{
			Metric: *metricPrefix + ".dd.latency",
			Tags: []string{"service:" + *ddService, "http.route:/fast"},
			Dogsketches: []gogen.SketchPayload_Sketch_Dogsketch{{
				Ts: *metricBase + 2, Cnt: 20, Min: 10, Max: 50, Avg: 30, Sum: 600,
				K: []int32{115, 190, 250}, N: []uint32{5, 10, 5},
			}},
		},
		{
			Metric: *metricPrefix + ".dd.latency",
			Tags: []string{"service:" + *ddService, "http.route:/slow"},
			Dogsketches: []gogen.SketchPayload_Sketch_Dogsketch{{
				Ts: *metricBase + 12, Cnt: 20, Min: 100, Max: 200, Avg: 150, Sum: 3000,
				K: []int32{230, 240, 260}, N: []uint32{5, 10, 5},
			}},
		},
	}}).Marshal()
	if err != nil {
		log.Fatalf("marshal direct Datadog sketch: %v", err)
	}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		log.Fatalf("zstd.NewWriter: %v", err)
	}
	postCompressed("/api/v1/sketches", "zstd", encoder.EncodeAll(sketch, nil))
	encoder.Close()
}
GOEOF
go run "${TMP_DIR}/send_otlp_grpc.go" \
  -addr "$COLLECTOR_OTLP_GRPC_ADDR" \
  -direct-url "$DUCKPARQ_URL" \
  -direct-token "$DUCKPARQ_INGEST_TOKEN" \
  -metric-prefix "$METRIC_PREFIX" \
  -metric-service "$GRPC_SERVICE" \
  -dd-service "$DD_DIRECT_SERVICE" \
  -metric-base "$METRIC_BASE_S"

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
  local metric_service="${4:-$2}"
  local metric_source="${5:-direct}"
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

  post_json "otlp-metrics(${metric_service})" "${endpoint}/v1/metrics" "{
    \"resourceMetrics\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${metric_service}\"}}]},
      \"scopeMetrics\": [{\"metrics\": [
        {\"name\": \"${METRIC_PREFIX}.${metric_source}.level\", \"unit\": \"item\",
          \"gauge\": {\"dataPoints\": [{\"timeUnixNano\": \"${METRIC_BASE_NS}\", \"asDouble\": 42}]}},
        {\"name\": \"${METRIC_PREFIX}.${metric_source}.requests\", \"unit\": \"request\",
          \"sum\": {\"aggregationTemporality\": 2, \"isMonotonic\": true, \"dataPoints\": [
            {\"startTimeUnixNano\": \"${METRIC_BASE_NS}\", \"timeUnixNano\": \"${METRIC_BASE_NS}\", \"asInt\": \"10\"},
            {\"startTimeUnixNano\": \"${METRIC_BASE_NS}\", \"timeUnixNano\": \"$((METRIC_BASE_NS + 10000000000))\", \"asInt\": \"30\"}
          ]}},
        {\"name\": \"${METRIC_PREFIX}.${metric_source}.latency\", \"unit\": \"ms\",
          \"histogram\": {\"aggregationTemporality\": 1, \"dataPoints\": [
            {\"attributes\": [{\"key\": \"http.route\", \"value\": {\"stringValue\": \"/fast\"}}],
              \"timeUnixNano\": \"$((METRIC_BASE_NS + 2000000000))\", \"count\": \"20\", \"sum\": 600, \"min\": 10, \"max\": 50,
              \"explicitBounds\": [10, 50], \"bucketCounts\": [\"0\", \"20\", \"0\"]},
            {\"attributes\": [{\"key\": \"http.route\", \"value\": {\"stringValue\": \"/slow\"}}],
              \"timeUnixNano\": \"$((METRIC_BASE_NS + 12000000000))\", \"count\": \"20\", \"sum\": 3000, \"min\": 100, \"max\": 200,
              \"explicitBounds\": [10, 50], \"bucketCounts\": [\"0\", \"0\", \"20\"]}
          ]}}
      ]}]
    }]
  }" "${hdrs[@]}"

  post_json "otlp-logs(${service})" "${endpoint}/v1/logs" "{
    \"resourceLogs\": [{\"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${service}\"}}]},
      \"scopeLogs\": [{\"logRecords\": [{\"timeUnixNano\": \"${CLOSED_NS}\", \"severityNumber\": 9, \"severityText\": \"INFO\", \"body\": {\"stringValue\": \"${service} smoke log\"}}]}]
    }]
  }" "${hdrs[@]}"
}

send_otlp_http "$COLLECTOR_OTLP_HTTP_URL" "smoke-otlp-http" "" "$COLLECTOR_SERVICE" "collector"

# 4c. Direct OTLP/HTTP -> duckparq:8080 with ingest key (service: smoke-otlp-direct)
send_otlp_http "$DUCKPARQ_URL" "smoke-otlp-direct" "Authorization: Bearer ${DUCKPARQ_INGEST_TOKEN}" "$DIRECT_SERVICE" "direct"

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
python3 - "$COLLECTOR_STATSD_HOST" "$COLLECTOR_STATSD_PORT" "$METRIC_PREFIX" "$STATSD_SERVICE" <<'PY'
import socket, sys
host, port, prefix, service = sys.argv[1], int(sys.argv[2]), sys.argv[3], sys.argv[4]
sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
for metric, value, kind, tags in (
    (prefix + ".statsd.level", "9", "g", f"service:{service},env:e2e"),
    (prefix + ".statsd.requests", "4", "c", f"service:{service},env:e2e"),
    (prefix + ".statsd.requests", "6", "c", f"service:{service},env:e2e"),
    (prefix + ".statsd.latency", "25", "ms", f"service:{service},env:e2e,http.route:/fast"),
    (prefix + ".statsd.latency", "75", "ms", f"service:{service},env:e2e,http.route:/slow"),
):
    sock.sendto(f"{metric}:{value}|{kind}|#{tags}\n".encode(), (host, port))
sock.close()
PY

# 4g. One unique trace explorer fixture. Export child and root separately so the
# collector batch boundary cannot hide a parent-ordering bug.
post_json "trace-explorer-child" "${COLLECTOR_OTLP_HTTP_URL}/v1/traces" "{
  \"resourceSpans\": [{
    \"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${TRACE_CHILD_SERVICE}\"}}]},
    \"scopeSpans\": [{\"scope\": {\"name\": \"trace-e2e\", \"version\": \"1.0.0\"}, \"spans\": [{
      \"traceId\": \"${TRACE_ID}\", \"spanId\": \"${TRACE_CHILD_SPAN_ID}\", \"parentSpanId\": \"${TRACE_ROOT_SPAN_ID}\",
      \"name\": \"${TRACE_CHILD_OPERATION}\", \"kind\": 3,
      \"startTimeUnixNano\": \"${TRACE_CHILD_START_NS}\", \"endTimeUnixNano\": \"${TRACE_CHILD_END_NS}\",
      \"status\": {\"code\": 2, \"message\": \"gateway rejected payment\"},
      \"events\": [{\"timeUnixNano\": \"${TRACE_EXCEPTION_NS}\", \"name\": \"exception\", \"attributes\": [
        {\"key\": \"exception.type\", \"value\": {\"stringValue\": \"GatewayRejected\"}},
        {\"key\": \"exception.message\", \"value\": {\"stringValue\": \"gateway rejected payment\"}}
      ]}]
    }]}]
  }]
}"

post_json "trace-explorer-root" "${COLLECTOR_OTLP_HTTP_URL}/v1/traces" "{
  \"resourceSpans\": [{
    \"resource\": {\"attributes\": [{\"key\": \"service.name\", \"value\": {\"stringValue\": \"${TRACE_ROOT_SERVICE}\"}}]},
    \"scopeSpans\": [{\"scope\": {\"name\": \"trace-e2e\", \"version\": \"1.0.0\"}, \"spans\": [{
      \"traceId\": \"${TRACE_ID}\", \"spanId\": \"${TRACE_ROOT_SPAN_ID}\", \"name\": \"${TRACE_ROOT_OPERATION}\", \"kind\": 2,
      \"startTimeUnixNano\": \"${TRACE_START_NS}\", \"endTimeUnixNano\": \"${TRACE_END_NS}\", \"status\": {\"code\": 1}
    }]}]
  }]
}"

echo "[5/8] Waiting for all services and typed metrics to ingest and flush..."
EXPECTED_SERVICES="smoke-otlp-grpc,smoke-otlp-grpc-child,smoke-otlp-http,smoke-otlp-http-child,smoke-otlp-direct,smoke-otlp-direct-child,smoke-otlp-direct-protobuf,smoke-otlp-direct-protobuf-child,smoke-dd-collector,smoke-dd-collector-child,smoke-dd-collector-64,smoke-dd-collector-64-child,smoke-dd-direct,smoke-dd-logs,$GRPC_SERVICE,$DIRECT_SERVICE,$COLLECTOR_SERVICE,$DD_DIRECT_SERVICE,$STATSD_SERVICE"
EXPECTED_SERVICES="${EXPECTED_SERVICES},${TRACE_ROOT_SERVICE},${TRACE_CHILD_SERVICE}"
# Visibility deadline: collector batch timeout (2s in collector/otel-collector-config.yaml)
# plus two flush cycles plus query slack, but never below E2E_FLUSH_TIMEOUT.
VISIBILITY_TIMEOUT="$(python3 - "$DUCKPARQ_FLUSH_INTERVAL" "$E2E_FLUSH_TIMEOUT" <<'PY'
import re, sys
raw = sys.argv[1].strip().lower()
match = re.fullmatch(r'(?P<value>\d+(?:\.\d+)?)(?P<unit>ns|us|µs|ms|s|m|h)', raw)
units = {'ns': 1e-9, 'us': 1e-6, 'µs': 1e-6, 'ms': 1e-3, 's': 1, 'm': 60, 'h': 3600}
if not match:
    raise SystemExit(f"unsupported DUCKPARQ_FLUSH_INTERVAL: {raw}")
flush_seconds = float(match['value']) * units[match['unit']]
print(max(int(sys.argv[2]), int(30 + 2 + 2 * flush_seconds)))
PY
)"
deadline=$((SECONDS + E2E_FLUSH_TIMEOUT))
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

DISCOVERY_START="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${METRIC_BASE_S} - 5, datetime.timezone.utc).isoformat().replace('+00:00','Z'))")"
DISCOVERY_END="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${METRIC_BASE_S} + 180, datetime.timezone.utc).isoformat().replace('+00:00','Z'))")"
deadline=$((SECONDS + E2E_FLUSH_TIMEOUT))
while true; do
  discovery_json="$(curl -fsS -b "$COOKIE_JAR" -G "${DUCKPARQ_URL}/api/v1/metrics/discover" \
    --data-urlencode "start=${DISCOVERY_START}" \
    --data-urlencode "end=${DISCOVERY_END}" \
    --data-urlencode "prefix=${METRIC_PREFIX}." \
    --data-urlencode "limit=100")"
  if python3 - "$discovery_json" "$METRIC_PREFIX" "$GRPC_SERVICE" "$COLLECTOR_SERVICE" "$DIRECT_SERVICE" "$DD_DIRECT_SERVICE" "$STATSD_SERVICE" <<'PY'
import json, sys
items = json.loads(sys.argv[1]).get("metrics") or []
prefix = sys.argv[2]
sources = {
    "grpc": (sys.argv[3], "cumulative_counter"),
    "collector": (sys.argv[4], "cumulative_counter"),
    "direct": (sys.argv[5], "cumulative_counter"),
    "dd": (sys.argv[6], "delta_counter"),
    "statsd": (sys.argv[7], "delta_counter"),
}
by_name = {item["name"]: item for item in items}
for source, (service, counter_kind) in sources.items():
    expected = {
        f"{prefix}.{source}.level": ("gauge", {"gauge_level"}),
        f"{prefix}.{source}.requests": (counter_kind, {"throughput"}),
        f"{prefix}.{source}.latency": (
            "exponential_histogram" if source == "statsd" else "histogram",
            {"observation_count", "histogram_p95"},
        ),
    }
    for name, (kind, operations) in expected.items():
        metric = by_name.get(name)
        if not metric:
            raise SystemExit(1)
        if metric.get("kind") != kind or service not in (metric.get("services") or []):
            raise SystemExit(1)
        if not operations.issubset(metric.get("valid_operations") or []):
            raise SystemExit(1)
    latency = by_name[f"{prefix}.{source}.latency"]
    if "http.route" not in (latency.get("dimension_keys") or []):
        raise SystemExit(1)
print(f"  typed metric discovery ready: {len(items)} metric shapes across {len(sources)} collection paths")
PY
  then
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for typed metric discovery; last response: $discovery_json" >&2
    exit 1
  fi
  sleep 2
done

echo "  polling grouped trace search/detail for ${TRACE_ID} (deadline ${VISIBILITY_TIMEOUT}s accounts for collector + flush)..."
deadline=$((SECONDS + VISIBILITY_TIMEOUT))
while true; do
  TRACE_SEARCH_JSON="$(curl -fsS -b "$COOKIE_JAR" \
    --get "${DUCKPARQ_URL}/api/v1/traces/search" \
    --data-urlencode "service=${TRACE_CHILD_SERVICE}" \
    --data-urlencode "operation=${TRACE_CHILD_OPERATION}" \
    --data-urlencode "error=true" \
    --data-urlencode "min_elapsed_ms=249" \
    --data-urlencode "max_elapsed_ms=251" \
    --data-urlencode "limit=10" || true)"
  TRACE_DETAIL_JSON="$(curl -fsS -b "$COOKIE_JAR" \
    "${DUCKPARQ_URL}/api/v1/traces/${TRACE_ID}?limit=100" || true)"
  if python3 - "$TRACE_SEARCH_JSON" "$TRACE_DETAIL_JSON" \
      "$TRACE_ID" "$TRACE_ROOT_SPAN_ID" "$TRACE_CHILD_SPAN_ID" \
      "$TRACE_ROOT_SERVICE" "$TRACE_CHILD_SERVICE" \
      "$TRACE_ROOT_OPERATION" "$TRACE_CHILD_OPERATION" <<'PY'
import json, sys
try:
    search, detail = json.loads(sys.argv[1]), json.loads(sys.argv[2])
except (json.JSONDecodeError, IndexError):
    raise SystemExit(1)
trace_id, root_id, child_id, root_svc, child_svc, root_op, child_op = sys.argv[3:]
traces = search.get("traces") or []
if len(traces) != 1:
    raise SystemExit(1)
summary = traces[0]
expected_summary = {
    "trace_id": trace_id,
    "root_span_id": root_id,
    "root_service": root_svc,
    "root_operation": root_op,
    "span_count": 2,
    "service_count": 2,
    "error_count": 1,
    "elapsed_ms": 250,
}
if any(summary.get(k) != v for k, v in expected_summary.items()):
    raise SystemExit(1)
if detail.get("trace_id") != trace_id or detail.get("count") != 2 or detail.get("truncated") is not False:
    raise SystemExit(1)
detail_summary = detail.get("summary") or {}
if any(detail_summary.get(k) != v for k, v in expected_summary.items()):
    raise SystemExit(1)
spans = detail.get("spans") or []
by_service = {span.get("service_name"): span for span in spans}
root, child = by_service.get(root_svc), by_service.get(child_svc)
if not root or not child:
    raise SystemExit(1)
if root.get("span_id") != root_id or child.get("span_id") != child_id:
    raise SystemExit(1)
if child.get("parent_span_id") != root_id or child.get("status_code") != "ERROR":
    raise SystemExit(1)
if child.get("duration_ms") != 150 or root.get("duration_ms") != 250:
    raise SystemExit(1)
events = child.get("events") or []
if len(events) != 1 or events[0].get("name") != "exception":
    raise SystemExit(1)
attrs = events[0].get("attributes") or {}
if attrs.get("exception.type") != "GatewayRejected" or attrs.get("exception.message") != "gateway rejected payment":
    raise SystemExit(1)
print("  grouped trace search/detail ok:", trace_id, "elapsed=250ms spans=2 services=2 errors=1")
PY
  then
    printf '%s' "$TRACE_SEARCH_JSON" > "${TMP_DIR}/trace-search.before.json"
    printf '%s' "$TRACE_DETAIL_JSON" > "${TMP_DIR}/trace-detail.before.json"
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for grouped trace ${TRACE_ID}; search=$TRACE_SEARCH_JSON detail=$TRACE_DETAIL_JSON" >&2
    exit 1
  fi
  sleep 2
done

echo "[6/8] Waiting for DuckLake Parquet objects in MinIO (${DUCKPARQ_S3_BUCKET}/${DUCKPARQ_S3_PREFIX})..."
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

METRIC_START_ISO="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${METRIC_BASE_S}, datetime.timezone.utc).isoformat().replace('+00:00','Z'))")"
METRIC_END_ISO="$(python3 -c "import datetime; print(datetime.datetime.fromtimestamp(${METRIC_BASE_S} + 40, datetime.timezone.utc).isoformat().replace('+00:00','Z'))")"
metric_range="{\"start\":\"${METRIC_START_ISO}\",\"end\":\"${METRIC_END_ISO}\"}"

query_metric_chart() {
  local payload="$1"
  curl -fsS -b "$COOKIE_JAR" -H 'Content-Type: application/json' \
    -X POST "${DUCKPARQ_URL}/api/v1/query" -d "$payload"
}

verify_metric_charts() {
  local label="$1"
  local gauge counter count p95 dd_gauge dd_counter dd_count unmatched
  gauge="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.direct.level\",\"service\":\"${DIRECT_SERVICE}\",\"operation\":\"gauge_level\",\"metric_type\":\"gauge\",\"unit\":\"item\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  counter="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.direct.requests\",\"service\":\"${DIRECT_SERVICE}\",\"operation\":\"throughput\",\"metric_type\":\"cumulative_counter\",\"unit\":\"request\",\"aggregation_temporality\":\"CUMULATIVE\",\"monotonic\":true,\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  count="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.direct.latency\",\"service\":\"${DIRECT_SERVICE}\",\"operation\":\"observation_count\",\"metric_type\":\"histogram\",\"unit\":\"ms\",\"aggregation_temporality\":\"DELTA\",\"group_by\":\"http.route\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  p95="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.direct.latency\",\"service\":\"${DIRECT_SERVICE}\",\"operation\":\"histogram_p95\",\"metric_type\":\"histogram\",\"unit\":\"ms\",\"aggregation_temporality\":\"DELTA\",\"group_by\":\"http.route\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  dd_gauge="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.dd.level\",\"service\":\"${DD_DIRECT_SERVICE}\",\"operation\":\"gauge_level\",\"metric_type\":\"gauge\",\"unit\":\"item\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  dd_counter="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.dd.requests\",\"service\":\"${DD_DIRECT_SERVICE}\",\"operation\":\"throughput\",\"metric_type\":\"delta_counter\",\"unit\":\"request\",\"aggregation_temporality\":\"DELTA\",\"monotonic\":true,\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  dd_count="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.dd.latency\",\"service\":\"${DD_DIRECT_SERVICE}\",\"operation\":\"observation_count\",\"metric_type\":\"histogram\",\"unit\":\"\",\"aggregation_temporality\":\"DELTA\",\"group_by\":\"http.route\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"
  unmatched="$(query_metric_chart "{\"signal\":\"metrics\",\"name\":\"${METRIC_PREFIX}.direct.level\",\"service\":\"not-a-real-${E2E_RUN_ID}\",\"operation\":\"gauge_level\",\"metric_type\":\"gauge\",\"unit\":\"item\",\"range\":${metric_range},\"shape\":\"timeseries\"}")"

  python3 - "$label" "$gauge" "$counter" "$count" "$p95" "$dd_gauge" "$dd_counter" "$dd_count" "$unmatched" <<'PY'
import json, math, sys
label = sys.argv[1]
gauge, counter, count, p95, dd_gauge, dd_counter, dd_count, unmatched = map(json.loads, sys.argv[2:])

def series(data, name):
    matches = [item for item in data.get("series") or [] if item.get("name") == name]
    assert len(matches) == 1, f"{label}: missing series {name}: {data}"
    return matches[0]["values"]

def exact(values, index, want):
    got = values[index]
    assert got is not None and math.isclose(got, want, rel_tol=0, abs_tol=1e-9), f"{label}: values[{index}]={got}, want {want}"

assert len(gauge.get("timestamps") or []) == 40, f"{label}: gauge timestamps={gauge}"
exact(series(gauge, gauge["series"][0]["name"]), 0, 42)
assert series(gauge, gauge["series"][0]["name"])[1] is None, f"{label}: gauge missing empty bucket null"
counter_values = series(counter, counter["series"][0]["name"])
exact(counter_values, 0, 10)
exact(counter_values, 10, 20)

fast_count, slow_count = series(count, "/fast"), series(count, "/slow")
exact(fast_count, 2, 20)
exact(slow_count, 12, 20)
assert fast_count[3] is None and slow_count[3] is None, f"{label}: histogram gaps must be null"
fast_p95, slow_p95 = series(p95, "/fast"), series(p95, "/slow")
exact(fast_p95, 2, 48)
assert slow_p95[12] is not None and abs(slow_p95[12] - 192.5) <= 0.25, f"{label}: slow p95={slow_p95[12]}"
assert fast_p95[13] is None, f"{label}: p95 empty bucket is not null"

exact(series(dd_gauge, dd_gauge["series"][0]["name"]), 0, 22)
dd_counter_values = series(dd_counter, dd_counter["series"][0]["name"])
exact(dd_counter_values, 0, 4)
exact(dd_counter_values, 10, 6)
exact(series(dd_count, "/fast"), 2, 20)
exact(series(dd_count, "/slow"), 12, 20)
assert not unmatched.get("series") and not unmatched.get("timestamps"), f"{label}: unmatched service leaked {unmatched}"
print(f"  {label} chart API values, p95 tolerance, null gaps, and service isolation verified")
PY
}

echo "[7/8] Verifying chart API and trace search/detail before and after duckparq catalog reopen..."
verify_metric_charts "pre-restart"
docker compose "${COMPOSE_ARGS[@]}" restart duckparq
wait_http_200 "duckparq after catalog reopen" "${DUCKPARQ_URL}/api/v1/health"
verify_metric_charts "post-restart"

TRACE_SEARCH_AFTER="$(curl -fsS -b "$COOKIE_JAR" \
  --get "${DUCKPARQ_URL}/api/v1/traces/search" \
  --data-urlencode "service=${TRACE_CHILD_SERVICE}" \
  --data-urlencode "operation=${TRACE_CHILD_OPERATION}" \
  --data-urlencode "error=true" \
  --data-urlencode "min_elapsed_ms=249" \
  --data-urlencode "max_elapsed_ms=251" \
  --data-urlencode "limit=10")"
TRACE_DETAIL_AFTER="$(curl -fsS -b "$COOKIE_JAR" \
  "${DUCKPARQ_URL}/api/v1/traces/${TRACE_ID}?limit=100")"
TRACE_RAW_AFTER="$(curl -fsS -b "$COOKIE_JAR" \
  --get "${DUCKPARQ_URL}/api/v1/traces" \
  --data-urlencode "trace_id=${TRACE_ID}" \
  --data-urlencode "limit=10")"
python3 - \
  "${TMP_DIR}/trace-search.before.json" "${TMP_DIR}/trace-detail.before.json" \
  "$TRACE_SEARCH_AFTER" "$TRACE_DETAIL_AFTER" "$TRACE_RAW_AFTER" \
  "$TRACE_ID" "$TRACE_ROOT_SERVICE" "$TRACE_CHILD_SERVICE" <<'PY'
import json, pathlib, sys
search_before = json.loads(pathlib.Path(sys.argv[1]).read_text())
detail_before = json.loads(pathlib.Path(sys.argv[2]).read_text())
search_after, detail_after, raw_after = map(json.loads, sys.argv[3:6])
trace_id, root_service, child_service = sys.argv[6:]
assert search_after == search_before, f"search changed after restart:\nbefore={search_before}\nafter={search_after}"
assert detail_after == detail_before, f"detail changed after restart:\nbefore={detail_before}\nafter={detail_after}"
assert detail_after["trace_id"] == trace_id and detail_after["count"] == 2
assert raw_after["count"] == 2, f"legacy raw endpoint lost spans: {raw_after}"
assert {span["service_name"] for span in raw_after["spans"]} == {root_service, child_service}
print("  same-catalog exact search/detail and legacy raw-span read survived restart")
PY

echo "[8/8] Running browser Metrics Explorer and trace waterfall smokes and final read-back..."
if [[ "${E2E_BROWSER_REQUIRED}" == "1" ]]; then
  CHROMIUM_EXECUTABLE="${CHROMIUM_EXECUTABLE:-/snap/bin/chromium}"
  if [[ ! -x "$CHROMIUM_EXECUTABLE" ]]; then
    echo "Chromium is required for E2E browser coverage but is not executable: ${CHROMIUM_EXECUTABLE}" >&2
    echo "Set CHROMIUM_EXECUTABLE to a system Chromium path, or E2E_BROWSER_REQUIRED=0 to skip explicitly." >&2
    exit 1
  fi
  if [[ ! -d web/node_modules/playwright-core ]]; then
    echo "playwright-core is required; run 'cd web && bun install' before E2E." >&2
    exit 1
  fi
  DUCKPARQ_URL="$DUCKPARQ_URL" \
    DUCKPARQ_ADMIN_PASSWORD="$DUCKPARQ_ADMIN_PASSWORD" \
    METRIC_NAME="${METRIC_PREFIX}.direct.latency" \
    METRIC_SERVICE="$DIRECT_SERVICE" \
    CHROMIUM_EXECUTABLE="$CHROMIUM_EXECUTABLE" \
    node web/scripts/metrics-browser-smoke.mjs
  DUCKPARQ_URL="$DUCKPARQ_URL" \
    DUCKPARQ_ADMIN_PASSWORD="$DUCKPARQ_ADMIN_PASSWORD" \
    TRACE_ID="$TRACE_ID" \
    TRACE_ROOT_SERVICE="$TRACE_ROOT_SERVICE" \
    TRACE_CHILD_SERVICE="$TRACE_CHILD_SERVICE" \
    TRACE_CHILD_OPERATION="$TRACE_CHILD_OPERATION" \
    CHROMIUM_EXECUTABLE="$CHROMIUM_EXECUTABLE" \
    node web/scripts/trace-browser-smoke.mjs
else
  echo "  browser smoke skipped because E2E_BROWSER_REQUIRED=0"
fi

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

python3 - "$services_post" "$traces_post" "$metrics_post" "$logs_post" "$EXPECTED_SERVICES" \
  "$GRPC_SERVICE" "$COLLECTOR_SERVICE" "$DIRECT_SERVICE" "$DD_DIRECT_SERVICE" "$STATSD_SERVICE" <<'PY'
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
want_metric_svcs = {
    sys.argv[6],
    sys.argv[7],
    sys.argv[8],
    sys.argv[9],
    sys.argv[10],
    "smoke-dd-collector",
    "smoke-dd-direct",
}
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

SHARED_LOG_URL="${DUCKPARQ_URL}/logs?q=${LOG_SEARCH_TOKEN}&start=${effective_start}&end=${effective_end}"
echo "  browser/shared search URL: ${SHARED_LOG_URL}"

echo "PASS: E2E collection parity verified across OTLP gRPC/HTTP, direct OTLP, Datadog APM/metrics/logs, DogStatsD, MinIO DuckLake Parquet, restart persistence, trace search/detail, and read-back."
