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
