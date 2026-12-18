# Structured metric operations

## Metric discovery

`GET /api/v1/metrics/discover` is an authenticated, bounded metadata index for
the metric explorer. It requires an explicit absolute time range:

```http
GET /api/v1/metrics/discover?start=2026-12-11T05:00:00Z&end=2026-12-11T06:00:00Z&q=http%20request&service=orders&tag=environment:prod&metric_type=cumulative_counter&unit=request
Authorization: Bearer <session-token>
```

`start` and `end` accept RFC3339 timestamps or integer Unix seconds. The start
is inclusive and the end is exclusive. Both timestamps are required because
this keeps the DuckLake scan narrow enough for daily partition pruning; do not
use an implicit "now" or preset range. Unix timestamps are interpreted as UTC.

Selectors use the same metric field names as `POST /api/v1/query`:

| Parameter | Meaning |
| --- | --- |
| `name` | Exact metric name; mutually exclusive with `prefix`. |
| `prefix` | Name prefix. `name_prefix` is accepted as an alias. |
| `q` | Fuzzy word search over metric names (see below). `search` is accepted as an alias. |
| `service` | Exact service name. |
| `tag` | Repeatable global service tag filter in `axis:value` form. Multiple axes are ANDed. |
| `metric_type` | `gauge`, `rate`, `sum`, `delta_counter`, `cumulative_counter`, `histogram`, `exponential_histogram`, or `summary`. `type` is accepted as an alias. |
| `unit` | Exact unit, including an explicitly empty unit (`unit=`). `metric_unit` is accepted as an alias. |
| `aggregation_temporality` | Exact `DELTA` or `CUMULATIVE`. `temporality` is accepted as an alias. |
| `monotonic` | Exact `true` or `false`. |
| `limit` | Page size from 1 through 100 (default 100). |
| `cursor` | Opaque `next_cursor` value from the previous page. |

### Fuzzy search

`q` takes loose, whitespace-separated words, in the style of Datadog and
SigNoz. The raw string is trimmed, lowercased and split on runs of Unicode
whitespace; empty and duplicate words are dropped. A metric name matches when
**every** word is a case-insensitive **substring** of the name, in any order.
Words are not split on `.`, `_`, `-`, `/` or `:`, so `server.req` is matched
literally. An empty or whitespace-only `q` applies no filter.

| `q` | `http.server.request` | `http.client.request.duration` | `rpc.server.duration` |
| --- | --- | --- | --- |
| `http request` | match | match | no |
| `HTTP Req` | match | match | no |
| `request http` | match | match | no |
| `server` | match | no | match |
| `server.req` | match | no | no |
| `http.request` | no | no | no |

Each word must use the metric-name character set, there may be at most 8
distinct words, and `q` is at most 512 bytes; otherwise the endpoint returns
400. `q` is ANDed with every other selector, including `prefix` and `name`
(`name` and `prefix` stay mutually exclusive). If both `q` and `search` are
present they must agree. Matching is pushed into the DuckLake query, so it
narrows the scanned rows before the row limit applies. Results keep the stable
lexicographic order and cursor; relevance ranking is left to clients.

A request for repeated global tags such as
`tag=environment:prod&tag=region:us-east` resolves services before querying
DuckLake. If no service matches, the endpoint returns `{"metrics":[]}` rather
than treating an empty service set as unrestricted.

The response separates incompatible stored shapes, even when they share a
name. `kind` is the canonical metric kind used by explorer operations and
`type` is the stored type:

```json
{
  "metrics": [
    {
      "kind": "cumulative_counter",
      "type": "sum",
      "name": "http.requests",
      "unit": "request",
      "temporality": "CUMULATIVE",
      "monotonic": true,
      "services": ["orders"],
      "last_seen": "2026-12-11T05:59:42.000000Z",
      "dimension_keys": ["http.method", "region"],
      "dimension_values": {
        "http.method": ["GET", "POST"],
        "region": ["us-east"]
      },
      "valid_operations": [
        "cumulative_increase",
        "throughput"
      ],
      "truncated": false
    }
  ],
  "next_cursor": "eyJuYW1lIjoiaHR0cC5yZXF1ZXN0cyIsImtpbmQiOiJjdW11bGF0aXZlX2NvdW50ZXIiLCJ0eXBlIjoic3VtIiwidW5pdCI6InJlcXVlc3QiLCJ0ZW1wb3JhbGl0eSI6IkNVTVVMQVRJVkUiLCJtb25vdG9uaWMiOnRydWV9"
}
```

