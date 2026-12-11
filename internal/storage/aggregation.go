package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/ingest"
)

// Maintenance temporarily detaches the catalog. All users share this lock,
// including bounded widget reads, which must be able to cancel while queued.
type lakeMutex chan struct{}

func (m lakeMutex) Lock()   { m <- struct{}{} }
func (m lakeMutex) Unlock() { <-m }
func (m lakeMutex) lockContext(ctx context.Context) error {
	select {
	case m <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

const QueryTimeout = 10 * time.Second
const maxQueryRows = 100_000

var ErrQueryRowLimit = errors.New("query exceeds 100000 matching rows; narrow the range or filters")

// boundedSource limits input before windowing/grouping, and rejects partial
// answers. DuckLake still sees the original timestamp and service predicates.
func boundedSource(columns, table, where string) string {
	return fmt.Sprintf(`WITH source AS MATERIALIZED (
		SELECT %s FROM lake.%s WHERE %s LIMIT %d
	), checked AS (
		SELECT * FROM source WHERE (SELECT CASE WHEN count(*) > %d
			THEN error('widget_row_limit') ELSE true END FROM source)
	)`, columns, table, where, maxQueryRows+1, maxQueryRows)
}

func widgetSource(signal string) (signalSpec, error) {
	switch signal {
	case "metrics":
		return signalSpecs[ingest.SignalMetrics], nil
	case "spans":
		return signalSpecs[ingest.SignalTraces], nil
	case "logs":
		return signalSpecs[ingest.SignalLogs], nil
	default:
		return signalSpec{}, errors.New("invalid signal")
	}
}

// Bound JSON paths treat a dotted OTLP key as a single object member.
func attributePath(key string) string { return `$."` + key + `"` }

const ordinaryMetricAttributePredicate = `key NOT IN (
	'histogram.count', 'histogram.sum', 'histogram.min', 'histogram.max',
	'summary.count', 'summary.sum'
) AND key NOT LIKE 'summary.quantile.%'`

func metricStreamAttributesSQL(attributes string) string {
	return `(SELECT coalesce(
		json_group_object(key, value),
		'{}'
	) FROM (
		SELECT key, value FROM json_each(` + attributes + `)
		WHERE ` + ordinaryMetricAttributePredicate + `
		ORDER BY key
	))`
}

func widgetWhere(spec signalSpec, name string, filters []aggregate.Filter, services []string, start, end time.Time) (string, []any) {
	conds, args := serviceTimeClauses(spec, QueryParams{TaggedServices: services})
	conds = append(conds, spec.tsCol+" >= ?", spec.tsCol+" < ?")
	args = append(args, start, end)
	if name != "" {
		if spec.table == "logs" {
			conds = append(conds, "(contains(body, ?) OR event_name = ? OR severity = ?)")
			args = append(args, name, name, name)
		} else {
			conds = append(conds, "name = ?")
			args = append(args, name)
		}
	}
	for _, f := range filters {
		conds = append(conds, "json_extract_string(attributes, ?) = ?")
		args = append(args, attributePath(f.Key), *f.Eq)
	}
	return strings.Join(conds, " AND "), args
}

func groupExpr(p aggregate.Plan) (string, []any) {
	switch {
	case p.GroupBy == "service_name":
		return "service_name", nil
	case p.GroupBy == "":
		label := p.Name
		if label == "" {
			label = p.Signal
		}
		return "CAST(? AS VARCHAR)", []any{label}
	case strings.HasPrefix(p.GroupBy, "tag:"):
		var b strings.Builder
		var args []any
		b.WriteString("CASE service_name")
		for service, value := range p.GroupValues {
			b.WriteString(" WHEN ? THEN CAST(? AS VARCHAR)")
			args = append(args, service, value)
		}
		b.WriteString(" ELSE '(untagged)' END")
		return b.String(), args
	default:
		return "coalesce(json_extract_string(attributes, ?), '(missing)')", []any{attributePath(p.GroupBy)}
	}
}

// Expressions in the generated SQL are fixed here. The HTTP spec contributes
// only bindings, including group labels, exact service names and JSON paths.
func aggregationSQL(p aggregate.Plan) (string, []any, error) {
	spec, err := widgetSource(p.Signal)
	if err != nil {
		return "", nil, err
	}
	if p.Operation == "" && p.Agg == "rate" && p.MetricKind == "rate" {
		p.Operation = "throughput"
		return metricOperationSQL(p, spec)
	}
	if p.Operation != "" {
		return metricOperationSQL(p, spec)
	}
	aggSQL := map[string]string{
		"count": "count(*)",
		"rate":  "sum(measure)",
		"sum":   "sum(measure)",
		"min":   "min(measure)",
		"max":   "max(measure)",
		"avg":   "avg(measure)",
		"p50":   "quantile_cont(measure, 0.50)",
		"p95":   "quantile_cont(measure, 0.95)",
		"p99":   "quantile_cont(measure, 0.99)",
	}[p.Agg]
	if aggSQL == "" {
		return "", nil, errors.New("invalid aggregation")
	}
	raw := "1.0"
	switch {
	case p.Signal == "metrics" && p.Agg != "count":
		raw = "value"
	case p.Signal == "spans" && p.Agg != "count" && p.Agg != "rate":
		raw = "duration_ms"
	}
	start := p.Start
	duration := p.End.Sub(start)
	if p.Shape == "single" {
		start = start.Add(-duration)
	}
	scanStart := start
	grp, args := groupExpr(p)
	columns := spec.tsCol + " AS ts, " + grp + " AS grp, " + raw + " AS sample"
	measure := "sample"
	const cumulative = "type = 'sum' AND is_monotonic AND aggregation_temporality = 'CUMULATIVE'"
	differenceCounters := p.Signal == "metrics" && (p.Agg == "rate" || p.Agg == "sum")
	if differenceCounters {
		// One bounded lookback supplies a predecessor at the first bucket edge.
		scanStart = start.Add(-duration)
		columns += ", service_name, name, " + metricStreamAttributesSQL("attributes") + " AS stream_attributes, scope_name, scope_version, unit, type, aggregation_temporality, is_monotonic"
		measure = `CASE WHEN ` + cumulative + `
			THEN greatest(0, sample - lag(sample) OVER (
				PARTITION BY service_name, name, stream_attributes, scope_name, scope_version, unit, type, aggregation_temporality, is_monotonic
				ORDER BY ts, sample
			)) ELSE sample END`
	}
	where, bindings := widgetWhere(spec, p.Name, p.Filters, p.Services, scanStart, p.End)
	where, bindings = appendMetricSelector(where, bindings, p)
	args = append(args, bindings...)
	if differenceCounters {
		where += " AND (" + spec.tsCol + " >= ? OR (" + cumulative + "))"
		args = append(args, start)
	}
	q := boundedSource(columns, spec.table, where) + ", measured AS (SELECT ts, grp, " + measure + " AS measure FROM checked)"
	bucket := "0"
	switch p.Shape {
	case "timeseries":
		bucket = "((epoch_us(ts) - ?) // ?)"
		args = append(args, p.Start.UnixMicro(), p.Step.Microseconds())
	case "single":
		bucket = "CASE WHEN ts < ? THEN 0 ELSE 1 END"
		args = append(args, p.Start)
	}
	q += `, buckets AS (
		SELECT grp, ` + bucket + ` AS idx, ` + aggSQL + ` AS val, sum(measure) AS weight
		FROM measured WHERE ts >= ? AND isfinite(measure) GROUP BY grp, idx
	)`
	args = append(args, start)
	rankBy := "sum(weight) OVER (PARTITION BY grp)"
	if p.Shape == "top" {
		rankBy = "val"
	}
	q += `, totals AS (SELECT *, ` + rankBy + ` AS total FROM buckets),
		ranked AS (SELECT *, dense_rank() OVER (ORDER BY total DESC, grp) AS place FROM totals),
		numbered AS (SELECT *, max(place) OVER () > 10 AS truncated FROM ranked)
		SELECT grp, idx, val, truncated FROM numbered WHERE place <= 10 ORDER BY place, idx`
	return q, args, nil
}

func appendMetricSelector(where string, args []any, p aggregate.Plan) (string, []any) {
	if p.Signal != "metrics" {
		return where, args
	}
	conds := []string{}
	if p.Service != "" {
		conds = append(conds, "service_name = ?")
		args = append(args, p.Service)
	}
	if p.MetricType != "" {
		metricType := p.MetricType
		if p.MetricKind == "rate" {
			metricType = "gauge"
		}
		conds = append(conds, "type = ?")
		args = append(args, metricType)
	}
	if p.Unit != nil {
		conds = append(conds, "unit = ?")
		args = append(args, *p.Unit)
	}
	if p.AggregationTemporality != "" {
		conds = append(conds, "aggregation_temporality = ?")
		args = append(args, p.AggregationTemporality)
	}
	if p.Monotonic != nil {
		conds = append(conds, "is_monotonic = ?")
		args = append(args, *p.Monotonic)
	}
	if p.MetricKind == "gauge" {
		conds = append(conds, `coalesce(json_extract_string(attributes, '$."dd.metric_type"'), '') <> 'rate'`)
	}
	if p.MetricKind == "rate" {
		conds = append(conds, `json_extract_string(attributes, '$."dd.metric_type"') = 'rate'`)
	}
	for _, condition := range conds {
		where += " AND " + condition
	}
	return where, args
}

// metricOperationSQL implements the counter-aware explorer contract separately
// from legacy agg behavior, whose sum/rate reset and first-sample semantics are
// part of existing saved queries.
func metricOperationSQL(p aggregate.Plan, spec signalSpec) (string, []any, error) {
	start := p.Start
	duration := p.End.Sub(start)
	if p.Shape == "single" {
		start = start.Add(-duration)
	}
	scanStart := start
	kind := p.Operation
	cumulative := p.MetricKind == "cumulative_counter" || kind == "cumulative_increase"
	if cumulative {
		scanStart = start.Add(-duration)
	}

	grp, args := groupExpr(p)
	columns := spec.tsCol + " AS ts, " + grp + ` AS grp, value AS sample,
		service_name, name, ` + metricStreamAttributesSQL("attributes") + ` AS stream_attributes,
		scope_name, scope_version, unit, type, aggregation_temporality, is_monotonic, start_time`
	if cumulative || kind == "delta_total" || kind == "throughput" && p.MetricKind == "delta_counter" {
		operationMonotonic := true
		p.Monotonic = &operationMonotonic
	}
	where, bindings := widgetWhere(spec, p.Name, p.Filters, p.Services, scanStart, p.End)
	where, bindings = appendMetricSelector(where, bindings, p)
	args = append(args, bindings...)

	identity := `service_name, name, stream_attributes, scope_name, scope_version,
		unit, type, aggregation_temporality, is_monotonic`
	q := boundedSource(columns, spec.table, where) + `, unique_samples AS (
		SELECT * FROM checked WHERE isfinite(sample)
		QUALIFY row_number() OVER (
			PARTITION BY ` + identity + `, start_time, ts
			ORDER BY sample DESC
		) = 1
	)`

	switch {
	case cumulative:
		q += `, sequenced AS (
			SELECT *, lag(sample) OVER stream_history AS previous_sample,
				lag(start_time) OVER stream_history AS previous_start
			FROM unique_samples
			WINDOW stream_history AS (
				PARTITION BY ` + identity + `
				ORDER BY ts, start_time NULLS FIRST, sample DESC
			)
		), measured AS (
			SELECT *,
				CASE
					WHEN previous_sample IS NULL THEN
						CASE WHEN start_time IS NOT NULL AND start_time >= ? THEN sample ELSE 0 END
					WHEN start_time IS DISTINCT FROM previous_start OR sample < previous_sample THEN sample
					ELSE sample - previous_sample
				END AS measure
			FROM sequenced
		)`
		args = append(args, scanStart)
	default:
		q += ", measured AS (SELECT *, sample AS measure FROM unique_samples)"
	}

	bucket := "0"
	switch p.Shape {
	case "timeseries":
		bucket = "((epoch_us(ts) - ?) // ?)"
		args = append(args, p.Start.UnixMicro(), p.Step.Microseconds())
	case "single":
		bucket = "CASE WHEN ts < ? THEN 0 ELSE 1 END"
		args = append(args, p.Start)
	}
	q += `, indexed AS (
		SELECT *, ` + bucket + ` AS idx
		FROM measured WHERE ts >= ? AND ts < ? AND isfinite(measure)
	)`
	args = append(args, start, p.End)

	gaugeLike := kind == "gauge_level" || kind == "throughput" && p.MetricKind == "rate"
	if gaugeLike {
		level := "arg_max(measure, ts)"
		if kind == "throughput" {
			level = "avg(measure)"
		}
		q += `, stream_levels AS (
			SELECT grp, idx, ` + identity + `, ` + level + ` AS stream_level
			FROM indexed GROUP BY grp, idx, ` + identity + `
		), buckets AS (
			SELECT grp, idx, sum(stream_level) AS val, sum(abs(stream_level)) AS weight
			FROM stream_levels GROUP BY grp, idx
		)`
	} else {
		q += `, buckets AS (
			SELECT grp, idx, sum(measure) AS val, sum(abs(measure)) AS weight
			FROM indexed GROUP BY grp, idx
		)`
	}
	rankBy := "sum(weight) OVER (PARTITION BY grp)"
	if p.Shape == "top" {
		rankBy = "val"
	}
	q += `, totals AS (SELECT *, ` + rankBy + ` AS total FROM buckets),
		ranked AS (SELECT *, dense_rank() OVER (ORDER BY total DESC, grp) AS place FROM totals),
		numbered AS (SELECT *, max(place) OVER () > 10 AS truncated FROM ranked)
		SELECT grp, idx, val, truncated FROM numbered WHERE place <= 10 ORDER BY place, idx`
	return q, args, nil
}

func (e *DuckLakeEngine) widgetRead(ctx context.Context, q string, args []any, scan func(*sql.Rows) error) error {
	if err := e.mu.lockContext(ctx); err != nil {
		return err
	}
	defer e.mu.Unlock()
	if e.closed {
		return errEngineClosed
	}
	rows, err := e.db.QueryContext(ctx, q, args...)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		err = rows.Err()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && strings.Contains(err.Error(), "widget_row_limit") {
		return ErrQueryRowLimit
	}
	return err
}

func (e *DuckLakeEngine) Aggregate(ctx context.Context, p aggregate.Plan) (any, error) {
	if isHistogramOperation(p.Operation) {
		return e.aggregateHistograms(ctx, p)
	}
	q, args, err := aggregationSQL(p)
	if err != nil {
		return nil, err
	}
	var buckets []aggregate.Bucket
	var truncated bool
	err = e.widgetRead(ctx, q, args, func(rows *sql.Rows) error {
		var b aggregate.Bucket
		if err := rows.Scan(&b.Name, &b.Index, &b.Value, &truncated); err != nil {
			return err
		}
		if math.IsInf(b.Value, 0) || math.IsNaN(b.Value) {
			return errors.New("aggregation exceeds numeric range")
		}
		buckets = append(buckets, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return p.Result(buckets, truncated), nil
}

func (e *DuckLakeEngine) QuerySuggestions(ctx context.Context, signal, name string, attributes bool, services []string, start, end time.Time) ([]string, error) {
	spec, err := widgetSource(signal)
	if err != nil {
		return nil, err
	}
	column := "name"
	if signal == "logs" {
		column = "coalesce(nullif(event_name,''), severity)"
	}
	if attributes {
		column = "attributes"
	}
	where, args := widgetWhere(spec, name, nil, services, start, end)
	q := boundedSource(column+" AS item", spec.table, where)
	expr := "item"
	if attributes {
		expr = "unnest(json_keys(item))"
	}
	q += " SELECT DISTINCT suggestion FROM (SELECT " + expr + " AS suggestion FROM checked) WHERE suggestion <> '' ORDER BY suggestion LIMIT 100"
	if attributes && signal == "metrics" {
		predicate := strings.ReplaceAll(ordinaryMetricAttributePredicate, "key", "suggestion")
		q = strings.Replace(q, " WHERE suggestion <> ''", " WHERE suggestion <> '' AND "+predicate, 1)
	}
	values := []string{}
	err = e.widgetRead(ctx, q, args, func(rows *sql.Rows) error {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		values = append(values, v)
		return nil
	})
	return values, err
}
