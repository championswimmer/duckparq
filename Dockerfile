# Stage 1: Build React + uPlot frontend
FROM oven/bun:1 AS ui-builder
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run typecheck && bun run build

# Stage 2: Build Go backend
# Note: When duckdb-go is enabled in Phase 1, switch CGO_ENABLED=1 and install
# build-essential (gcc/g++) in this stage.
FROM golang:1.26 AS go-builder
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -o /out/duckparq ./cmd/duckparq

# Stage 3: Minimal runtime
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=go-builder /out/duckparq /app/duckparq
COPY --from=ui-builder /src/web/dist /app/web/dist

ENV DUCKPARQ_HTTP_ADDR=:8080
ENV DUCKPARQ_STATIC_DIR=/app/web/dist
ENV DUCKPARQ_DB_PATH=/app/data/duckparq.duckdb

EXPOSE 8080
VOLUME ["/app/data"]

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 CMD ["/app/duckparq", "-healthcheck"]

CMD ["/app/duckparq"]
