# Structured metric operations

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
