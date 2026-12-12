package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// REST paths used by the tools. Every tool issues GET, except query_metrics and
// query_telemetry which POST the read-only aggregation to pathQuery.
const (
	pathStats           = "/api/v1/stats"
	pathServices        = "/api/v1/services"
	pathTags            = "/api/v1/tags"
	pathDiscover        = "/api/v1/metrics/discover"
	pathNames           = "/api/v1/query/names"
	pathAttributes      = "/api/v1/query/attributes"
	pathQuery           = "/api/v1/query"
	pathLogsSearch      = "/api/v1/logs/search"
	pathTracesSearch    = "/api/v1/traces/search"
	pathTraceDetailBase = "/api/v1/traces/"
)

// Maximum page sizes enforced by the REST API (used in the input schemas).
const (
	maxDiscoveryLimit = 100
	maxLogsLimit      = 200
	maxTracesLimit    = 200
	maxTraceSpans     = 1000
)

var traceIDRe = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// toolkit carries what every tool handler needs.
type toolkit struct {
	b Backend
	o Options
}

// call is a prepared REST request and the effective window of the tool call.
type call struct {
	req Request
	win *resolvedWindow
}

// errUnsafeRequest is returned when something tries to issue a non-read call.
var errUnsafeRequest = errors.New("refusing to send a non read-only request to duckparq")

// guard is the single read-only choke point: only GET, and POST to the
// aggregation endpoint, can ever reach the Backend.
func guard(r Request) error {
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.Path, "/api/v1/") && !strings.Contains(r.Path, ".."):
		return nil
	case r.Method == http.MethodPost && r.Path == pathQuery:
		return nil
	}
	return errUnsafeRequest
}

func registerTools(s *sdk.Server, tk *toolkit) {
	addTool(s, tk, toolStatus)
	addTool(s, tk, toolServices)
	addTool(s, tk, toolTags)
	addTool(s, tk, toolDiscover)
	addTool(s, tk, toolNames)
	addTool(s, tk, toolAttributes)
	addTool(s, tk, toolQueryMetrics)
	addTool(s, tk, toolQueryTelemetry)
	addTool(s, tk, toolSearchLogs)
	addTool(s, tk, toolSearchTraces)
	addTool(s, tk, toolGetTrace)
}

// toolDef describes one tool; build maps validated input to a REST call.
type toolDef[In any] struct {
	name, title, description string
	shape                    shape
	tweak                    func(props map[string]*jsonschema.Schema)
	build                    func(tk *toolkit, in In) (call, error)
}

func addTool[In any](s *sdk.Server, tk *toolkit, d toolDef[In]) {
	schema, err := jsonschema.For[In](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{
			reflect.TypeFor[Instant](): {Types: []string{"string", "number"}},
		},
	})
	if err != nil {
		panic(fmt.Sprintf("mcp tool %s: %v", d.name, err))
	}
	if d.tweak != nil {
		d.tweak(schema.Properties)
	}
	sh := d.shape
	sh.tool = d.name
	no := false
	sdk.AddTool(s, &sdk.Tool{
		Name:        d.name,
		Title:       d.title,
		Description: d.description,
		InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{
			Title:           d.title,
			ReadOnlyHint:    true,
			IdempotentHint:  true,
			DestructiveHint: &no,
			OpenWorldHint:   &no,
		},
	}, func(ctx context.Context, req *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		if req != nil && req.Extra != nil {
			if a := req.Extra.Header.Get("Authorization"); a != "" {
				ctx = WithAuthorization(ctx, a)
			}
		}
		c, err := d.build(tk, in)
		if err != nil {
			return invalidQuery(err), nil, nil
		}
		if err := guard(c.req); err != nil {
			return failure(KindForbidden, 0, err.Error()), nil, nil
		}
		resp, err := tk.b.Do(ctx, c.req)
		if err != nil {
			return mapTransportError(err), nil, nil
		}
		if resp.Status < 200 || resp.Status > 299 {
			return mapStatus(resp.Status, resp.Body), nil, nil
		}
		return tk.o.buildSuccess(sh, c.win, resp.Body), nil, nil
	})
}

// --- helpers ---------------------------------------------------------------

func get(path string, q url.Values) Request {
	return Request{Method: http.MethodGet, Path: path, Query: q}
}

func cleanTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func addTags(q url.Values, tags []string) {
	for _, t := range cleanTags(tags) {
		q.Add("tag", t)
	}
}

