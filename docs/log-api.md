# Log Query API

All read endpoints require an authenticated DuckParq browser session or a
read-only agent key (`Authorization: Bearer dpqa_...`, see [mcp.md](mcp.md)).
Ingest API keys are not read credentials.

## Search

```http
GET /api/v1/logs/search?start=2026-12-11T10:00:00Z&end=2026-12-11T12:00:00Z&q=payment%20failed&service=checkout&severity=ERROR&tag=environment:prod&event_name=exception&trace_id=0123456789abcdef0123456789abcdef&span_id=0123456789abcdef&attribute_key=http.route&attribute_value=%2Fcheckout&limit=100
Cookie: duckparq_session=<session>
```

`start` and `end` accept RFC3339Nano timestamps or Unix seconds and are
normalized to UTC. Bounds are inclusive. A missing end uses the current UTC
time; a missing start selects the preceding 24 hours. Explicit windows cannot
exceed 30 days.

`q` (or the `body` alias) is a literal, case-insensitive substring search.
Percent, underscore, slash, and backslash characters have no wildcard meaning.
`service`, `severity`, `event_name`, `trace_id`, and `span_id` are exact
matches; severity is case-insensitive. Repeat `severity` to match any of several
levels, for example `severity=DEBUG&severity=ERROR`; values are trimmed,
upper-cased, deduplicated and ordered, so reordering the same set keeps a
cursor valid. Omitting `severity` (or sending only empty values) leaves results
unrestricted, including records with an unspecified or custom severity. Repeat
`tag` to apply global service-tag constraints. `attribute_key` and `attribute_value` must be supplied together.
Attribute values are exact string matches against the stored flattened key.

Trace IDs must contain 32 non-zero hexadecimal characters and span IDs must
contain 16 non-zero hexadecimal characters. Invalid or all-zero IDs are
rejected instead of silently linking an unrelated trace.

`limit` defaults to 100 and is capped at 200. Results are newest first by event
timestamp, then persisted insertion order and stable record ID. Pass
`next_cursor` unchanged as `cursor`. Cursors bind the effective fixed time
window and every filter, so reusing one for a different search returns 400.
The first-page insertion snapshot is retained across pages, preventing records
flushed later from shifting the historical page boundary while preserving
identical events as distinct records.

```json
{
  "logs": [
    {
      "id": "00000000000000000001",
      "timestamp": "2026-12-11T11:59:00.123Z",
      "observed_timestamp": "2026-12-11T11:59:00.125Z",
      "service_name": "checkout",
      "severity": "ERROR",
      "severity_number": 17,
      "body": "{\"error\":\"payment failed\"}",
      "trace_id": "0123456789abcdef0123456789abcdef",
      "span_id": "0123456789abcdef",
      "event_name": "exception",
      "scope_name": "otel-node",
      "scope_version": "1.0.0",
      "attributes": {
        "http.route": "/checkout"
      }
    }
  ],
  "count": 1,
  "start": "2026-12-11T10:00:00Z",
  "end": "2026-12-11T12:00:00Z",
  "next_cursor": "opaque-value"
}
```

`next_cursor` is omitted on the final page. `start` and `end` are the effective
UTC window and can be copied into a fixed, shareable browser URL. An empty page
returns:

```json
{
  "logs": [],
  "count": 0,
  "start": "2026-12-11T10:00:00Z",
  "end": "2026-12-11T12:00:00Z"
}
```

## Legacy read API

`GET /api/v1/logs` remains available to existing callers. Its existing
parameters and `{"logs":[...],"count":N}` response are unchanged, while the
returned `id` is additive. It remains limited and ordered newest-first but does
not expose continuation cursors; use `/api/v1/logs/search` for explorer paging.

## First-flush timing

The ingest endpoints enqueue quickly and DuckLake receives records on the next flush, set by the `flush_interval` runtime
setting (default `1m`, **Config → Settings**). The Logs explorer's Follow mode
polls every five seconds by default (`logs_follow_interval`); a result is not expected to become visible until the
configured flush completes. Use the effective `start`/`end` shown by the API
when reproducing or sharing an investigation.

## Errors

Malformed filters, timestamps, IDs, limits, cursors, or cursor/filter
mismatches return 400 with `{"error":"..."}`. Missing or invalid sessions return
401. Storage or catalog failures return 500 and are never converted into an
empty successful response.
