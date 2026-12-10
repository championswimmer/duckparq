FROM otel/opentelemetry-collector-contrib:0.120.0 AS otel

FROM alpine:3.21

RUN apk add --no-cache ca-certificates wget

COPY --from=otel /otelcol-contrib /otelcol-contrib
COPY otel-collector-config.yaml /etc/otelcol-contrib/config.yaml
COPY otel-collector-config.public.yaml /etc/otelcol-contrib/config.public.yaml
COPY entrypoint.sh /entrypoint.sh
RUN chmod 0755 /entrypoint.sh

USER 10001

EXPOSE 4317 4318 8125/udp 8126 13133

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:13133/"]

ENTRYPOINT ["/entrypoint.sh"]