func setIf(q url.Values, key, val string) {
	if v := strings.TrimSpace(val); v != "" {
		q.Set(key, v)
	}
}

func setLimit(q url.Values, limit, max int) error {
	if limit == 0 {
		return nil
	}
	if limit < 0 || limit > max {
		return fmt.Errorf("invalid limit %d: must be between 1 and %d", limit, max)
	}
	q.Set("limit", strconv.Itoa(limit))
	return nil
}

// windowQuery resolves the window and writes explicit start/end into q.
func (tk *toolkit) windowQuery(q url.Values, since string, start, end Instant) (*resolvedWindow, error) {
	w, err := tk.o.resolveWindow(since, start, end)
	if err != nil {
		return nil, err
	}
	q.Set("start", formatTime(w.Start))
	q.Set("end", formatTime(w.End))
	return &w, nil
}

// requireWindowForCursor: cursors of the log/trace searches are bound to the
// exact window, so a follow-up page must repeat the explicit start and end.
func requireWindowForCursor(cursor string, start, end Instant) error {
	if strings.TrimSpace(cursor) != "" && (start == "" || end == "") {
		return errors.New("cursor requires the same explicit start and end as the call that returned it (copy window.start and window.end from that result); relative since windows move and invalidate cursors")
	}
	return nil
}

func enum(props map[string]*jsonschema.Schema, name string, values ...string) {
	if p := props[name]; p != nil {
		p.Enum = nil
		for _, v := range values {
			p.Enum = append(p.Enum, v)
		}
	}
}

func bound(props map[string]*jsonschema.Schema, name string, min, max float64) {
	if p := props[name]; p != nil {
		p.Minimum, p.Maximum = &min, &max
	}
}

const (
	sinceDoc = "Relative window ending now (or at end): a duration such as 30m, 6h, 2d, 1w. Used when start is absent; default 1h when no time argument is given; maximum 30d. Do not combine with start."
	startDoc = "Window start in UTC: RFC3339 (2026-12-11T05:00:00Z) or Unix seconds (string or number). Inclusive."
	endDoc   = "Window end in UTC: RFC3339 or Unix seconds. Defaults to now. Must be after start."
	tagsDoc  = "Global service-tag filters, each 'axis:value' (for example environment:prod); several tags are ANDed. See list_tags for the axes and values."
)

// --- inputs ----------------------------------------------------------------

type noInput struct{}

type listServicesInput struct {
	Since   string   `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h. Services that sent nothing in the window are not listed, so use a longer window (for example 7d) to see quiet services."`
	Start   Instant  `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds. Inclusive."`
	End     Instant  `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now."`
	Tags    []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
	AllTime bool     `json:"all_time,omitempty" jsonschema:"Return all retained services using the catalog-backed last-seen index. Cannot be combined with since, start or end."`
}

type discoverMetricsInput struct {
	Since       string   `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h. Only metrics reported in the window are listed."`
	Start       Instant  `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds. Inclusive."`
	End         Instant  `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now."`
	Name        string   `json:"name,omitempty" jsonschema:"Exact metric name. Mutually exclusive with prefix."`
	Prefix      string   `json:"prefix,omitempty" jsonschema:"Metric name prefix, for example http. or system.cpu."`
	Search      string   `json:"search,omitempty" jsonschema:"Fuzzy name search: whitespace-separated words, each must appear (case-insensitive) somewhere in the metric name, e.g. 'http request' matches http.server.request. Combines with prefix."`
	Service     string   `json:"service,omitempty" jsonschema:"Exact service name (see list_services)."`
	Tags        []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
	MetricType  string   `json:"metric_type,omitempty" jsonschema:"Filter by metric kind: gauge, rate, sum, delta_counter, cumulative_counter, histogram, exponential_histogram or summary."`
	Unit        *string  `json:"unit,omitempty" jsonschema:"Filter by exact unit (for example request, By, ms). An empty string selects metrics without a unit."`
	Temporality string   `json:"aggregation_temporality,omitempty" jsonschema:"Filter by DELTA or CUMULATIVE temporality."`
	Monotonic   *bool    `json:"monotonic,omitempty" jsonschema:"Filter sums by monotonicity (true for counters)."`
	Limit       int      `json:"limit,omitempty" jsonschema:"Page size, 1 to 100 (default 100)."`
	Cursor      string   `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from the previous page."`
}

type namesInput struct {
	Signal string   `json:"signal" jsonschema:"Which telemetry: metrics, spans or logs."`
	Tags   []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
}

