#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

: "${DUCKPARQ_URL:?set DUCKPARQ_URL to the deployed app origin, for example https://app.duckparq.com}"
: "${DUCKPARQ_ADMIN_PASSWORD:?set DUCKPARQ_ADMIN_PASSWORD to the admin password}"

DUCKPARQ_URL="${DUCKPARQ_URL%/}"
RUN_ID="$(python3 -c 'import secrets; print(secrets.token_hex(4))')"
TRACE_ID="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
ROOT_SPAN_ID="$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
CHILD_SPAN_ID="$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
ROOT_SERVICE="hosted-trace-root-${RUN_ID}"
CHILD_SERVICE="hosted-trace-child-${RUN_ID}"
NOW_NS="$(python3 -c 'import time; print(time.time_ns())')"
END_NS="$((NOW_NS + 250000000))"
CHILD_START_NS="$((NOW_NS + 50000000))"
CHILD_END_NS="$((NOW_NS + 200000000))"
TMP_DIR="${ROOT_DIR}/.hosted-trace-smoke-$$"
COOKIE_JAR="${TMP_DIR}/cookies.txt"
mkdir -p "$TMP_DIR"
trap 'rm -rf "$TMP_DIR"' EXIT

login_code="$(curl -sS -o "${TMP_DIR}/login.json" -w '%{http_code}' -c "$COOKIE_JAR" \
  -X POST "${DUCKPARQ_URL}/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  --data "$(python3 -c 'import json,sys; print(json.dumps({"password": sys.argv[1]}))' "$DUCKPARQ_ADMIN_PASSWORD")")"
if [[ "$login_code" != "200" ]]; then
  echo "admin login failed with HTTP ${login_code}" >&2
  exit 1
fi

# Mint a short-lived, named ingest key for this run and revoke it on exit.
key_code="$(curl -sS -o "${TMP_DIR}/key.json" -w '%{http_code}' -b "$COOKIE_JAR" \
  -X POST "${DUCKPARQ_URL}/api/v1/auth/ingest-keys" \
  -H 'Content-Type: application/json' \
  --data "{\"name\":\"hosted-trace-smoke-${RUN_ID}\"}")"
if [[ "$key_code" != "201" ]]; then
  echo "creating a smoke ingest key failed with HTTP ${key_code}" >&2
  exit 1
fi
DUCKPARQ_INGEST_TOKEN="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["token"])' "${TMP_DIR}/key.json")"
SMOKE_KEY_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["key"]["id"])' "${TMP_DIR}/key.json")"
revoke_smoke_key() {
  curl -sS -o /dev/null -b "$COOKIE_JAR" -X DELETE "${DUCKPARQ_URL}/api/v1/auth/ingest-keys/${SMOKE_KEY_ID}" || true
  rm -rf "$TMP_DIR"
}
trap revoke_smoke_key EXIT

post_span() {
  local service="$1"
  local span_id="$2"
  local parent="$3"
  local name="$4"
  local start="$5"
  local end="$6"
  local status="$7"
  local events="${8:-[]}"
  local code
  local payload
  payload="$(python3 - "$service" "$span_id" "$parent" "$name" "$start" "$end" "$status" "$events" "$TRACE_ID" <<'PY'
import json, sys
service, span_id, parent, name, start, end, status, events, trace_id = sys.argv[1:]
span = {
    "traceId": trace_id,
    "spanId": span_id,
    "name": name,
    "kind": 3 if parent else 2,
    "startTimeUnixNano": start,
    "endTimeUnixNano": end,
    "status": {"code": 2, "message": "gateway rejected payment"} if status == "error" else {"code": 1},
    "events": json.loads(events),
}
if parent:
    span["parentSpanId"] = parent
print(json.dumps({"resourceSpans": [{"resource": {"attributes": [
    {"key": "service.name", "value": {"stringValue": service}}
]}, "scopeSpans": [{"scope": {"name": "hosted-trace-smoke", "version": "1.0.0"}, "spans": [span]}]}]}))
PY
)"
  code="$(curl -sS -o "${TMP_DIR}/export.txt" -w '%{http_code}' \
    -X POST "${DUCKPARQ_URL}/v1/traces" \
    -H 'Content-Type: application/json' \
    -H "Authorization: Bearer ${DUCKPARQ_INGEST_TOKEN}" \
    --data "$payload")"
  if [[ "$code" != 2* ]]; then
    echo "trace export for ${service} failed with HTTP ${code}: $(cat "${TMP_DIR}/export.txt")" >&2
    exit 1
  fi
}

CHILD_EVENTS="$(python3 - "$((NOW_NS + 125000000))" <<'PY'
import json, sys
print(json.dumps([{"timeUnixNano": sys.argv[1], "name": "exception", "attributes": [
    {"key": "exception.type", "value": {"stringValue": "GatewayRejected"}},
    {"key": "exception.message", "value": {"stringValue": "gateway rejected payment"}},
]}]))
PY
)"

# Child is intentionally exported first so this catches split-batch parent reconstruction.
post_span "$CHILD_SERVICE" "$CHILD_SPAN_ID" "$ROOT_SPAN_ID" \
  "payments.charge" "$CHILD_START_NS" "$CHILD_END_NS" error "$CHILD_EVENTS"
post_span "$ROOT_SERVICE" "$ROOT_SPAN_ID" "" \
  "POST /hosted-smoke/checkout" "$NOW_NS" "$END_NS" ok "[]"

deadline=$((SECONDS + ${SMOKE_TIMEOUT_SECONDS:-150}))
while true; do
  detail="$(curl -sS -b "$COOKIE_JAR" "${DUCKPARQ_URL}/api/v1/traces/${TRACE_ID}?limit=100" || true)"
  if python3 - "$detail" "$TRACE_ID" "$ROOT_SERVICE" "$CHILD_SERVICE" "$ROOT_SPAN_ID" "$CHILD_SPAN_ID" <<'PY'
import json, sys
try:
    detail = json.loads(sys.argv[1])
except json.JSONDecodeError:
    raise SystemExit(1)
trace_id, root_service, child_service, root_id, child_id = sys.argv[2:]
if detail.get("trace_id") != trace_id or detail.get("count") != 2:
    raise SystemExit(1)
summary = detail.get("summary") or {}
if summary.get("span_count") != 2 or summary.get("service_count") != 2 or summary.get("error_count") != 1 or summary.get("elapsed_ms") != 250:
    raise SystemExit(1)
spans = {span.get("service_name"): span for span in detail.get("spans") or []}
root, child = spans.get(root_service), spans.get(child_service)
if not root or not child or root.get("span_id") != root_id or child.get("span_id") != child_id:
    raise SystemExit(1)
if child.get("parent_span_id") != root_id or child.get("status_code") != "ERROR":
    raise SystemExit(1)
if not any(event.get("name") == "exception" for event in child.get("events") or []):
    raise SystemExit(1)
PY
  then
    break
  fi
  if (( SECONDS >= deadline )); then
    echo "timed out waiting for hosted trace ${TRACE_ID}; last response: ${detail}" >&2
    exit 1
  fi
  sleep 3
done

APP_LINK="${DUCKPARQ_URL}/traces?service=$(python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))' "$CHILD_SERVICE")&trace_id=${TRACE_ID}"
echo "Hosted trace verified: ${TRACE_ID}"
echo "Root service: ${ROOT_SERVICE}"
echo "Failed child service: ${CHILD_SERVICE}"
echo "App link: ${APP_LINK}"
