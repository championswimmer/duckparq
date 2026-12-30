# duckparq Architecture

`duckparq` is intentionally scoped for 2–3 side projects running on a single modest host (e.g., Railway). It optimizes for **zero external database dependencies**, **predictable memory**, and **object-storage economics** using embedded DuckDB + DuckLake.

## 1. Ingestion Layer (`collector/` & `internal/ingest/`)

The Go server requires a named ingest key (`dpq_`) for both direct HTTP requests and collector exports. The collector sends the key as a bearer token when forwarding batches over OTLP/HTTP.

- **Optional OTel Collector (`otel/opentelemetry-collector-contrib`)** runs three receivers.
  - `otlp` receiver on `:4317` (gRPC) and `:4318` (HTTP)
  - `datadog` receiver on `:8126` for traces and metrics. Send Datadog logs directly to the Go server.
  - `statsd` receiver on `:8125` (DogStatsD metrics with tag parsing)
- **Native Datadog HTTP intake (`internal/ingest/datadog_{logs,metrics,traces}.go`)** accepts Datadog Agent, `dd-trace`, and HTTP log/metric shippers directly over HTTP (default `:8080`) using `DD-API-KEY` (or `dd-api-key` query / `/v1/input/{apiKey}`).
  - `GET /api/v1/validate`, `GET /info`
  - `POST` or `PUT` on `/v0.4/traces` and `/v0.3/traces` (MsgPack + JSON, 64-bit & 128-bit `_dd.p.tid` trace IDs)
  - `POST /api/v2/series`, `POST /api/v1/series`, `POST /api/v1/distribution_points`, `POST /api/v1/sketches`
  - `POST /api/v2/logs`, `POST /v1/input`, `POST /v1/input/{apiKey}` (JSON, NDJSON, plain text, trace correlation)
- **OTLP HTTP Receiver (`internal/ingest/otlp_handler.go`)**: Accepts `/v1/traces`, `/v1/metrics`, and `/v1/logs` and pushes decoded records into the in-memory buffer.

## 2. In-Memory Buffer (`internal/ingest/buffer.go`)

- **In-memory buffer.** Handlers enqueue records without waiting for storage. A background worker flushes on a timer (`flush_interval`, default `1m`) or batch threshold (`flush_max_batch`, default `5000`). If a batch would exceed `buffer_max_records` (default `100000`), the server rejects it with HTTP 429 and a `Retry-After` header. These, plus retention, compaction, and session TTL, are runtime settings stored in the `app_settings` table of the SQLite metadata DB (`internal/settings`); the admin edits them under **Config → Settings** and they apply without a restart.
- **Direct DuckLake Appends**: Each buffer flush writes batches directly into the partitioned DuckLake tables (`lake.spans`, `lake.metrics`, `lake.logs`) inside a single transaction using `duckdb.NewAppender`.

## 3. DuckLake Lakehouse Storage (`internal/storage/ducklake.go`, `internal/storage/engine.go`, `internal/storage/s3.go`)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../assets/architecture/duckparq-storage-architecture-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="../assets/architecture/duckparq-storage-architecture-light.png" />
    <img alt="duckparq storage and data architecture diagram showing typed DuckDB tables, columnar ZSTD Parquet layout, catalog.ducklake zero-LIST pruning, and hourly/daily compaction" src="../assets/architecture/duckparq-storage-architecture-light.png" width="100%" />
  </picture>
</p>

`duckparq` uses DuckDB's **DuckLake** extension (`duckdb-go/v2 v2.20001.0` / DuckDB `v2.0.1`) as its sole storage engine:

- **Embedded Local Catalog + `DATA_PATH`**:
  - On startup, `DuckLakeEngine` creates the S3 `httpfs` secret (`BuildS3SecretSQL`, if S3 is configured) before attaching the catalog:
    ```sql
    ATTACH 'ducklake:<catalogPath>' AS lake (DATA_PATH '<dataPath>', DATA_INLINING_ROW_LIMIT 0)
    ```
  - `DUCKPARQ_DUCKLAKE_CATALOG_PATH` defaults to `catalog.ducklake` alongside `DUCKPARQ_DB_PATH` (or `:memory:` for ephemeral test instances).
  - When S3 is configured (`DUCKPARQ_S3_*`, `AWS_*`, or Railway Bucket vars), `DATA_PATH` is automatically `s3://<bucket>/<prefix>/` (or `s3://<bucket>/` when prefix is empty). Without S3, `DATA_PATH` defaults to `DUCKPARQ_DUCKLAKE_DATA_PATH` (`<dir(catalogPath)>/ducklake_data`).
  - `DATA_INLINING_ROW_LIMIT 0` ensures every flush writes Parquet files directly to `DATA_PATH` instead of inlining small batches inside the catalog database.