type attributesInput struct {
	Signal string   `json:"signal" jsonschema:"Which telemetry: metrics, spans or logs."`
	Name   string   `json:"name,omitempty" jsonschema:"Restrict to attribute keys seen on this exact metric, span or log name."`
	Tags   []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
}

// AttributeFilter is an exact-match attribute filter (at most three per query).
type AttributeFilter struct {
	Key string `json:"key" jsonschema:"Attribute key, for example http.route or region (see list_attribute_keys)."`
	Eq  string `json:"eq" jsonschema:"Exact value the attribute must equal."`
}

type queryMetricsInput struct {
	Name        string            `json:"name" jsonschema:"Exact metric name (see discover_metrics)."`
	Operation   string            `json:"operation,omitempty" jsonschema:"Metric operation; use one of the valid_operations that discover_metrics reported for this metric. Mutually exclusive with agg."`
	Agg         string            `json:"agg,omitempty" jsonschema:"Legacy raw aggregation over stored values: count, rate, sum, avg, min or max. Prefer operation. Mutually exclusive with operation."`
	MetricType  string            `json:"metric_type,omitempty" jsonschema:"Metric kind exactly as discovered: gauge, rate, sum, delta_counter, cumulative_counter, histogram, exponential_histogram or summary. Required for operations."`
	Unit        *string           `json:"unit,omitempty" jsonschema:"Exact unit exactly as discovered (may be an empty string). Required for operations."`
	Temporality string            `json:"aggregation_temporality,omitempty" jsonschema:"DELTA or CUMULATIVE; needed to select a stored sum or histogram."`
	Monotonic   *bool             `json:"monotonic,omitempty" jsonschema:"Optional monotonicity selector for counters (must be true for counter operations)."`
	Service     string            `json:"service,omitempty" jsonschema:"Restrict to one exact service name."`
	Tags        []string          `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; one value per axis."`
	Filters     []AttributeFilter `json:"filters,omitempty" jsonschema:"Up to 3 exact-match attribute filters."`
	GroupBy     string            `json:"group_by,omitempty" jsonschema:"Split into series by service_name, by tag:<axis> (for example tag:environment) or by an attribute key. Not allowed with shape single."`
	Shape       string            `json:"shape,omitempty" jsonschema:"timeseries (default: values over time, at most 100 buckets and 10 ranked series), top (one value per group) or single (one value for the window plus the previous equal period)."`
	Since       string            `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h; maximum 30d."`
	Start       Instant           `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds."`
	End         Instant           `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now."`
}

type queryTelemetryInput struct {
	Signal  string            `json:"signal" jsonschema:"spans or logs. (Use query_metrics for metrics.)"`
	Agg     string            `json:"agg" jsonschema:"count or rate (per second) for spans and logs; sum, avg, min, max, p50, p95 or p99 over duration_ms for spans only."`
	Name    string            `json:"name,omitempty" jsonschema:"Exact span name (operation) to restrict to; see list_telemetry_names."`
	Field   string            `json:"field,omitempty" jsonschema:"duration_ms (spans only; the default field for sum/avg/min/max/percentiles)."`
	Tags    []string          `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; one value per axis."`
	Filters []AttributeFilter `json:"filters,omitempty" jsonschema:"Up to 3 exact-match attribute filters."`
	GroupBy string            `json:"group_by,omitempty" jsonschema:"Split by service_name, tag:<axis> or an attribute key. Not allowed with shape single."`
	Shape   string            `json:"shape,omitempty" jsonschema:"timeseries (default), top or single."`
	Since   string            `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h; maximum 30d."`
	Start   Instant           `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds."`
	End     Instant           `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now."`
}

type searchLogsInput struct {
	Since          string   `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h; maximum 30d. Do not use with cursor; pass start and end instead."`
	Start          Instant  `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds. Inclusive."`
	End            Instant  `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now. Inclusive."`
	Service        string   `json:"service,omitempty" jsonschema:"Exact service name."`
	Tags           []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
	Query          string   `json:"query,omitempty" jsonschema:"Literal, case-insensitive substring to find in the log body (no wildcards or regex)."`
	Severity       string   `json:"severity,omitempty" jsonschema:"Exact severity text, case-insensitive, for example ERROR, WARN, INFO."`
	TraceID        string   `json:"trace_id,omitempty" jsonschema:"32 hex characters: logs belonging to one trace."`
	SpanID         string   `json:"span_id,omitempty" jsonschema:"16 hex characters: logs belonging to one span."`
	EventName      string   `json:"event_name,omitempty" jsonschema:"Exact event name, for example exception."`
	AttributeKey   string   `json:"attribute_key,omitempty" jsonschema:"Attribute key for an exact-match filter; requires attribute_value."`
	AttributeValue string   `json:"attribute_value,omitempty" jsonschema:"Exact attribute value; requires attribute_key."`
	Limit          int      `json:"limit,omitempty" jsonschema:"Page size, 1 to 200 (default 100), newest first."`
	Cursor         string   `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from the previous page; also repeat the previous start, end and all filters."`
}

