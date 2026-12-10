# Stage 1: Build React + uPlot frontend
FROM oven/bun:1 AS ui-builder
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run typecheck && bun run build

# Stage 2: Build Go backend with CGO enabled for embedded DuckDB
FROM golang:1.26-bookworm AS go-builder
RUN apt-get update && apt-get install -y --no-install-recommends build-essential \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=1 go build -o /out/duckparq ./cmd/duckparq
RUN DUCKPARQ_DUCKDB_EXTENSION_DIR=/out/extensions /out/duckparq -install-extensions

# Stage 3: Minimal runtime
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libstdc++6 \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=go-builder /out/duckparq /app/duckparq
COPY --from=go-builder /out/extensions /app/extensions
COPY --from=ui-builder /src/web/dist /app/web/dist

ENV DUCKPARQ_HTTP_ADDR=:8080
ENV DUCKPARQ_STATIC_DIR=/app/web/dist
ENV DUCKPARQ_DB_PATH=/app/data/duckparq.duckdb
ENV DUCKPARQ_DUCKDB_EXTENSION_DIR=/app/extensions
ENV DUCKPARQ_RETENTION=720h
ENV DUCKPARQ_FLUSH_INTERVAL=1m

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 CMD ["/app/duckparq", "-healthcheck"]

CMD ["/app/duckparq"]