- **Daily Partitioning & Object Layout**:
  - Each table is partitioned by UTC day (`ALTER TABLE lake.<table> SET PARTITIONED BY (year(ts), month(ts), day(ts))` on `start_time` for `spans` and `timestamp` for `metrics` and `logs`), which is idempotent across restarts.
  - DuckLake writes ZSTD Parquet files at:
    ```
    <dataPath>/main/<table>/year=YYYY/month=M/day=D/ducklake-<uuid>.parquet
    ```
    Examples:
    - `s3://my-bucket/telemetry/main/spans/year=2026/month=12/day=10/ducklake-019b....parquet`
    - `s3://my-bucket/telemetry/main/metrics/year=2026/month=12/day=10/ducklake-019b....parquet`
    - `s3://my-bucket/telemetry/main/logs/year=2026/month=12/day=10/ducklake-019b....parquet`
- **Zero-`LIST` Catalog Pruning**:
  - Because `catalog.ducklake` tracks every active Parquet file path, partition boundary, and column min/max metadata locally, time-range and service queries resolve exact object keys from local metadata and issue **zero S3 `LIST` calls**. Only matching day Parquet files are fetched via `GET` / byte-range requests.
- **Provider Support**: Works identically with Railway Buckets (Tigris), Cloudflare R2, AWS S3, and local MinIO.

### Durable service last-seen index

Unbounded `GET /api/v1/services` reads a compact
`catalog.ducklake.service-index.json` snapshot instead of scanning telemetry.
The JSON is replaced atomically after a successful telemetry commit and records
the current DuckLake catalog snapshot generation, so a crash between the
telemetry and index writes is detected on reopen. A missing or stale snapshot
is rebuilt asynchronously with one coalesced full scan; requests continue with
the exact SQL result while it rebuilds. The index is a rebuildable cache, not
the source of truth, and catalog restores therefore trigger a rebuild if the
companion file is absent. Retention invalidates it before deletion and rebuilds
it before the maintenance catalog backup.

Every successful flush merges only the batch maxima, including late and
out-of-order arrivals. Exact service and tag selectors, tag-only services with
null `lastSeen`, and bounded time queries retain the existing semantics. Any
start or end bound continues to use the exact time-pruned SQL query.

## 4. Compaction, Daily Maintenance & Catalog Backup

Every hour by default (`compaction_interval`, `1h` aligned to UTC, skipping midnight UTC which is reserved for daily maintenance), `RunCompaction` performs a bounded merge-only pass:

1. It reads active file counts and sizes from `ducklake_list_files` without an
   object-store `LIST`.
2. Tables with fewer than 8 small files skip the pass. Inputs are limited to
   files below 64 MiB and each call considers at most 64 candidate files.
3. `ducklake_merge_adjacent_files` runs with exclusive engine admission so it
   cannot overlap reads, flushes, or daily maintenance. Failed or timed-out
   passes retry with exponential backoff from 30 seconds to 30 minutes.
4. Diagnostics and logs expose queue wait, elapsed time, input/output file
   counts, bytes, and the last successful pass.

The interval, count trigger, input size ceiling, and per-table bound are
configurable. Set the interval to `6h` or `12h` to favor lower write amplification, or
`0` to disable periodic compaction. Daily maintenance is still responsible for
full retention, cleanup, and catalog backup.

### Daily maintenance (`RunMaintenance`)

A background scheduler triggers `DuckLakeEngine.RunMaintenance` once daily (at `00:30 UTC` via `DefaultMaintenanceOffset = 30 * time.Minute`):