type searchTracesInput struct {
	Since        string   `json:"since,omitempty" jsonschema:"Relative window ending now: a duration such as 30m, 6h, 7d. Default 1h; maximum 30d. Do not use with cursor; pass start and end instead."`
	Start        Instant  `json:"start,omitempty" jsonschema:"Window start in UTC: RFC3339 or Unix seconds. Inclusive."`
	End          Instant  `json:"end,omitempty" jsonschema:"Window end in UTC: RFC3339 or Unix seconds. Defaults to now."`
	Service      string   `json:"service,omitempty" jsonschema:"Exact service name of a span in the trace."`
	Tags         []string `json:"tags,omitempty" jsonschema:"Global service-tag filters, each 'axis:value'; several are ANDed."`
	Operation    string   `json:"operation,omitempty" jsonschema:"Exact span (operation) name."`
	Error        *bool    `json:"error,omitempty" jsonschema:"true: only traces containing an error span; false: only traces without errors."`
	MinElapsedMs *float64 `json:"min_elapsed_ms,omitempty" jsonschema:"Only traces whose total elapsed time is at least this many milliseconds."`
	MaxElapsedMs *float64 `json:"max_elapsed_ms,omitempty" jsonschema:"Only traces whose total elapsed time is at most this many milliseconds."`
	Limit        int      `json:"limit,omitempty" jsonschema:"Page size in traces, 1 to 200 (default 100), newest first."`
	Cursor       string   `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from the previous page; also repeat the previous start, end and all filters."`
}

type getTraceInput struct {
	TraceID string `json:"trace_id" jsonschema:"Trace id: exactly 32 hexadecimal characters, as found in log records, span records or search_traces results."`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum spans to return, 1 to 1000 (default 100). data.truncated is true when the trace has more spans."`
}

// --- tool definitions ------------------------------------------------------

var toolStatus = toolDef[noInput]{
	name:  "get_instance_status",
	title: "Instance status",
	description: "Connection and health check for the Duckparq instance. Returns {status, s3Enabled, timestamp (UTC), ingest: buffer and flush counters}. " +
		"Call this first to confirm the URL and agent key work and to see whether telemetry is arriving: logs and traces only become queryable after the ingest flush interval (default 1m). Takes no arguments.",
	build: func(tk *toolkit, _ noInput) (call, error) { return call{req: get(pathStats, nil)}, nil },
}

var toolServices = toolDef[listServicesInput]{
	name:  "list_services",
	title: "List services",
	description: "List the services (service.name values) that reported telemetry in a time window, with last-seen time and global tags. " +
		"Returns data.services (sorted names) and data.serviceDetails [{name, lastSeen (UTC), tags}]. Default window is the last 1h; widen with since=\"7d\" or use all_time=true for all retained services. " +
		"Typical first step: list_services -> discover_metrics(service=...) -> query_metrics, or search_logs(service=...).",
	shape: shape{primary: "services", secondary: []string{"serviceDetails"}},
	build: func(tk *toolkit, in listServicesInput) (call, error) {
		q := url.Values{}
		var w *resolvedWindow
		if in.AllTime {
			if strings.TrimSpace(in.Since) != "" || in.Start != "" || in.End != "" {
				return call{}, errors.New("all_time cannot be combined with since, start or end")
			}
		} else {
			var err error
			w, err = tk.windowQuery(q, in.Since, in.Start, in.End)
			if err != nil {
				return call{}, err
			}
		}
		addTags(q, in.Tags)
		return call{req: get(pathServices, q), win: w}, nil
	},
}

