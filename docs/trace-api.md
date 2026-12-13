# Trace Query API

These read endpoints require an authenticated DuckParq browser session or a
read-only agent key (`Authorization: Bearer dpqa_...`, see [mcp.md](mcp.md)).
Ingest API keys are not accepted as read credentials.

## Search

```http
GET /api/v1/traces/search?start=2026-12-11T10:00:00Z&end=2026-12-11T12:00:00Z&service=payments&tag=environment:prod&operation=charge&error=true&min_elapsed_ms=50&max_elapsed_ms=1500&limit=100
Cookie: duckparq_session=<session>
```

`start` and `end` accept RFC3339Nano timestamps or Unix seconds and are
normalized to UTC. The range is inclusive. If omitted, the endpoint searches
the 24-hour window ending at `end`, or at the current UTC time. Explicit ranges
may not exceed 30 days.

`service` and `operation` are exact candidate-span matches. Repeat `tag` for
multiple global service-tag constraints. A matching child span selects its
trace; the returned summary still describes all retained spans in that trace
that start within one hour of the search window. Spans further outside the window
are not counted: bounding that read lets storage skip span files by time instead
of opening every retained file.
`error=true` selects traces containing at least one `ERROR` span and
`error=false` selects traces containing none. `min_elapsed_ms` and
`max_elapsed_ms` are inclusive non-negative trace-level millisecond bounds.

`limit` counts traces. It defaults to 100 and has a maximum of 200.
`cursor` is an opaque value copied from `next_cursor`; it must not be decoded or
modified. Results are ordered by `start_time DESC`, then `trace_id ASC`.

```json
{
  "traces": [
    {
      "trace_id": "0123456789abcdef0123456789abcdef",
      "root_span_id": "0011223344556677",
      "root_service": "checkout",
      "root_operation": "POST /checkout",
      "root_condition": "single",
      "start_time": "2026-12-11T11:59:00Z",
      "end_time": "2026-12-11T11:59:00.12Z",
      "elapsed_ms": 120,
      "span_count": 4,
      "service_count": 3,
      "error_count": 1
    }
  ],
  "next_cursor": "opaque-value"
}
```

`root_condition` is `single`, `missing`, or `multiple`. `next_cursor` is
omitted on the last page. Empty searches return `{"traces":[]}`.

## Detail

```http
GET /api/v1/traces/0123456789abcdef0123456789abcdef?limit=100&start=2026-12-11T11:59:00Z
Cookie: duckparq_session=<session>
```

`start` and `end` are optional hints for where the trace lives, such as the
summary's `start_time` from a search result (RFC3339 or Unix seconds; one alone
is enough). They only narrow the lookup and never filter the response: the
server first reads spans within one hour of the hint (or, with no hint, the last
24 hours) and falls back to all retained data if the trace is not there.

The trace ID must be 32 hexadecimal characters. Uppercase input is canonicalized
to lowercase; all-zero IDs are invalid. `limit` counts spans, defaults to 100,
and has a maximum of 1000. Search/list filters do not affect detail: the summary
and spans include every retained service in the selected trace. Spans are
deduplicated and ordered by `start_time`, then `span_id` and stable span fields.

```json
{
  "trace_id": "0123456789abcdef0123456789abcdef",
  "summary": {
    "trace_id": "0123456789abcdef0123456789abcdef",
    "root_span_id": "0011223344556677",
    "root_service": "checkout",
    "root_operation": "POST /checkout",
    "root_condition": "single",
    "start_time": "2026-12-11T11:59:00Z",
    "end_time": "2026-12-11T11:59:00.12Z",
    "elapsed_ms": 120,
    "span_count": 4,
    "service_count": 3,
    "error_count": 1
  },
  "spans": [
    {
      "trace_id": "0123456789abcdef0123456789abcdef",
      "span_id": "0011223344556677",
      "service_name": "checkout",
      "name": "POST /checkout",
      "kind": "SERVER",
      "start_time": "2026-12-11T11:59:00Z",
      "end_time": "2026-12-11T11:59:00.12Z",
      "duration_ms": 120,
      "status_code": "OK",
      "attributes": {},
      "events": [],
      "links": []
    }
  ],
  "count": 1,
  "truncated": true
}
```

Span `duration_ms`, summary `elapsed_ms`, and elapsed filter values are
milliseconds. `count` is the number of spans returned, while
`summary.span_count` is the full retained (deduplicated) trace span count.
`truncated` is true when at least one additional retained span exists.

## Errors

All query validation errors use JSON:

```json
{"error":"invalid trace_id \"bad\": expected 32 hexadecimal characters"}
```

Malformed IDs, ranges, cursors, booleans, elapsed bounds, and limits return 400.
Unknown and retention-expired trace IDs return 404 with
`{"error":"trace not found"}`. Missing or invalid sessions return 401 using the
authentication error schema.