Ordering is stable by name, kind, stored type, unit, temporality, and
monotonicity. Follow `next_cursor` until it is absent to get past the old
100-name ceiling. A cursor is opaque and must not be decoded or modified.

Ordinary metric attributes are dimensions. Generated
`histogram.count`/`sum`/`min`/`max`, `summary.count`/`sum`, summary quantiles,
and the internal Datadog rate marker are not dimensions. The response keeps at
most 32 lexicographically stable dimension keys and 20 values per key, and at
most 100 services per metadata record. If that bound is reached, `truncated`
is true and `dimensions_truncated` and/or `services_truncated` identifies what
was abbreviated. These bounds also prevent high-cardinality attributes from
turning discovery into an unbounded export.

`valid_operations` is derived from the stored rows:

- gauge: `gauge_level`
- monotonic `DELTA` sum: `delta_total`, `throughput`
- monotonic `CUMULATIVE` sum: `cumulative_increase`, `throughput`
- Datadog rate: `throughput`
- binned histogram: `observation_count`, `weighted_mean` when every matching
  population supplies a sum, and `histogram_p50`/`p95`/`p99`
- historical summary or histogram without retained bins:
  `observation_count` and `weighted_mean` only when sums exist

Discovery never advertises a percentile for a summary-only source or a
population whose positive count has no valid retained bins.

### Errors, null gaps, and series truncation

An invalid selector or cursor is actionable and returns HTTP 400:

```json
{"error":"delta_counter requires DELTA temporality"}
```

An unbounded source can be rejected with HTTP 422:

```json
{"error":"query exceeds 100000 matching rows; narrow the range or filters"}
```

The endpoint has an approximately ten-second cancellation deadline and
returns HTTP 504 with advice to narrow the range or selectors.

Discovery pagination is separate from the series bound on query results.
`POST /api/v1/query` retains a maximum of ten ranked series and reports
`"truncated":true` when more exist. Time-series buckets with no measurement
remain explicit `null` gaps; a measured zero remains numeric:

```json
{
  "timestamps": [1796972400, 1796972460, 1796972520],
  "series": [
    {"name": "orders", "values": [12.0, null, 0.0]}
  ],
  "truncated": true,
  "notices": []
}
```

If a requested weighted mean or percentile is unavailable, its values remain
`null` and the response's `notices` explain whether sums, bins, or bounded
range evidence are missing. Clients should display the notice rather than
fabricating an estimate.

## Explorer query examples

`POST /api/v1/query` supports explicit metric operations without changing the
meaning of saved queries that use `agg`. Metric operations require an exact
`name`, `metric_type`, and `unit`; an empty unit is valid and is represented as
`"unit":""`. `type` and `metric_unit` are accepted as aliases for
`metric_type` and `unit`.

The selector can use stored OTLP types (`gauge` or `sum`) or the unambiguous
explorer types `delta_counter`, `cumulative_counter`, and `rate`. For a stored
`sum`, set `aggregation_temporality` to `DELTA` or `CUMULATIVE`.
`aggregation_temporality` may be shortened to `temporality`. If the
optional `monotonic` selector is present, counter operations require it to be
true. This prevents a name shared by seconds and bytes, or by counters with
different temporalities, from being combined.

```json
{
  "signal": "metrics",
  "name": "http.requests",
  "operation": "throughput",
  "metric_type": "cumulative_counter",
  "unit": "request",
  "range": "1h",
  "shape": "timeseries"
}
```

## Operations

| `operation` | Input | Result |
| --- | --- | --- |
| `gauge_level` | `gauge` (excluding Datadog `rate` points) | The latest value from each underlying stream in the interval, summed across streams after grouping. The result unit is the selected unit. |
| `delta_total` | A monotonic `DELTA` sum (`delta_counter`) | Sum of recorded event counts in the interval. The result unit is the selected unit. |
| `cumulative_increase` | A monotonic `CUMULATIVE` sum (`cumulative_counter`) | Sum of reset-aware per-stream increases. The result unit is the selected unit. |
| `throughput` | A delta counter, cumulative counter, or Datadog `rate` | Counter increases or event sums divided by the actual interval width; Datadog `rate` values are already per-second. Counter results are `<unit>/second`; a Datadog rate retains its supplied per-second unit. |
| `observation_count` | `histogram`, `exponential_histogram`, or `summary` | Number of observations represented by matching interval populations. |
| `weighted_mean` | `histogram`, `exponential_histogram`, or `summary` | Sum of producer-reported population sums divided by the merged observation count. |
| `histogram_p50` | A binned `histogram` or `exponential_histogram` | Estimated 50th percentile after merging weighted populations. |
| `histogram_p95` | A binned `histogram` or `exponential_histogram` | Estimated 95th percentile after merging weighted populations. |
| `histogram_p99` | A binned `histogram` or `exponential_histogram` | Estimated 99th percentile after merging weighted populations. |