var toolTags = toolDef[noInput]{
	name:  "list_tags",
	title: "List service tags",
	description: "List the global service-tag axes and their values, for example {\"environment\":[\"prod\",\"staging\"],\"team\":[...]}, returned in data.axes. " +
		"Tags are assigned to services by an operator. Use them as tags=[\"axis:value\"] filters in other tools, or group_by=\"tag:<axis>\" in query_metrics / query_telemetry.",
	shape: shape{primary: "axes"},
	build: func(tk *toolkit, _ noInput) (call, error) { return call{req: get(pathTags, nil)}, nil },
}

var toolDiscover = toolDef[discoverMetricsInput]{
	name:  "discover_metrics",
	title: "Discover metrics",
	description: "Find which metrics exist and how to query them. Returns data.metrics, a page of metric descriptors in stable name order: kind, type, name, unit, temporality, monotonic, services, last_seen (UTC), " +
		"dimension_keys and dimension_values (usable as filters / group_by), valid_operations (the only operations accepted by query_metrics for that metric) and truncated flags. " +
		"Metrics with the same name but different type/unit/temporality are separate entries; copy kind/unit/temporality exactly into query_metrics. " +
		"Window defaults to the last 1h; metrics not reported in the window are absent. Up to 100 per page: while next_cursor is present call again with cursor=<next_cursor> and the same filters. " +
		"Flow: list_services -> discover_metrics -> query_metrics.",
	shape: shape{primary: "metrics", hasLimit: true, windowed: true},
	tweak: func(p map[string]*jsonschema.Schema) {
		enum(p, "metric_type", "gauge", "rate", "sum", "delta_counter", "cumulative_counter", "histogram", "exponential_histogram", "summary")
		enum(p, "aggregation_temporality", "DELTA", "CUMULATIVE")
		bound(p, "limit", 1, maxDiscoveryLimit)
	},
	build: func(tk *toolkit, in discoverMetricsInput) (call, error) {
		q := url.Values{}
		w, err := tk.windowQuery(q, in.Since, in.Start, in.End)
		if err != nil {
			return call{}, err
		}
		setIf(q, "name", in.Name)
		setIf(q, "prefix", in.Prefix)
		setIf(q, "q", in.Search)
		setIf(q, "service", in.Service)
		addTags(q, in.Tags)
		setIf(q, "metric_type", in.MetricType)
		if in.Unit != nil {
			q.Set("unit", *in.Unit)
		}
		setIf(q, "aggregation_temporality", in.Temporality)
		if in.Monotonic != nil {
			q.Set("monotonic", strconv.FormatBool(*in.Monotonic))
		}
		if err := setLimit(q, in.Limit, maxDiscoveryLimit); err != nil {
			return call{}, err
		}
		setIf(q, "cursor", in.Cursor)
		return call{req: get(pathDiscover, q), win: w}, nil
	},
}

var toolNames = toolDef[namesInput]{
	name:  "list_telemetry_names",
	title: "List telemetry names",
	description: "List up to 100 distinct names seen in the last 7 days for one signal: metric names, span (operation) names or log names, sorted, in data.names. " +
		"There is no time argument. Use it to find the exact name to pass to query_metrics / query_telemetry; for metrics prefer discover_metrics, which also reports type, unit and valid operations.",
	shape: shape{primary: "names"},
	tweak: func(p map[string]*jsonschema.Schema) { enum(p, "signal", "metrics", "spans", "logs") },
	build: func(tk *toolkit, in namesInput) (call, error) {
		q := url.Values{}
		q.Set("signal", in.Signal)
		addTags(q, in.Tags)
		return call{req: get(pathNames, q)}, nil
	},
}

var toolAttributes = toolDef[attributesInput]{
	name:  "list_attribute_keys",
	title: "List attribute keys",
	description: "List up to 100 distinct attribute keys (dimensions) seen in the last 7 days for one signal, optionally for a single metric/span/log name, sorted, in data.attributes. " +
		"There is no time argument. Use the keys in filters=[{key,eq}] and group_by of query_metrics / query_telemetry.",
	shape: shape{primary: "attributes"},
	tweak: func(p map[string]*jsonschema.Schema) { enum(p, "signal", "metrics", "spans", "logs") },
	build: func(tk *toolkit, in attributesInput) (call, error) {
		q := url.Values{}
		q.Set("signal", in.Signal)
		setIf(q, "name", in.Name)
		addTags(q, in.Tags)
		return call{req: get(pathAttributes, q), win: nil}, nil
	},
}

