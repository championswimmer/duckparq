# Duckparq MCP server

Duckparq ships a **read-only [Model Context Protocol](https://modelcontextprotocol.io) server** so a local AI agent
(Claude Code, Codex, OpenCode, Antigravity, Pi, or any MCP client) can query your own Duckparq instance:

> "Which checkout errors appeared in the last 30 minutes? Show me one failing trace and the request volume around it."

The agent discovers services and metrics, searches logs, follows a `trace_id` to its spans, and reads the metric
series for the same window. All tools call Duckparq's existing query API (`/api/v1/*`), so service filters, tags,
time windows, aggregation semantics and trace IDs match the explorer. The catalog and object storage are never
exposed: the MCP layer only speaks HTTP to your instance.

All you need is **the instance URL** and **an agent key**.

## 1. Create an agent key

An *agent key* is a revocable, read-only credential (`dpqa_...`). It is separate from ingest keys.

| Credential | Can do | Cannot do |
| --- | --- | --- |
| Agent key (`dpqa_...`) | `GET` on the query API, `POST /api/v1/query`, the `/mcp` endpoint | Ingest, dashboards, service tags, create or revoke keys. These return **403** |
| Ingest key (`dpq_...`) | Send telemetry (OTLP, Datadog) | Read anything (**401** on query routes and `/mcp`) |
| Admin session (browser) | Everything | |

Create one in the web UI (**Config → Connect → MCP**), or with the API using an admin session:

```bash
curl -s -c jar -H 'Content-Type: application/json' $URL/api/v1/auth/login -d '{"password":"<admin password>"}'
curl -s -b jar -X POST $URL/api/v1/auth/agent-keys -d '{"name":"laptop-claude"}'
# {"key":{"id":"...","name":"laptop-claude","keyPrefix":"dpqa_AbCdEfG","createdAt":"..."},"token":"dpqa_..."}
```

The token is shown **once**; only its SHA-256 hash is stored. Every key is a named, revocable row with a creation
time (and a revocation time once revoked). There are no environment-variable keys: the server does not read
`DUCKPARQ_AGENT_TOKEN` or `DUCKPARQ_AGENT_API_KEYS` any more.

### Rotate or revoke

1. Create a second key (UI, or `POST /api/v1/auth/agent-keys`).
2. Point the clients at the new key.
3. Revoke the old one: **Revoke** in the UI, `POST /api/v1/auth/agent-keys/{id}/revoke`, or
   `DELETE /api/v1/auth/agent-keys/{id}`.

Revocation is checked on every request, so a revoked key stops working on the very next call, including from an
already-connected MCP session.

## 2. Connect a client

There are two equivalent transports:

* **Streamable HTTP** at `<instance>/mcp` (nothing to install; works for local and remote instances).
* **stdio proxy**, `duckparq-mcp`, a small binary that forwards to the REST API (for clients or networks where you
  prefer a local process). It reads `DUCKPARQ_URL` and `DUCKPARQ_AGENT_KEY` from its environment.

Install the proxy only if you want stdio: `make build` writes `bin/duckparq-mcp`, or, once this is on the default
branch, `go install github.com/championswimmer/duckparq/cmd/duckparq-mcp@main` (pure Go, no CGO or DuckDB).

Use `http://localhost:8080` for a local instance, or your public `https://duckparq.example.com` for a remote one.
Prefer HTTPS for anything that is not localhost: the key travels in a header.

### Claude Code

```bash
claude mcp add --transport http duckparq https://duckparq.example.com/mcp \
  --header "Authorization: Bearer $DUCKPARQ_AGENT_KEY"
```

stdio alternative:

```bash
claude mcp add duckparq -e DUCKPARQ_URL=https://duckparq.example.com -e DUCKPARQ_AGENT_KEY=dpqa_... -- duckparq-mcp
```

Add `--scope user` to make it available in every project; `--scope project` writes a shared `.mcp.json`, which
Claude Code asks you to approve once and which you should not commit with a literal key. Check with
`claude mcp list` or `/mcp` inside a session.

### Codex

```bash
export DUCKPARQ_AGENT_KEY=dpqa_...
codex mcp add duckparq --url https://duckparq.example.com/mcp --bearer-token-env-var DUCKPARQ_AGENT_KEY
```

This writes to `~/.codex/config.toml`:

```toml
[mcp_servers.duckparq]
url = "https://duckparq.example.com/mcp"
bearer_token_env_var = "DUCKPARQ_AGENT_KEY"
```

The variable must be set in the environment Codex starts from. stdio alternative:
`codex mcp add duckparq --env DUCKPARQ_URL=https://duckparq.example.com --env DUCKPARQ_AGENT_KEY=dpqa_... -- duckparq-mcp`.
Check with `codex mcp list`.

### agy (Antigravity CLI)

```bash
agy mcp add --header "Authorization: Bearer $DUCKPARQ_AGENT_KEY" duckparq https://duckparq.example.com/mcp
```

(flags must come before the name). This writes `~/.gemini/config/mcp_config.json`:

```json
{ "mcpServers": { "duckparq": { "serverUrl": "https://duckparq.example.com/mcp",
                                "headers": { "Authorization": "Bearer dpqa_..." } } } }
```

stdio alternative: `agy mcp add -e DUCKPARQ_URL=https://duckparq.example.com -e DUCKPARQ_AGENT_KEY=dpqa_... duckparq duckparq-mcp`.
Check with `agy mcp list`.

### OpenCode

```bash
opencode mcp add duckparq --global --url https://duckparq.example.com/mcp \
  --header "Authorization=Bearer $DUCKPARQ_AGENT_KEY"
```

Drop `--global` to write the project config instead. stdio alternative:
`opencode mcp add duckparq --global --env DUCKPARQ_URL=https://duckparq.example.com --env DUCKPARQ_AGENT_KEY=dpqa_... -- duckparq-mcp`.
Check with `opencode mcp list`.

### Pi

```bash
pi mcp add duckparq --url https://duckparq.example.com/mcp --header "Authorization=Bearer $DUCKPARQ_AGENT_KEY"
```

This writes `~/.pi/agent/mcp.json` (add `-l` for the project's `.pi/mcp.json`). You can use
`--bearer-token-env-var DUCKPARQ_AGENT_KEY` instead of a literal header. stdio alternative:
`pi mcp add duckparq --env DUCKPARQ_URL=https://duckparq.example.com --env DUCKPARQ_AGENT_KEY=dpqa_... -- duckparq-mcp`.
Check with `pi mcp list`.

### Any other client

* Streamable HTTP: URL `<instance>/mcp`, header `Authorization: Bearer <agent key>`. The endpoint is stateless and
  answers `POST` only (`GET`/`DELETE` return 405). It does not implement OAuth; `/.well-known/*` returns a JSON 404.
* stdio: command `duckparq-mcp`, env `DUCKPARQ_URL` and `DUCKPARQ_AGENT_KEY` (or `--url` and `--token-file`).

## 3. Verify the connection (first query)

Ask the agent:

> Use the duckparq tools. Call `get_instance_status`, then `list_services` for the last 24 hours.

Expected: a status of `ok` with ingest counters, then the services that sent telemetry (empty with
`"empty": true` if nothing has been ingested, or flushed, yet). Telemetry becomes queryable after the ingest flush
(the `flush_interval` setting, default 1 minute). Then try the headline question:

> Which checkout errors appeared in the last 30 minutes? Show me one failing trace and the request volume around it.

| Symptom | Meaning |
| --- | --- |
| `error.kind = "auth"` or HTTP 401 | Key missing, mistyped, revoked, or an ingest key was used |
| `error.kind = "forbidden"` | A valid agent key tried something that is not read-only |
| `error.kind = "invalid_query"` | The request was malformed (bad window, ID, cursor, selector); the message says why |
| `empty: true` | A valid query that matched nothing (not an error) |

## Tools

Every tool is read-only (annotated `readOnlyHint`) and issues only `GET` requests, plus `POST /api/v1/query`.
Times are UTC. Give `since` (`30m`, `6h`, `7d`) or explicit `start`/`end` (RFC 3339 or Unix seconds); the default
window is the last hour. Windows over 30 days are rejected, not clamped.

| Tool | Purpose | REST route |
| --- | --- | --- |
| `get_instance_status` | Connection check and ingest counters | `GET /api/v1/stats` |
| `list_services` | Services seen in the window, or all retained services with `all_time=true`, with tags | `GET /api/v1/services` |
| `list_tags` | Service-tag axes and values | `GET /api/v1/tags` |
| `discover_metrics` | Metric names with type, unit, services, dimensions, valid operations | `GET /api/v1/metrics/discover` |
| `list_telemetry_names` | Metric/span/log names (last 7 days) | `GET /api/v1/query/names` |
| `list_attribute_keys` | Attribute keys for a signal or name | `GET /api/v1/query/attributes` |
| `query_metrics` | Metric time series, top-N or single value | `POST /api/v1/query` |
| `query_telemetry` | Span/log aggregates (count, rate, percentiles) | `POST /api/v1/query` |
| `search_logs` | Filter by service, tags, text, severity, trace, span, attribute | `GET /api/v1/logs/search` |
| `search_traces` | Trace summaries by service, operation, error, duration | `GET /api/v1/traces/search` |
| `get_trace` | One trace's ordered spans by 32-hex trace ID | `GET /api/v1/traces/{id}` |

`discover_metrics` accepts `search` (REST `q`) for fuzzy name search: whitespace-separated words, each of which must
appear case-insensitively somewhere in the metric name, in any order. For example `search: "http request"` matches
`http.server.request` and `http.client.request.duration`. Words are not split on `.`, so `server.req` is a literal
fragment. `search` combines with `prefix`, `service` and the other filters (all ANDed); results keep the stable
name order and cursor.

A typical flow: `list_services` → `discover_metrics` (pick name, type, unit) → `query_metrics`; and
`search_logs` → copy `trace_id` → `get_trace`.

### Results

Every successful result is a JSON envelope (in both `content` text and `structuredContent`):

```json
{
  "ok": true,
  "window": {"start": "2026-12-11T12:00:00Z", "end": "2026-12-11T12:30:00Z"},
  "count": 1, "empty": false, "truncated": false,
  "next_cursor": "opaque", "next": "how to fetch more",
  "unit": "item",
  "data": { "...the REST response, verbatim..." }
}
```

* `window` is the effective window, `count`/`empty` distinguish zero results (a valid answer) from failures.
* **Units**: metric results carry `unit` (also on `POST /api/v1/query` responses; see
  [metrics-api.md](metrics-api.md#result-units)). Timestamps are RFC 3339 UTC. Span `duration_ms` is milliseconds.
* **Correlation IDs**: log records keep `trace_id` and `span_id`; pass a `trace_id` to `get_trace` or `search_logs`.
* **Paging and truncation**: when more matches exist `next_cursor` is set; repeat the call with the same filters and
  explicit `start`/`end` plus `cursor` (cursors are bound to the exact window and filters). If a page exceeds the
  response size cap (200 KB) trailing records are dropped, `truncated` is `true` and `next` says how to continue
  (lower `limit`, narrow the window, add filters).
* **Failures** set `isError` with `{"ok":false,"error":{"kind","status","message"}}`. Kinds: `auth` (401),
  `forbidden` (403), `invalid_query` (400/422), `not_found` (404), `unavailable` (timeouts, 5xx, network),
  `too_large`.

## Security model

* Permissions are enforced at the Duckparq API boundary (`RequireReadAuth`), not by the MCP layer. The `/mcp`
  endpoint accepts only an agent key in `Authorization: Bearer`, never a browser session cookie, and each tool call
  re-enters the API with the caller's credential.
* Agent keys can never reach ingest endpoints, dashboards, service tags or key management (403/401).
* The endpoint rejects foreign `Origin` headers (DNS-rebinding and cross-site protection); clients that send no
  `Origin`, such as CLIs, are unaffected. Add trusted origins with `DUCKPARQ_CORS_ALLOWED_ORIGINS`.
* Run behind HTTPS when remote, and keep the key in an environment variable or secret store rather than committing it
  in `.mcp.json`.

## What was tested

Against a local instance seeded over OTLP/HTTP, with isolated client configs:

| Client | Transport | Result |
| --- | --- | --- |
| Claude Code 2.1 | HTTP and stdio | Listed tools; services, ERROR log, trace and metric values returned correctly |
| Codex 0.175 | HTTP | `mcp add` config accepted; called `get_instance_status`, `list_services`, `search_logs` |
| agy 1.5 | HTTP | `mcp add` config accepted; called `get_instance_status`, `list_services` |

The Go end-to-end suite (`go test ./internal/server -run E2EMCP`) seeds a metric series and an error log linked to a
trace, then, over both transports, discovers the service, filters logs by service and time, opens the trace and
reads the metric values, asserting each result equals the direct API read. It also covers empty, oversized and
paged results, invalid input, missing/garbage/revoked/ingest-key credentials, and write denial with an agent key.