For time series, each bucket uses its actual width (the final bucket can be
shorter). `top` and `single` use the complete current period width. Empty
intervals remain `null`; a measured zero is an actual numeric zero.

Metric points are differenced and deduplicated before service, tag, or attribute
grouping. Stream identity includes service, metric name, unit, metric type,
temporality, monotonicity, scope, version, and attributes after removing
generated histogram/summary fields. Grouping is deliberately applied later, so
separate streams cannot be mistaken for one another.

Counter behavior is deterministic:

- Samples are ordered by timestamp, then process start time, then value. Input
  arrival order is irrelevant. If a stream has more than one value at the same
  timestamp and start time, the greatest finite value is used.
- A cumulative query scans one equal-length period before the requested
  period. A `single` query does the same before its preceding comparison period.
  Rows outside that lookback cannot establish a predecessor.
- The first cumulative sample contributes zero unless its non-null `start_time`
  is inside the bounded lookback, which proves that the query observes the
  process from its start; then its reported value is the initial increase.
- A changed `start_time` detects a new process. If the new process first
  reports zero and later seven, that second sample contributes seven. A
  decrease without a start-time change is also a reset and contributes the
  measured reset value, rather than clamping the reset to zero.
- Delta sums and nonmonotonic sums are distinct. The explicit counter
  operations only consume monotonic event sums.
- A Datadog point marked `dd.metric_type=rate` is averaged within each
  underlying stream and bucket, then the stream rates are added. It is never
  divided by bucket duration a second time.

The legacy `agg` values retain their saved-query contracts, including `count`,
`rate`, `sum`, `avg`, `min`, `max`, and span percentiles. In particular, legacy
metric `sum` and `rate` continue their established cumulative behavior (a
first-sample baseline and a reset clamped to zero). Use
`cumulative_increase` or `throughput` for the reset-aware explorer semantics.

## Result units

Every `POST /api/v1/query` result (`timeseries`, `top` and `single`) may carry
an optional top-level `"unit"` string naming the unit of its values. It is
additive and omitted (not `""`) when the unit is unknown. It is set for empty
results as well, so a client can label an axis before data arrives.

| Query | `unit` |
| --- | --- |
| `gauge_level`, `delta_total`, `cumulative_increase` | The selected `unit` (omitted if it is empty) |
| `weighted_mean`, `histogram_p50`, `histogram_p95`, `histogram_p99` | The selected `unit` (omitted if it is empty) |
| `throughput` on a delta or cumulative counter | `<unit>/second`; `per_second` if the selected unit is empty |
| `throughput` on a Datadog `rate` | The selected `unit`, unchanged (omitted if empty) |
| `observation_count` | `count` |
| Legacy `agg: count` (any signal) | `count` |
| Legacy `agg: rate` on spans or logs | `count/second` |
| Legacy `agg: rate` on metrics | `<unit>/second` when a `unit` is selected, the selected unit for a Datadog `rate`, otherwise omitted |
| Legacy `sum`, `avg`, `min`, `max` on spans | `ms` (span duration) |
| Legacy `p50`, `p95`, `p99` on spans | `ms` |
| Legacy `sum`, `avg`, `min`, `max` on metrics | The selected `unit` if non-empty, otherwise omitted |

Example response for the `throughput` request above:

```json
{
  "timestamps": [1767225600, 1767225636],
  "series": [{"name": "http.requests", "values": [12.5, null]}],
  "truncated": false,
  "unit": "request/second"
}
```

## Distribution semantics

Distribution operations add the exact `metric_type`, `name`, and `unit`
selectors described above. Binned OTLP metrics must also select
`aggregation_temporality=DELTA` or `CUMULATIVE`; Datadog distributions are
stored as delta histograms. `summary` does not accept temporality.

Delta distributions are used as interval populations. Cumulative
distributions are deduplicated and converted to intervals independently for
each stream before service, tag, or attribute grouping. The same predecessor
and process-start rules as `cumulative_increase` apply: a changed `start_time`
or decreasing cumulative count is a reset, and an initial sample without an
observed predecessor contributes zero unless its process start is inside the
lookback. Counts, bucket populations, and sums are differenced. Different
explicit layouts or exponential scales are projected onto overlapping ranges,
using the current population's layout and its `min`/`max` evidence; a layout
change is not an error and does not combine unlike metric units. Overlap mass
is redistributed linearly across the intersecting ranges, so a layout-change
estimate additionally inherits the error of the old and new bucket widths.