const queryDoc = "Time semantics: the window is UTC and defaults to the last 1h (since/start/end, maximum 30d); the server splits it into at most 100 equal buckets (bucket width is shown by the spacing of data.timestamps, Unix seconds) - there is no step argument. " +
	"Result shapes in data: timeseries -> {timestamps[], series[{name, values[]}], truncated, notices[]} (at most 10 ranked series; truncated=true when more exist: add filters or use shape top); " +
	"top -> {rows[{name, value}], truncated}; single -> {value, previous, delta} (the window versus the preceding equal period). " +
	"A null value means no measurement in that bucket, which differs from a measured 0. Read data.notices for caveats. envelope.unit gives the unit of the values when known (counter throughput is <unit>/second)."

var toolQueryMetrics = toolDef[queryMetricsInput]{
	name:  "query_metrics",
	title: "Query metrics",
	description: "Aggregate one metric over a time window, optionally filtered and grouped. Discover the exact name, metric_type, unit, temporality and valid operations with discover_metrics first. " +
		"operation: gauge_level (latest gauge value per stream, summed), delta_total (sum of a DELTA counter), cumulative_increase (reset-aware increase of a CUMULATIVE counter), throughput (counter increase or event sum per second, or a Datadog rate), " +
		"observation_count / weighted_mean (histogram or summary), histogram_p50 / histogram_p95 / histogram_p99 (binned histograms). Operations need name, metric_type and unit (unit may be the empty string) and, for sums and histograms, aggregation_temporality. " +
		queryDoc,
	shape: shape{primary: "query", windowed: true, restTruncated: "More than 10 series exist and only the top ranked ones are returned: add filters/service/tags, group by a lower-cardinality key, or use shape=top."},
	tweak: func(p map[string]*jsonschema.Schema) {
		enum(p, "operation", "gauge_level", "delta_total", "cumulative_increase", "throughput", "observation_count", "weighted_mean", "histogram_p50", "histogram_p95", "histogram_p99")
		enum(p, "agg", "count", "rate", "sum", "avg", "min", "max")
		enum(p, "metric_type", "gauge", "rate", "sum", "delta_counter", "cumulative_counter", "histogram", "exponential_histogram", "summary")
		enum(p, "aggregation_temporality", "DELTA", "CUMULATIVE")
		enum(p, "shape", "timeseries", "top", "single")
	},
	build: func(tk *toolkit, in queryMetricsInput) (call, error) {
		tags, err := tagMap(in.Tags)
		if err != nil {
			return call{}, err
		}
		w, err := tk.o.resolveWindow(in.Since, in.Start, in.End)
		if err != nil {
			return call{}, err
		}
		body := queryBody{
			Signal: "metrics", Name: strings.TrimSpace(in.Name), Service: strings.TrimSpace(in.Service),
			Filters: in.filters(), Agg: in.Agg, Operation: in.Operation, MetricType: in.MetricType, Unit: in.Unit,
			AggregationTemporality: in.Temporality, Monotonic: in.Monotonic, GroupBy: in.GroupBy,
			Tags: tags, Range: queryRange{Start: formatTime(w.Start), End: formatTime(w.End)}, Shape: in.Shape,
		}
		return postQuery(body, &w)
	},
}

func (in queryMetricsInput) filters() []queryFilter { return toFilters(in.Filters) }

var toolQueryTelemetry = toolDef[queryTelemetryInput]{
	name:  "query_telemetry",
	title: "Aggregate spans or logs",
	description: "Aggregate spans or logs over a time window: counts and rates (per second) of spans or log records, or latency statistics (sum, avg, min, max, p50, p95, p99 of duration_ms) of spans, optionally grouped (for example by service_name) or filtered by attributes. " +
		"Use it for questions like 'error log rate per service' or 'p99 latency of GET /checkout'. For individual records use search_logs / search_traces. Logs and traces become visible only after the ingest flush interval (default 1m). " +
		queryDoc,
	shape: shape{primary: "query", windowed: true, restTruncated: "More than 10 series exist and only the top ranked ones are returned: add filters/tags, group by a lower-cardinality key, or use shape=top."},
	tweak: func(p map[string]*jsonschema.Schema) {
		enum(p, "signal", "spans", "logs")
		enum(p, "agg", "count", "rate", "sum", "avg", "min", "max", "p50", "p95", "p99")
		enum(p, "field", "duration_ms")
		enum(p, "shape", "timeseries", "top", "single")
	},
	build: func(tk *toolkit, in queryTelemetryInput) (call, error) {
		if in.Signal != "spans" && in.Signal != "logs" {
			return call{}, errors.New("signal must be spans or logs (use query_metrics for metrics)")
		}
		tags, err := tagMap(in.Tags)
		if err != nil {
			return call{}, err
		}
		w, err := tk.o.resolveWindow(in.Since, in.Start, in.End)
		if err != nil {
			return call{}, err
		}
		body := queryBody{
			Signal: in.Signal, Name: strings.TrimSpace(in.Name), Agg: in.Agg, Field: in.Field,
			Filters: toFilters(in.Filters), GroupBy: in.GroupBy, Tags: tags, Shape: in.Shape,
			Range: queryRange{Start: formatTime(w.Start), End: formatTime(w.End)},
		}
		return postQuery(body, &w)
	},
}

