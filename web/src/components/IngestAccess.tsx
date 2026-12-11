import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import {
  AlertCircle,
  AlertTriangle,
  KeyRound,
  Loader2,
  Plus,
  RefreshCw,
  Server,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
  X,
} from "lucide-react";
import {
  type IngestKey,
  type IngestKeysStatus,
  createIngestKey,
  fetchIngestKeys,
  revokeIngestKey,
} from "../lib/auth";
import {
  CopyButton,
  MAX_KEY_NAME_LENGTH,
  SnippetCard,
  formatTimestamp,
} from "./ConnectShared";

export interface RevealedIngestKey {
  key: IngestKey;
  token: string;
}

export interface IngestKeysState {
  status: IngestKeysStatus | null;
  loading: boolean;
  error: string | null;
  keyName: string;
  setKeyName: (name: string) => void;
  creating: boolean;
  createError: string | null;
  revealedKey: RevealedIngestKey | null;
  snippetTokenOverride: string;
  setSnippetTokenOverride: (token: string) => void;
  revokingId: string | null;
  revokeError: string | null;
  clearRevokeError: () => void;
  load: () => Promise<void>;
  createKey: () => Promise<void>;
  dismissRevealedKey: () => void;
  revokeKey: (id: string) => Promise<boolean>;
}

/** Holds ingest key management state across Connect subsection switches without persisting secrets. */
export function useIngestKeysState(active: boolean): IngestKeysState {
  const [status, setStatus] = useState<IngestKeysStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [keyName, setKeyName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const [revealedKey, setRevealedKey] = useState<RevealedIngestKey | null>(null);
  const [snippetTokenOverride, setSnippetTokenOverride] = useState("");

  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const mountedRef = useRef(true);
  const hasLoadedRef = useRef(false);
  const loadSeqRef = useRef(0);
  const revealedKeyRef = useRef<RevealedIngestKey | null>(null);
  revealedKeyRef.current = revealedKey;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const load = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setError(null);
    try {
      const data = await fetchIngestKeys();
      if (!mountedRef.current || loadSeqRef.current !== seq) return;
      setStatus(data);
    } catch (err) {
      if (!mountedRef.current || loadSeqRef.current !== seq) return;
      setError(err instanceof Error ? err.message : "Failed to load ingest keys");
    } finally {
      if (mountedRef.current && loadSeqRef.current === seq) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (active && !hasLoadedRef.current) {
      hasLoadedRef.current = true;
      void load();
    }
  }, [active, load]);

  const createKey = useCallback(async () => {
    const trimmed = keyName.trim();
    if (!trimmed) {
      setCreateError("Please enter a descriptive name for this ingest key.");
      return;
    }
    if (trimmed.length > MAX_KEY_NAME_LENGTH) {
      setCreateError(`Key name must be ${MAX_KEY_NAME_LENGTH} characters or fewer.`);
      return;
    }

    setCreating(true);
    setCreateError(null);
    try {
      const created = await createIngestKey(trimmed);
      if (!mountedRef.current) return;
      setRevealedKey(created);
      setSnippetTokenOverride(created.token);
      setKeyName("");
      await load();
    } catch (err) {
      if (!mountedRef.current) return;
      setCreateError(err instanceof Error ? err.message : "Failed to create ingest key");
    } finally {
      if (mountedRef.current) {
        setCreating(false);
      }
    }
  }, [keyName, load]);

  const dismissRevealedKey = useCallback(() => {
    const current = revealedKeyRef.current;
    setSnippetTokenOverride((prev) =>
      current && prev.trim() === current.token ? "" : prev,
    );
    setRevealedKey(null);
  }, []);

  const revokeKey = useCallback(
    async (id: string) => {
      setRevokingId(id);
      setRevokeError(null);
      try {
        await revokeIngestKey(id);
        if (!mountedRef.current) return false;
        const current = revealedKeyRef.current;
        if (current?.key.id === id) {
          setSnippetTokenOverride((prev) =>
            prev.trim() === current.token ? "" : prev,
          );
          setRevealedKey(null);
        }
        await load();
        return true;
      } catch (err) {
        if (!mountedRef.current) return false;
        setRevokeError(err instanceof Error ? err.message : "Failed to revoke ingest key");
        return false;
      } finally {
        if (mountedRef.current) {
          setRevokingId(null);
        }
      }
    },
    [load],
  );

  const clearRevokeError = useCallback(() => {
    setRevokeError(null);
  }, []);

  return {
    status,
    loading,
    error,
    keyName,
    setKeyName,
    creating,
    createError,
    revealedKey,
    snippetTokenOverride,
    setSnippetTokenOverride,
    revokingId,
    revokeError,
    clearRevokeError,
    load,
    createKey,
    dismissRevealedKey,
    revokeKey,
  };
}