1. **Retention Pruning**: If the `retention` setting is `> 0` (default `720h` = 30 days; `0` disables pruning), deletes rows older than `now - retention` from `lake.spans`, `lake.metrics`, and `lake.logs`. Whole-day deletes drop entire Parquet file references directly without creating delete files; partial-day deletes write `*-delete.parquet` sidecars.
2. **Delete-File Rewrite**: Calls `CALL ducklake_rewrite_data_files('lake', delete_threshold => 0.0)` when partial-day delete files were produced so obsolete rows are physically rewritten out.
3. **Compaction**: Calls `CALL ducklake_merge_adjacent_files('lake')` to merge small flush files within partitions into larger query-friendly Parquet files.
4. **Snapshot Expiration**: Calls `CALL ducklake_expire_snapshots('lake', older_than => TIMESTAMP '...')` (default 24h snapshot age) to retire old metadata snapshots.
5. **Physical File Cleanup**: Calls `CALL ducklake_cleanup_old_files('lake', cleanup_all => true)` to physically remove orphaned/expired Parquet files (on S3, issued as batch `POST /<bucket>?delete=` XML requests).
6. **Consistent S3 Catalog Backup**: Holding the engine mutex, `DuckLakeEngine` runs `DETACH lake`, copies `catalog.ducklake` to a temporary snapshot file, immediately re-`ATTACH`es `lake`, and uploads the snapshot to `<prefix>/_catalog/catalog.ducklake` via `CatalogBackupStore`. Restoring that file onto a fresh volume recovers all surviving data without S3 `LIST` scans.

## 5. Build-Time Extension Bundling

- In `Dockerfile`, the `go-builder` stage runs:
  ```sh
  DUCKPARQ_DUCKDB_EXTENSION_DIR=/out/extensions /out/duckparq -install-extensions
  ```
  pre-installing and verifying `httpfs` and `ducklake` for the exact target architecture and pinned DuckDB version (`duckdb-go/v2 v2.20001.0` / DuckDB `v2.0.1`).
- The runtime stage copies `/out/extensions` to `/app/extensions` and sets `DUCKPARQ_DUCKDB_EXTENSION_DIR=/app/extensions`.
- At runtime, `DuckLakeEngine` sets `extension_directory` and loads `httpfs` and `ducklake` directly from disk (`LOAD`), working even with `autoinstall_known_extensions=false` and zero outbound extension downloads.

## 6. Query API & Frontend (`internal/query/`, `web/`)

- **Query API (`/api/v1/*`)**: Exposes health, service list, trace search, metric time-series, and log queries.
- **Frontend (`web/`)**: React + TypeScript + Tailwind CSS + **uPlot** (`uplot`). Columnar JSON responses map cleanly to uPlot's `[timestamps[], series1[], ...]` data model so rendering tens of thousands of points stays at 60fps.

### Performance diagnostics

Authenticated read requests emit one structured timing log with fixed,
low-cardinality `operation`, `outcome`, and `auth` values. Service discovery
records authentication, parameter parsing, registry snapshot, engine admission,
DuckDB connection acquisition, SQL execution, row consumption, result merge and
response encoding. Engine-lock waiting and SQL execution are separate stages.
Timing logs never include credentials, paths with parameters, service names,
query strings, result data, error messages or raw SQL.

Authenticated `GET /api/v1/stats` includes cumulative `database/sql` pool
counters for the metadata and DuckDB pools, split into `gauges` (open/in-use/idle)
and cumulative counters. It also reports buffer flush totals
and separate DuckLake flush, service-discovery and maintenance admission/lock
ownership counters, plus service-index validity, generation, size, rebuild
counts and in-progress state. Pool counters remain point-in-time/cumulative diagnostics;
they are not request duration estimates. The unauthenticated health endpoint
does not expose these diagnostics.

### Memory telemetry

The server emits a single-line JSON `memory_snapshot` event to stdout at startup,
once per minute, and before and after compaction and daily maintenance. Each event
includes Go heap, stack, GC and goroutine statistics; ingest buffer counters; and
DuckDB memory by tag, external file cache, temporary files, memory limit and thread
count. DuckDB metadata reads have a three-second timeout and failures are logged
without interrupting the server.

On Railway, RailQL can read the JSON fields directly and chart numeric values:

```sh
railway observability query 'logs{service=duckparq @event=memory_snapshot}' \
  -p duckparq -e production --since 1h --limit 20 \
  --columns timestamp,message,attributes --json

railway observability query \
  'logs{service=duckparq @event=memory_snapshot} rollup last(@duckdb_memory_bytes)' \
  -p duckparq -e production --since 1h --step 1m --json
```