`observation_count` therefore returns a measured numeric zero for an interval
known to contain zero observations, while an interval with no measurement is
`null`. `weighted_mean` is unavailable when an included population did not
report `sum`; the scalar metric `value` is never used as a substitute. It is
weighted by observation count, not by averaging source means:

```text
weighted_mean = sum(population sum) / sum(population count)
```

Percentiles merge the retained weighted bins from all matched streams before
estimating the requested quantile. Estimation never averages source
percentiles:

- OTLP explicit buckets use linear interpolation in the selected bucket. The
  enclosing `min` and `max` cap first/last open-ended buckets. Without such
  evidence, a quantile landing in an open-ended bucket is unavailable.
- OTLP exponential, Datadog DDSketch, and Duckparq's retained raw signed-log
  distributions use the geometric representative of the logarithmic bucket.
  The representative's worst-case relative range error is
  `(base - 1) / (base + 1)`. For an OTLP exponential histogram,
  `base = 2^(2^-scale)`; the retained Datadog DDSketch mapping uses the
  standard approximately 1% DDSketch mapping, and raw distributions use
  `gamma = 1.02` (approximately 0.99%). Values in the zero bucket are
  represented as zero.
- Datadog GK-array values are representative values, not bucket widths. The
  retained `g` weights determine the merged rank; rank uncertainty remains
  bounded by the producer's `delta` metadata and no absolute value-width
  guarantee can be fabricated.
- Producer summary quantiles are source-local measurements. They are not
  mergeable into a fleet quantile. A summary-only source, a legacy totals-only
  row, or any positive-count population with no retained bins returns no
  percentile.

Unavailable weighted means and percentiles remain `null` and add an actionable
top-level `notices` array to the existing `single`, `timeseries`, or `top`
response shape. The existing 100,000 input-row bound, ten-series/row ranking,
and approximately ten-second query timeout and cancellation behavior apply.

## Widget query language

`POST /api/v1/query` and saved dashboard widgets also accept a RailQL-style
pipeline string via `"query"` (which compiles into the structured query spec):

```text
[signal] <name>[{<filters>}] [| <verb> [by <group>]]
```

- **Signal prefix** (optional, defaults to `metrics`): `metric`/`metrics`,
  `span`/`spans`, or `log`/`logs`.
- **Filters (`{...}`)**: comma- or whitespace-separated `key=value` predicates
  (quote names or values containing spaces or punctuation; use `""` for an empty
  unit):
  - `tag:<axis>=<value>` pins a global service tag axis (for example `tag:env=prod`).
  - `service=<name>` filters by service name.
  - `type=<kind>`, `unit=<unit>`, `temporality=DELTA|CUMULATIVE`, and
    `monotonic=true|false` supply metric shape qualifiers for structured
    operations.
  - Any other `key=value` filters on an attribute (prefix with `attr:` if the
    attribute key matches a reserved keyword such as `attr:service=custom`).
- **Verbs (`| <verb>`)**:
  - Standard aggregations: `avg`, `sum`, `min`, `max`, `count`, `rate`, plus
    `p50`/`p95`/`p99` on spans (on metrics, `p50`/`p95`/`p99` map to
    `histogram_p50`/`histogram_p95`/`histogram_p99`).
  - Structured metric operations: `gauge_level`, `delta_total`,
    `cumulative_increase`, `throughput`, `observation_count`, `weighted_mean`,
    `histogram_p50`, `histogram_p95`, `histogram_p99`.
- **Grouping (`by <group>`)**: group by `service` (or `service_name`),
  `tag:<axis>`, or any attribute key.

Example `POST /api/v1/query` payload using `"query"`:

```json
{
  "query": "http.requests{tag:env=prod, type=cumulative_counter, unit=\"request\"} | throughput by tag:region",
  "range": "1h",
  "shape": "timeseries"
}
```

`"query"` cannot be combined with explicit structural fields (`signal`, `name`,
`agg`, `operation`, `filters`, `group_by`, `service`, `metric_type`, `unit`,
`temporality`, `monotonic`). Any `tags` object supplied alongside `"query"` is
merged underneath `tag:<axis>=<value>` pins in the query string.