export function IngestAccess({
  origin,
  state,
}: {
  origin: string;
  state: IngestKeysState;
}) {
  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);

  const {
    status,
    loading,
    error,
    keyName,
    setKeyName,
    creating,
    createError,
    revealedKey,
    snippetTokenOverride,
    setSnippetTokenOverride,
    revokingId,
    revokeError,
    clearRevokeError,
    load,
    createKey,
    dismissRevealedKey,
    revokeKey,
  } = state;

  function handleSubmit(e: FormEvent) {
    e.preventDefault();
    void createKey();
  }

  async function handleConfirmRevoke(id: string) {
    const ok = await revokeKey(id);
    if (ok) {
      setConfirmRevokeId(null);
    }
  }

  const keys = status?.keys ?? [];
  const activeKeyCount = keys.filter((k) => !k.revokedAt).length;
  const hasUsableKey = activeKeyCount > 0;
  const snippetToken =
    snippetTokenOverride.trim() || revealedKey?.token || "<YOUR_INGEST_TOKEN>";

  const otlpSdkSnippet = `OTEL_EXPORTER_OTLP_ENDPOINT=${origin}
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer ${snippetToken}`;

  const otelCollectorSnippet = `exporters:
  otlphttp/duckparq:
    endpoint: ${origin}
    compression: gzip
    headers:
      Authorization: "Bearer ${snippetToken}"`;

  const datadogSnippet = `DD_API_KEY=${snippetToken}
DD_TRACE_AGENT_URL=${origin}
DD_DD_URL=${origin}
DD_LOGS_CONFIG_LOGS_DD_URL=${origin}`;

  const curlSmokeSnippet = `TRACE_ID=0102030405060708090a0b0c0d0e0f10
ROOT_SPAN_ID=0102030405060708
CHILD_SPAN_ID=1112131415161718
NOW_NS=$(date +%s%N)

# Export the failed child first.
curl -fsS -X POST "${origin}/v1/traces" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${snippetToken}" \\
  --data-binary @- <<JSON
{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-child"}}]},"scopeSpans":[{"spans":[{"traceId":"\${TRACE_ID}","spanId":"\${CHILD_SPAN_ID}","parentSpanId":"\${ROOT_SPAN_ID}","name":"payments.charge","kind":3,"startTimeUnixNano":"$((NOW_NS+50000000))","endTimeUnixNano":"$((NOW_NS+200000000))","status":{"code":2,"message":"gateway rejected payment"},"events":[{"timeUnixNano":"$((NOW_NS+125000000))","name":"exception","attributes":[{"key":"exception.type","value":{"stringValue":"GatewayRejected"}},{"key":"exception.message","value":{"stringValue":"gateway rejected payment"}}]}]}]}]}]}
JSON

# Export the root separately.
curl -fsS -X POST "${origin}/v1/traces" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${snippetToken}" \\
  --data-binary @- <<JSON
{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-root"}}]},"scopeSpans":[{"spans":[{"traceId":"\${TRACE_ID}","spanId":"\${ROOT_SPAN_ID}","name":"POST /curl-smoke/checkout","kind":2,"startTimeUnixNano":"\${NOW_NS}","endTimeUnixNano":"$((NOW_NS+250000000))","status":{"code":1}}]}]}]}
JSON

# Trace Explorer: filter Service = curl-smoke-child, then open trace ID
# 0102030405060708090a0b0c0d0e0f10 (up to the configured flush interval;
# 1 minute by default, plus collector batching when sending through a collector).`;

  const logSearchSnippet = `TOKEN=${snippetToken}
curl -fsS -X POST "${origin}/v1/logs" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer $TOKEN" \\
  -d '{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-test"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"'"$(date +%s%N)"'","severityText":"ERROR","severityNumber":17,"body":{"kvlistValue":{"values":[{"key":"error","value":{"stringValue":"payment declined"}},{"key":"attempt","value":{"intValue":"3"}}]}},"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060708"}]}]}]}'

# Logs are queryable after the buffer flush (1m by default).
# Open: ${origin}/logs?service=curl-smoke-test&q=payment%20declined&trace_id=0102030405060708090a0b0c0d0e0f10`;

  const curlMetricSnippet = `now_ns="$(date +%s)000000000"
curl -fsS -X POST "${origin}/v1/metrics" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${snippetToken}" \\
  -d '{
    "resourceMetrics": [{
      "resource": {"attributes": [{
        "key": "service.name",
        "value": {"stringValue": "curl-metric-demo"}
      }]},
      "scopeMetrics": [{"metrics": [{
        "name": "demo.queue.depth",
        "unit": "item",
        "gauge": {"dataPoints": [{
          "timeUnixNano": "'"$now_ns"'",
          "asDouble": 23
        }]}
      }]}]
    }]
  }'

# Metrics Explorer: service curl-metric-demo, unit item,
# operation Gauge level, expected chart value 23.`;

  const railwayInternalSnippet = `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
# Or OTLP gRPC: http://otel-collector.railway.internal:4317
DD_TRACE_AGENT_URL=http://otel-collector.railway.internal:8126
DD_DOGSTATSD_URL=udp://otel-collector.railway.internal:8125`;

  return (
    <section className="space-y-6" aria-labelledby="ingest-access-heading">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <KeyRound className="h-4 w-4 text-dp-accent-ink" aria-hidden="true" />
            <h2
              id="ingest-access-heading"
              className="text-base font-semibold tracking-tight text-dp-heading"
            >
              Telemetry ingestion
            </h2>
          </div>
          <p className="mt-1 max-w-3xl text-xs text-dp-secondary">
            Ingest keys (<code className="font-mono text-dp-accent-ink">dpq_...</code>) let
            applications and collectors send traces, metrics, and logs to{" "}
            <code className="font-mono text-dp-accent-ink">{origin}</code>. They cannot query
            telemetry or change settings.
          </p>
        </div>

        <button
          type="button"
          onClick={() => void load()}
          disabled={loading}
          className="dp-btn-secondary shrink-0 px-3 py-1.5"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
          <span>Refresh ingest keys</span>
        </button>
      </div>

      {error && (
        <div role="alert" className="dp-alert-err flex items-start gap-2.5">
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
          <span>{error}</span>
        </div>
      )}

      {status && !hasUsableKey && (
        <div role="status" className="dp-alert-warn flex items-start gap-3 py-3.5">
          <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-dp-warn-ink" />
          <div className="space-y-1 leading-relaxed">
            <p className="font-semibold text-dp-warn-ink">
              No ingest keys: all ingest requests are being rejected
            </p>
            <p className="text-dp-warn-ink">
              Ingest authentication is always enforced. Create a named ingest key below, then point
              your collector or SDK at it.
            </p>
          </div>
        </div>
      )}

      {/* Live ingest auth status summary */}
      <div className="dp-stat-strip sm:grid-cols-2">
        <div className="py-4 sm:pr-6">
          <div className="flex items-center justify-between gap-2">
            <p className="dp-label">Ingest Auth Status</p>
            <span
              className={`h-2 w-2 rounded-full ${hasUsableKey ? "bg-dp-ok" : "bg-dp-accent"}`}
              aria-hidden="true"
            />
          </div>
          <div className="mt-2 flex items-center gap-2">
            {loading && !status ? (
              <Loader2 className="h-4 w-4 animate-spin text-dp-muted" />
            ) : hasUsableKey ? (
              <>
                <ShieldCheck className="h-5 w-5 text-dp-ok" />
                <span className="text-lg font-semibold text-dp-ok-ink">Protected</span>
              </>
            ) : (
              <>
                <AlertTriangle className="h-5 w-5 text-dp-warn-ink" />
                <span className="text-lg font-semibold text-dp-warn-ink">
                  Rejecting all ingest
                </span>
              </>
            )}
          </div>
          <p className="mt-1.5 font-mono text-xs text-dp-secondary">
            {hasUsableKey
              ? "API key required on every ingest request"
              : "Create a key to start accepting data"}
          </p>
        </div>

        <div className="py-4 sm:pl-6">
          <div className="flex items-center justify-between gap-2">
            <p className="dp-label">Active DB Keys</p>
            <span className="h-2 w-2 rounded-full bg-dp-accent" aria-hidden="true" />
          </div>
          <p className="mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading">
            {status ? activeKeyCount : "—"}
          </p>
          <p className="mt-1.5 font-mono text-xs text-dp-secondary">
            {status
              ? `${keys.length} total key${keys.length === 1 ? "" : "s"} stored in the auth database`
              : "Loading key store..."}
          </p>
        </div>
      </div>

      {/* Create key + one-time token display */}
      <div className="space-y-4">
        <div className="flex items-center gap-2">
          <KeyRound className="h-4 w-4 text-dp-accent-ink" aria-hidden="true" />
          <h3 className="text-base font-semibold tracking-tight text-dp-heading">
            Ingest API Keys
          </h3>
        </div>
        <p className="mt-1 text-xs text-dp-secondary">
          Tokens are hashed with SHA-256 before storage. Create one key per application or
          environment so you can rotate or revoke access independently.
        </p>

        <form onSubmit={handleSubmit} className="mt-4 flex flex-col gap-3 sm:flex-row">
          <label htmlFor="ingest-key-name" className="sr-only">
            Ingest key name
          </label>
          <input
            id="ingest-key-name"
            type="text"
            value={keyName}
            onChange={(e) => setKeyName(e.target.value)}
            maxLength={MAX_KEY_NAME_LENGTH}
            placeholder="e.g. billing-api-prod, vercel-web, external-collector"
            className="dp-input flex-1 px-3.5"
          />
          <button
            type="submit"
            disabled={creating || !keyName.trim()}
            className="dp-btn-primary px-4"
          >
            {creating ? (
              <Loader2 className="h-4 w-4 animate-spin" />
            ) : (
              <Plus className="h-4 w-4" />
            )}
            <span>{creating ? "Creating..." : "Create Ingest Key"}</span>
          </button>
        </form>

        {createError && (
          <div
            role="alert"
            className="dp-alert-err mt-3 flex items-start gap-2 px-3 py-2"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{createError}</span>
          </div>
        )}

        {revealedKey && (
          <div role="status" className="dp-alert-warn mt-4 p-4">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="flex items-start gap-2.5">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-dp-warn-ink" />
                <div>
                  <p className="text-sm font-semibold text-dp-warn-ink">
                    Copy your new ingest key for &ldquo;{revealedKey.key.name}&rdquo;
                  </p>
                  <p className="mt-0.5 text-xs text-dp-warn-ink">
                    This <code className="font-mono font-semibold">dpq_...</code> token is shown
                    only once and cannot be retrieved again after you dismiss this notice or leave
                    the page.
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={dismissRevealedKey}
                aria-label="Dismiss one-time token banner"
                className="rounded p-1 text-dp-warn-ink/80 transition duration-150 hover:bg-dp-butter-soft hover:text-dp-warn-ink"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded border border-dp-warn-border bg-dp-inset px-3.5 py-2.5">
              <code className="break-all font-mono text-xs text-dp-primary" data-testid="ingest-token">
                {revealedKey.token}
              </code>
              <CopyButton value={revealedKey.token} label="Copy token" variant="primary" />
            </div>
          </div>
        )}

        {revokeError && (
          <div
            role="alert"
            className="dp-alert-err mt-4 flex items-start gap-2 px-3 py-2"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{revokeError}</span>
          </div>
        )}

        <div className="overflow-x-auto border-y border-dp-subtle">
          {loading && !status ? (
            <div className="flex items-center gap-2 py-6 font-mono text-xs text-dp-secondary">
              <Loader2 className="h-4 w-4 animate-spin text-dp-accent" />
              <span>Loading ingest keys...</span>
            </div>
          ) : keys.length === 0 ? (
            <div className="px-4 py-8 text-center text-xs text-dp-secondary">
              No ingest keys created yet. Create one above to authenticate external apps.
            </div>
          ) : (
            <table aria-label="Ingest keys" className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-dp-subtle bg-dp-inset/40 font-mono text-[10px] uppercase tracking-[0.06em] text-dp-muted">
                  <th className="px-3 py-2.5 font-medium">Name</th>
                  <th className="px-3 py-2.5 font-medium">Key Prefix</th>
                  <th className="px-3 py-2.5 font-medium">Status</th>
                  <th className="px-3 py-2.5 font-medium">Created</th>
                  <th className="px-3 py-2.5 font-medium">Revoked</th>
                  <th className="px-3 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-dp-subtle">
                {keys.map((item) => {
                  const isRevoked = Boolean(item.revokedAt);
                  const isConfirming = confirmRevokeId === item.id;
                  const isRevoking = revokingId === item.id;

                  return (
                    <tr
                      key={item.id}
                      className="text-dp-primary transition-colors hover:bg-dp-elevated/40"
                    >
                      <td className="px-3 py-3 font-medium text-dp-primary">{item.name}</td>
                      <td className="px-3 py-3 font-mono tabular-nums text-dp-accent-ink">
                        {item.keyPrefix}...
                      </td>
                      <td className="px-3 py-3">
                        {isRevoked ? (
                          <span className="inline-flex items-center rounded border border-dp-default bg-dp-elevated px-2 py-0.5 font-mono text-[11px] font-medium text-dp-muted">
                            Revoked
                          </span>
                        ) : (
                          <span className="inline-flex items-center rounded border border-dp-ok-border bg-dp-ok-bg px-2 py-0.5 font-mono text-[11px] font-medium text-dp-ok-ink">
                            Active
                          </span>
                        )}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums text-dp-secondary">
                        {formatTimestamp(item.createdAt)}
                      </td>
                      <td className="px-3 py-3 font-mono tabular-nums text-dp-secondary">
                        {formatTimestamp(item.revokedAt)}
                      </td>
                      <td className="px-3 py-3 text-right">
                        {isRevoked ? (
                          <span className="text-dp-muted">—</span>
                        ) : isConfirming ? (
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              onClick={() => void handleConfirmRevoke(item.id)}
                              disabled={isRevoking}
                              className="rounded bg-dp-err px-2.5 py-1 text-[11px] font-semibold text-dp-surface transition duration-150 hover:opacity-90 disabled:opacity-50"
                            >
                              {isRevoking ? "Revoking..." : "Confirm"}
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmRevokeId(null)}
                              disabled={isRevoking}
                              className="rounded border border-dp-default bg-dp-surface px-2 py-1 text-[11px] font-medium text-dp-secondary transition duration-150 hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary"
                            >
                              Cancel
                            </button>
                          </div>
                        ) : (
                          <button
                            type="button"
                            aria-label={`Revoke ingest key ${item.name}`}
                            onClick={() => {
                              clearRevokeError();
                              setConfirmRevokeId(item.id);
                            }}
                            className="inline-flex items-center gap-1 rounded border border-dp-default bg-dp-surface px-2.5 py-1 text-[11px] font-medium text-dp-secondary transition duration-150 hover:border-dp-err-border hover:bg-dp-err-bg hover:text-dp-err-ink"
                          >
                            <Trash2 className="h-3 w-3" />
                            <span>Revoke</span>
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </div>
      </div>

      {/* Setup snippets */}
      <div className="space-y-4 border-t border-dp-subtle pt-6">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <div className="flex items-center gap-2">
              <Terminal className="h-4 w-4 text-dp-accent-ink" aria-hidden="true" />
              <h3 className="text-base font-semibold tracking-tight text-dp-heading">
                Telemetry Connection Snippets
              </h3>
            </div>
            <p className="mt-1 text-xs text-dp-secondary">
              Pre-filled with your current endpoint (
              <code className="font-mono text-dp-accent-ink">{origin}</code>)
              {revealedKey
                ? ` and newly created key "${revealedKey.key.name}".`
                : ". Create or paste a token to populate snippets."}
            </p>
          </div>

          <div className="w-full sm:w-80">
            <label
              htmlFor="snippet-token-input"
              className="block text-[11px] font-medium text-dp-secondary"
            >
              Token used in snippets
            </label>
            <input
              id="snippet-token-input"
              type="text"
              value={snippetTokenOverride}
              onChange={(e) => setSnippetTokenOverride(e.target.value)}
              placeholder={revealedKey?.token ?? "dpq_... (paste token or create one above)"}
              className="dp-input mt-1 px-3 py-1.5 font-mono text-xs"
            />
          </div>
        </div>

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <SnippetCard
            title="OpenTelemetry SDK (OTLP/HTTP)"
            subtitle="Standard env vars for Node.js, Go, Python, Rust, or Java OTel SDKs"
            code={otlpSdkSnippet}
          />
          <SnippetCard
            title="External OTel Collector"
            subtitle="otlphttp exporter block for forwarding from another OpenTelemetry Collector"
            code={otelCollectorSnippet}
          />
          <SnippetCard
            title="Datadog APM / Logs / Metrics"
            subtitle="Point dd-trace, Datadog Agent, or HTTP shippers over HTTPS"
            code={datadogSnippet}
          />
          <SnippetCard
            title="Quick Verification (curl)"
            subtitle="Send a standard-hex OTLP trace and look it up in Trace Explorer"
            code={curlSmokeSnippet}
          />
          <SnippetCard
            title="Structured Log Investigation"
            subtitle="Export a correlated structured error, then open the matching Logs search"
            code={logSearchSnippet}
          />
          <SnippetCard
            title="First Metric (curl)"
            subtitle="Export one OTLP JSON gauge with a service, unit, and deterministic expected value"
            code={curlMetricSnippet}
          />
        </div>

        <div className="border-y border-dp-subtle py-4">
          <h3 className="text-sm font-semibold text-dp-heading">Reading the first metric</h3>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-xs leading-relaxed text-dp-secondary">
            <li>
              In Metrics Explorer, search for{" "}
              <code className="font-mono text-dp-accent-ink">demo.queue.depth</code> and select
              service <code className="font-mono text-dp-accent-ink">curl-metric-demo</code>.
            </li>
            <li>
              Ingest is accepted immediately, but chart discovery waits for the configured DuckLake
              flush interval (default <strong>1 minute</strong>, up to that delay after the first
              point). Select a window that contains the export timestamp.
            </li>
            <li>
              A <strong>missing</strong> point is an empty chart bucket and renders as null. A{" "}
              <strong>filtered</strong> metric has no matching service, tag, dimension, shape, or
              time range and produces no matching series at all.
            </li>
          </ul>
        </div>

        <div className="dp-card flex flex-col overflow-hidden">
          <div className="flex flex-wrap items-start justify-between gap-3 border-b border-dp-subtle px-4 py-3">
            <div className="flex min-w-0 flex-1 items-start gap-2.5">
              <Server className="mt-0.5 h-4 w-4 shrink-0 text-dp-accent-ink" aria-hidden="true" />
              <div className="min-w-0">
                <h3 className="text-sm font-semibold tracking-tight text-dp-heading">
                  Same-Project Railway Private Network
                </h3>
                <p className="mt-0.5 text-xs text-dp-secondary">
                  Services running in the same Railway project can send OTLP gRPC/HTTP, Datadog
                  APM, and DogStatsD directly to{" "}
                  <code className="dp-code-chip px-1 text-[11px]">
                    otel-collector.railway.internal
                  </code>{" "}
                  without exposing collector ports publicly.
                </p>
              </div>
            </div>
            <CopyButton value={railwayInternalSnippet} />
          </div>
          <pre className="overflow-x-auto bg-dp-inset p-4 font-mono text-xs leading-relaxed text-dp-primary">
            <code>{railwayInternalSnippet}</code>
          </pre>
        </div>
      </div>
    </section>
  );
}