The reproducible mock-S3 benchmark uses 100 alternating-service, one-minute
batches in one UTC day (300 Parquet objects), simulated network latency and a
larger-history variant. Valid-index reopen and warm discovery perform zero
telemetry GETs; bounded discovery still reads only the exact day objects. It
reports cold, warm, concurrent dashboard, and flush
samples, p50/p95, allocations, transferred bytes, total unique GET objects and
LIST prefixes, and GET/HEAD/LIST/PUT/multipart request counts without embedding
performance thresholds in CI. Benchmark-wide uniqueness is a total, not a
per-iteration average:

```sh
go test ./internal/storage \
  -run '^$' \
  -bench 'BenchmarkDuckLakeS3(ServiceDiscovery|Flush)$' \
  -benchmem
```

### Agent access (MCP)

Local AI agents query the same API through a read-only MCP server (`internal/mcp`, mounted at `/mcp`, or the stdio proxy `cmd/duckparq-mcp`). They authenticate with revocable agent keys (`dpqa_...`, SQLite `agent_keys` table; there are no env-based keys) that `RequireReadAuth` accepts only for `GET` query routes and `POST /api/v1/query`. See [mcp.md](mcp.md).

### Service tags

The Services page lets an admin tag an exact service name, including one that has yet to send data. The registry lives in the auth SQLite database (`DUCKPARQ_AUTH_DB_PATH`). Back up this file separately to retain tags and auth state when replacing the volume.

- `PUT /api/v1/service-tags` replaces the service's tags. For example, send `{"service":"backend/api","tags":{"project":"onepixel","lang":"go"}}`. An empty tags object clears the service. It can also atomically set one axis with `{"service":"backend/api","axis":"lang","value":"go"}` or remove one axis with a `null` value, preserving every other axis. The registry allows five axes and twenty distinct values per axis.
- `GET /api/v1/tags` returns dropdown choices such as `{"axes":{"lang":["go"],"project":["onepixel"]}}`.
- `GET /api/v1/services` returns sorted names in `services` and matching `{name,lastSeen,tags}` records in `serviceDetails`. A pre-tagged service has a null `lastSeen`. With a start or end time, discovery includes services observed within that range.
- The services, traces, metrics and logs endpoints accept repeated filters such as `?tag=project:onepixel&tag=lang:go`. All tags and any exact `service` parameter must match. DuckLake receives the resolved names as bound parameters, so edits apply to historical telemetry immediately.

### Widget aggregation

Authenticated clients send a JSON query to `POST /api/v1/query`. For example, a latency chart can request p95 span duration per route for a tagged project.

```json
{
  "signal": "spans",
  "name": "GET /{code}",
  "agg": "p95",
  "field": "duration_ms",
  "group_by": "http.route",
  "filters": [{"key": "http.request.method", "eq": "GET"}],
  "tags": {"project": "onepixel"},
  "range": "1h",
  "shape": "timeseries"
}
```

| Parameter | Behavior |
| --- | --- |
| `signal`, `name` | `metrics` and `spans` match the exact name. For `logs`, the text matches a literal body substring, exact event name, or exact severity. Omitting the name includes the whole signal. |
| `agg`, `field` | All signals support `count` and per-second `rate`. Metrics use `value` and spans use `duration_ms` for `sum`, `avg`, `min` and `max`. Spans also support continuous `p50`, `p95` and `p99`. The field can be inferred from the signal. |
| `filters`, `tags` | Up to three attribute equalities and all service tags must match. Dotted keys identify a single attribute. An unknown tag filter gives an empty result. |
| `group_by` | Omit to aggregate all matches, or specify `service_name`, an attribute key, or `tag:<axis>` for an existing axis. Missing tag values appear as `(untagged)` and missing attribute values as `(missing)`. |
| `range` | `1h`, `6h`, `24h`, `7d`, or an object with `start` and `end` in RFC3339 or integer Unix seconds. Ranges include the start and exclude the end. |

Metric rates sum the sample contributions and divide by elapsed seconds. Span and log rates count events per second. For a monotonic cumulative metric, both `sum` and `rate` use the increase since the previous sample from the same service, metric, scope, unit and attribute set. A reset contributes zero. The query looks back one additional range for a predecessor. Without one, the first sample establishes the baseline. Gauges and delta sums contribute their recorded values directly.

The metric explorer additionally supports reset-aware `cumulative_increase`,
`delta_total`, `gauge_level`, and `throughput` operations with exact type and
unit selectors. Their counter identity, reset, duplicate, lookback, and result
unit rules are documented in [Structured metric operations](metrics-api.md).