var toolSearchLogs = toolDef[searchLogsInput]{
	name:  "search_logs",
	title: "Search logs",
	description: "Search log records, newest first. Returns data.logs [{id, timestamp (UTC), service_name, severity, severity_number, body, trace_id, span_id, event_name, scope_name, attributes}], count, and the effective window. " +
		"trace_id / span_id in a record link it to a trace: pass trace_id to get_trace, or use it here to see all logs of that trace. " +
		"Filters combine with AND; query is a literal case-insensitive substring of the body. Default window is the last 1h (maximum 30d). Logs become visible only after the ingest flush interval (default 1m), so an empty recent result may just mean not yet flushed. " +
		"Paging: while next_cursor is present, call again with cursor=<next_cursor>, the SAME start and end (copy them from window) and the same filters; a cursor for a different window or filter is rejected. " +
		"For rates or counts of logs use query_telemetry instead of paging through records.",
	shape: shape{primary: "logs", hasLimit: true, windowed: true},
	tweak: func(p map[string]*jsonschema.Schema) { bound(p, "limit", 1, maxLogsLimit) },
	build: func(tk *toolkit, in searchLogsInput) (call, error) {
		if err := requireWindowForCursor(in.Cursor, in.Start, in.End); err != nil {
			return call{}, err
		}
		q := url.Values{}
		w, err := tk.windowQuery(q, in.Since, in.Start, in.End)
		if err != nil {
			return call{}, err
		}
		setIf(q, "service", in.Service)
		addTags(q, in.Tags)
		if in.Query != "" {
			q.Set("q", in.Query)
		}
		setIf(q, "severity", in.Severity)
		setIf(q, "trace_id", in.TraceID)
		setIf(q, "span_id", in.SpanID)
		setIf(q, "event_name", in.EventName)
		if in.AttributeKey != "" || in.AttributeValue != "" {
			q.Set("attribute_key", in.AttributeKey)
			q.Set("attribute_value", in.AttributeValue)
		}
		if err := setLimit(q, in.Limit, maxLogsLimit); err != nil {
			return call{}, err
		}
		setIf(q, "cursor", in.Cursor)
		return call{req: get(pathLogsSearch, q), win: w}, nil
	},
}

var toolSearchTraces = toolDef[searchTracesInput]{
	name:  "search_traces",
	title: "Search traces",
	description: "Search traces (grouped spans), newest first, returning one summary per trace in data.traces: trace_id, root_service, root_operation, start_time / end_time (UTC), elapsed_ms (milliseconds), span_count, service_count, error_count. " +
		"Use filters to find slow traces (min_elapsed_ms) or failing ones (error=true); then call get_trace with a trace_id to see its spans. Default window is the last 1h (maximum 30d). " +
		"Traces become visible only after the ingest flush interval (default 1m). " +
		"Paging: while next_cursor is present, call again with cursor=<next_cursor>, the SAME start and end (copy them from window) and the same filters.",
	shape: shape{primary: "traces", hasLimit: true, windowed: true},
	tweak: func(p map[string]*jsonschema.Schema) { bound(p, "limit", 1, maxTracesLimit) },
	build: func(tk *toolkit, in searchTracesInput) (call, error) {
		if err := requireWindowForCursor(in.Cursor, in.Start, in.End); err != nil {
			return call{}, err
		}
		q := url.Values{}
		w, err := tk.windowQuery(q, in.Since, in.Start, in.End)
		if err != nil {
			return call{}, err
		}
		setIf(q, "service", in.Service)
		addTags(q, in.Tags)
		setIf(q, "operation", in.Operation)
		if in.Error != nil {
			q.Set("error", strconv.FormatBool(*in.Error))
		}
		if in.MinElapsedMs != nil {
			q.Set("min_elapsed_ms", strconv.FormatFloat(*in.MinElapsedMs, 'f', -1, 64))
		}
		if in.MaxElapsedMs != nil {
			q.Set("max_elapsed_ms", strconv.FormatFloat(*in.MaxElapsedMs, 'f', -1, 64))
		}
		if err := setLimit(q, in.Limit, maxTracesLimit); err != nil {
			return call{}, err
		}
		setIf(q, "cursor", in.Cursor)
		return call{req: get(pathTracesSearch, q), win: w}, nil
	},
}

