#!/bin/sh
set -eu

default_config="/etc/otelcol-contrib/config.yaml"
if [ -n "${OTEL_COLLECTOR_CONFIG:-}" ]; then
  default_config="${OTEL_COLLECTOR_CONFIG}"
elif [ -n "${OTEL_COLLECTOR_BEARER_TOKEN:-}" ]; then
  default_config="/etc/otelcol-contrib/config.public.yaml"
fi

has_config=0
for arg in "$@"; do
  case "$arg" in
    --config|--config=*)
      has_config=1
      break
      ;;
  esac
done

case "${1:-}" in
  components|featuregate|completion|help|--help|-h|--version|-v)
    exec /otelcol-contrib "$@"
    ;;
  validate)
    if [ "$has_config" -eq 1 ]; then
      exec /otelcol-contrib "$@"
    fi
    exec /otelcol-contrib "$@" "--config=${default_config}"
    ;;
  *)
    if [ "$has_config" -eq 1 ]; then
      exec /otelcol-contrib "$@"
    fi
    exec /otelcol-contrib "--config=${default_config}" "$@"
    ;;
esac