| `shape` | Response |
| --- | --- |
| `timeseries` (default) | `{"timestamps":[...],"series":[{"name":"...","values":[...]}],"truncated":false}`. Shared Unix-second timestamps start at the range boundary. The server chooses a whole-second step for up to 100 buckets. Missing buckets are null. Series are ranked by total contribution across the range. |
| `top` | `{"rows":[{"name":"...","value":42}],"truncated":false}`. Each group is aggregated over the entire range, ordered by that aggregate. |
| `single` | `{"value":42,"previous":30,"delta":12}`. Both periods use the same aggregation and filters. The previous period has equal duration and ends at the current start. The delta is the signed change in the original unit (`value - previous`). Missing periods and unavailable deltas are null. Omit `group_by`. |

Grouped results retain at most ten groups, breaking ties by name. `truncated` indicates additional groups were dropped. Empty chart and table results contain empty arrays. The 10-second deadline includes waiting for the embedded engine. Exceeding 100,000 matching input rows (including lookback and comparison periods) returns HTTP 422. A timeout returns HTTP 504. DuckLake receives bound time, service, attribute-path and value parameters.

The editor can discover up to 100 sorted names or keys from the last seven days. Both endpoints accept repeated `tag=axis:value` parameters.

- `GET /api/v1/query/names?signal=metrics` returns `{"names":[...]}`. Log suggestions use event names, falling back to severity.
- `GET /api/v1/query/attributes?signal=metrics&name=requests` returns `{"attributes":[...]}`. Supplying only `name` searches all three signals.

For the storage integration test, set `DUCKPARQ_TEST_MINIO_ENDPOINT` to a disposable MinIO instance with the default test credentials and a `duckparq-query-test` bucket. Running `go test -count=1 ./internal/query -run TestWidgetQueries` exercises the same assertions on local disk and on Parquet in that bucket.

### Saved dashboards and widgets

Dashboards are global and require an authenticated session. Their layouts, tag filters and widget queries share the auth SQLite database. Back up that file to preserve dashboards when replacing the volume.

| Request | Behavior |
| --- | --- |
| `GET /api/v1/dashboards` | Returns `{"dashboards":[...]}` in position order. |
| `POST /api/v1/dashboards` | Creates a dashboard from `name`, optional `tags`, and optional `default_range` (defaults to `1h`). |
| `GET /api/v1/dashboards/{id}` | Returns the dashboard with its ordered `widgets` array. |
| `PUT /api/v1/dashboards/{id}` | Replaces the name, tags and default range. |
| `DELETE /api/v1/dashboards/{id}` | Deletes the dashboard and its widgets. |
| `POST /api/v1/dashboards/{id}/widgets` | Appends a widget from `title`, `kind`, `width` and `query`. |
| `PUT /api/v1/widgets/{id}` | Replaces the widget definition and retains its position. |
| `DELETE /api/v1/widgets/{id}` | Removes the widget. |
| `PUT /api/v1/dashboards/{id}/order` | Accepts a JSON array containing every widget ID on this dashboard exactly once, in the desired order. The update is atomic. |

The server assigns numeric IDs, positions and UTC timestamps. Creates return the new object with HTTP 201, updates return the object with HTTP 200, and deletes and reorders return HTTP 204. SQLite enforces a maximum of 50 dashboards and 20 widgets on each dashboard through the insert statements.

Widget queries use the aggregation spec above. The widget kind supplies the query shape when omitted. A `line` uses `timeseries`, a `stat` uses `single`, and a `table` uses `top`. Widths are `third`, `half` and `full` (two, three or six columns). For example, this stat counts spans over six hours.

```json
{"title":"Requests","kind":"stat","width":"third","query":{"signal":"spans","agg":"count","range":"6h","tags":{"role":"api"}}}
```

Each returned widget includes the saved `query` and an `effective_tags` map. To render the widget, copy its query, set `tags` to `effective_tags`, and submit it to `POST /api/v1/query`. The map combines dashboard and widget filters with the widget value taking precedence for a shared axis. For instance, a dashboard filtered to `project:shop, role:web` and a widget pinned to `role:api` queries `project:shop, role:api`. Filters can name future tags. The query endpoint resolves service membership on each request, so retagging changes results over existing telemetry.