var toolGetTrace = toolDef[getTraceInput]{
	name:  "get_trace",
	title: "Get trace",
	description: "Fetch one complete trace by id: data.summary (root service/operation, start/end UTC, elapsed_ms, span_count, error_count) and data.spans (each with span_id, parent_span_id, name, service, start/end time UTC, duration_ms in milliseconds, status and attributes). " +
		"The trace id comes from search_traces or from the trace_id of a log record or span. Not found is an error (not_found), distinct from an empty result: the trace may be outside retention or not flushed yet (default flush interval 1m). " +
		"data.truncated=true means the trace has more spans than limit; raise limit (maximum 1000). To see the logs of the trace call search_logs with the same trace_id.",
	shape: shape{primary: "spans", hasLimit: true, restTruncated: "The trace has more spans than were returned: raise limit (maximum 1000)."},
	tweak: func(p map[string]*jsonschema.Schema) {
		bound(p, "limit", 1, maxTraceSpans)
	},
	build: func(tk *toolkit, in getTraceInput) (call, error) {
		id := strings.TrimSpace(in.TraceID)
		if !traceIDRe.MatchString(id) {
			return call{}, fmt.Errorf("invalid trace_id %q: expected 32 hexadecimal characters", in.TraceID)
		}
		q := url.Values{}
		if err := setLimit(q, in.Limit, maxTraceSpans); err != nil {
			return call{}, err
		}
		return call{req: get(pathTraceDetailBase+strings.ToLower(id), q)}, nil
	},
}

// --- POST /api/v1/query ------------------------------------------------------

type queryRange struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type queryFilter struct {
	Key string `json:"key"`
	Eq  string `json:"eq"`
}

// queryBody mirrors the REST aggregation spec; only valid fields are sent
// because the endpoint rejects unknown ones.
type queryBody struct {
	Signal                 string            `json:"signal"`
	Name                   string            `json:"name,omitempty"`
	Service                string            `json:"service,omitempty"`
	Filters                []queryFilter     `json:"filters,omitempty"`
	Agg                    string            `json:"agg,omitempty"`
	Operation              string            `json:"operation,omitempty"`
	MetricType             string            `json:"metric_type,omitempty"`
	Unit                   *string           `json:"unit,omitempty"`
	AggregationTemporality string            `json:"aggregation_temporality,omitempty"`
	Monotonic              *bool             `json:"monotonic,omitempty"`
	Field                  string            `json:"field,omitempty"`
	GroupBy                string            `json:"group_by,omitempty"`
	Tags                   map[string]string `json:"tags,omitempty"`
	Range                  queryRange        `json:"range"`
	Shape                  string            `json:"shape,omitempty"`
}

func postQuery(b queryBody, w *resolvedWindow) (call, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return call{}, err
	}
	return call{req: Request{Method: http.MethodPost, Path: pathQuery, Body: raw}, win: w}, nil
}

func toFilters(in []AttributeFilter) []queryFilter {
	var out []queryFilter
	for _, f := range in {
		out = append(out, queryFilter{Key: f.Key, Eq: f.Eq})
	}
	return out
}

// tagMap converts ["axis:value"] into the map the aggregation endpoint takes.
func tagMap(tags []string) (map[string]string, error) {
	var m map[string]string
	for _, t := range cleanTags(tags) {
		axis, value, ok := strings.Cut(t, ":")
		axis, value = strings.TrimSpace(axis), strings.TrimSpace(value)
		if !ok || axis == "" || value == "" {
			return nil, fmt.Errorf("invalid tag %q: expected axis:value", t)
		}
		if m == nil {
			m = map[string]string{}
		}
		if old, dup := m[axis]; dup && old != value {
			return nil, fmt.Errorf("conflicting values for tag axis %q (%q and %q): give one value per axis", axis, old, value)
		}
		m[axis] = value
	}
	return m, nil
}
