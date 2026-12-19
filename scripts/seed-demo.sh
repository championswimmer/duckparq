#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

export DUCKPARQ_DB_PATH="${DUCKPARQ_DB_PATH:-./data/demo/duckparq.duckdb}"
export DUCKPARQ_ADMIN_PASSWORD="${DUCKPARQ_ADMIN_PASSWORD:-duckparq}"
DEMO_HOURS="${DEMO_HOURS:-12}"

# Ensure demo seeding never reads or writes any S3 bucket.
unset DUCKPARQ_S3_ENDPOINT DUCKPARQ_S3_BUCKET DUCKPARQ_S3_REGION \
  DUCKPARQ_S3_ACCESS_KEY_ID DUCKPARQ_S3_SECRET_ACCESS_KEY DUCKPARQ_S3_PREFIX \
  DUCKPARQ_S3_FORCE_PATH_STYLE \
  AWS_ENDPOINT_URL AWS_S3_BUCKET AWS_REGION AWS_DEFAULT_REGION \
  AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY \
  ENDPOINT BUCKET REGION ACCESS_KEY_ID SECRET_ACCESS_KEY

if [[ -x "${ROOT_DIR}/bin/duckparq" ]]; then
  "${ROOT_DIR}/bin/duckparq" -seed-demo -demo-hours="${DEMO_HOURS}"
else
  go run ./cmd/duckparq -seed-demo -demo-hours="${DEMO_HOURS}"
fi

echo
echo "Demo database seeded at: $(dirname "${DUCKPARQ_DB_PATH}")"
echo "Run the demo server locally with:"
echo "  DUCKPARQ_DB_PATH=${DUCKPARQ_DB_PATH} DUCKPARQ_ADMIN_PASSWORD=${DUCKPARQ_ADMIN_PASSWORD} go run ./cmd/duckparq -demo"
