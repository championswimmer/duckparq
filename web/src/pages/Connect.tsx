import { type FormEvent, useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertCircle,
  AlertTriangle,
  Check,
  Copy,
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

interface RevealedKey {
  key: IngestKey;
  token: string;
}

const MAX_KEY_NAME_LENGTH = 128;

async function copyTextToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall back to execCommand below when clipboard permissions fail.
    }
  }

  if (typeof document === "undefined") return false;
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.opacity = "0";
  document.body.appendChild(textarea);
  textarea.select();
  let copied = false;
  try {
    copied = document.execCommand("copy");
  } catch {
    copied = false;
  } finally {
    document.body.removeChild(textarea);
  }
  return copied;
}

function formatTimestamp(iso: string | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function CopyButton({
  value,
  label = "Copy",
  variant = "default",
}: {
  value: string;
  label?: string;
  variant?: "default" | "primary";
}) {
  const [copied, setCopied] = useState(false);

  async function handleCopy() {
    const ok = await copyTextToClipboard(value);
    if (!ok) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1800);
  }

  return (
    <button
      type="button"
      onClick={() => void handleCopy()}
      className={
        variant === "primary"
          ? "inline-flex items-center gap-1.5 rounded-lg bg-dp-cta px-3 py-1.5 text-xs font-semibold text-dp-cta-ink transition duration-150 hover:bg-dp-cta-hover focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none"
          : "inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-dp-default bg-dp-elevated/60 px-2.5 py-1 text-xs font-medium text-dp-secondary transition duration-150 hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary focus-visible:border-dp-focus focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none"
      }
    >
      {copied ? (
        <>
          <Check className={variant === "primary" ? "h-3.5 w-3.5" : "h-3.5 w-3.5 text-dp-ok"} />
          <span className={variant === "primary" ? undefined : "text-dp-ok-ink"}>Copied</span>
        </>
      ) : (
        <>
          <Copy className="h-3.5 w-3.5" />
          <span>{label}</span>
        </>
      )}
    </button>
  );
}

function SnippetCard({
  title,
  subtitle,
  code,
}: {
  title: string;
  subtitle: string;
  code: string;
}) {
  return (
    <div className="flex flex-col overflow-hidden rounded-xl border border-dp-subtle bg-dp-surface shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
      <div className="flex items-start justify-between gap-3 border-b border-dp-subtle px-4 py-3">
        <div>
          <h3 className="text-sm font-semibold tracking-tight text-dp-heading">{title}</h3>
          <p className="mt-0.5 text-xs text-dp-secondary">{subtitle}</p>
        </div>
        <CopyButton value={code} />
      </div>
      <pre className="flex-1 overflow-x-auto bg-dp-inset p-4 font-mono text-xs leading-relaxed text-dp-primary">
        <code>{code}</code>
      </pre>
    </div>
  );
}

export function Connect() {
  const [status, setStatus] = useState<IngestKeysStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [keyName, setKeyName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const [revealedKey, setRevealedKey] = useState<RevealedKey | null>(null);
  const [snippetTokenOverride, setSnippetTokenOverride] = useState("");

  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const origin = useMemo(() => {
    if (typeof window !== "undefined" && window.location?.origin) {
      return window.location.origin;
    }
    return "https://your-duckparq-domain";
  }, []);

  const loadIngestKeys = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const data = await fetchIngestKeys();
      setStatus(data);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load ingest keys");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadIngestKeys();
  }, [loadIngestKeys]);

  async function handleCreateKey(e: FormEvent) {
    e.preventDefault();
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
      setRevealedKey(created);
      setSnippetTokenOverride(created.token);
      setKeyName("");
      await loadIngestKeys();
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : "Failed to create ingest key");
    } finally {
      setCreating(false);
    }
  }

  async function handleRevokeKey(id: string) {
    setRevokingId(id);
    setRevokeError(null);
    try {
      await revokeIngestKey(id);
      setConfirmRevokeId(null);
      if (revealedKey?.key.id === id) {
        if (snippetTokenOverride === revealedKey.token) {
          setSnippetTokenOverride("");
        }
        setRevealedKey(null);
      }
      await loadIngestKeys();
    } catch (err) {
      setRevokeError(err instanceof Error ? err.message : "Failed to revoke ingest key");
    } finally {
      setRevokingId(null);
    }
  }

  const keys = status?.keys ?? [];
  const activeKeyCount = keys.filter((k) => !k.revokedAt).length;
  const hasUsableKey = activeKeyCount + (status?.envKeyCount ?? 0) > 0;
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

  const curlSmokeSnippet = `curl -fsS -X POST "${origin}/v1/traces" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${snippetToken}" \\
  -d '{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-test"}}]},"scopeSpans":[{"spans":[{"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060708","name":"GET /health","kind":2,"startTimeUnixNano":"'"$(date +%s)000000000"'","endTimeUnixNano":"'"$(date +%s)001000000"'"}]}]}]}'

# Look up trace ID 0102030405060708090a0b0c0d0e0f10 in Trace Explorer`;

  const logSearchSnippet = `TOKEN=${snippetToken}
curl -fsS -X POST "${origin}/v1/logs" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer $TOKEN" \\
  -d '{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-test"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"'"$(date +%s%N)"'","severityText":"ERROR","severityNumber":17,"body":{"kvlistValue":{"values":[{"key":"error","value":{"stringValue":"payment declined"}},{"key":"attempt","value":{"intValue":"3"}}]}},"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060708"}]}]}]}'

# Logs are queryable after the buffer flush (1m by default).
# Open: ${origin}/?view=logs&service=curl-smoke-test&q=payment%20declined&trace_id=0102030405060708090a0b0c0d0e0f10`;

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
    <div className="space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-mist-ink">
            05 // Connect &amp; Ingest Keys
          </p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">
            Connect &amp; Ingest Keys
          </h1>
          <p className="mt-1 text-sm text-dp-secondary">
            Create API keys for external apps and copy pre-configured OpenTelemetry &amp; Datadog
            snippets for{" "}
            <code className="rounded border border-dp-subtle bg-dp-inset px-1.5 py-0.5 font-mono text-xs text-dp-accent-ink">
              {origin}
            </code>
            .
          </p>
        </div>

        <button
          type="button"
          onClick={() => void loadIngestKeys()}
          disabled={loading}
          className="inline-flex items-center gap-1.5 rounded-lg border border-dp-default bg-dp-surface px-3 py-1.5 text-xs font-medium text-dp-secondary transition duration-150 hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
          <span>Refresh</span>
        </button>
      </div>

      {error && (
        <div
          role="alert"
          className="flex items-start gap-2.5 rounded-xl border border-dp-err-border bg-dp-err-bg px-4 py-3 text-xs text-dp-err-ink"
        >
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
          <span>{error}</span>
        </div>
      )}

      {status && !hasUsableKey && (
        <div
          role="status"
          className="flex items-start gap-3 rounded-xl border border-dp-warn-border bg-dp-warn-bg px-4 py-3.5 text-xs text-dp-warn-ink"
        >
          <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-dp-warn-ink" />
          <div className="space-y-1 leading-relaxed">
            <p className="font-semibold text-dp-warn-ink">
              No ingest keys: all ingest requests are being rejected
            </p>
            <p className="text-dp-warn-ink">
              Ingest authentication is always enforced. Create an ingest key below or set{" "}
              <code className="rounded bg-dp-surface/70 px-1 py-0.5 font-mono font-semibold text-dp-warn-ink">
                DUCKPARQ_INGEST_TOKEN
              </code>{" "}
              in the server environment, then point your collector or SDK at it.
            </p>
          </div>
        </div>
      )}

      {/* Live ingest auth status summary */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <div className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
          <div className="flex items-center justify-between gap-2">
            <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-muted">
              Ingest Auth Status
            </p>
            <span
              className={`h-2 w-2 rounded-full ${
                hasUsableKey ? "bg-dp-ok" : "bg-dp-accent"
              }`}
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

        <div className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
          <div className="flex items-center justify-between gap-2">
            <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-muted">
              Active DB Keys
            </p>
            <span className="h-2 w-2 rounded-full bg-dp-accent" aria-hidden="true" />
          </div>
          <p className="mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading">
            {status ? activeKeyCount : "—"}
          </p>
          <p className="mt-1.5 font-mono text-xs text-dp-secondary">
            {status
              ? `${keys.length} total key${keys.length === 1 ? "" : "s"} managed in SQLite`
              : "Loading key store..."}
          </p>
        </div>

        <div className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
          <div className="flex items-center justify-between gap-2">
            <p className="font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-dp-muted">
              Environment Keys
            </p>
            <span className="h-2 w-2 rounded-full bg-dp-mist-ink" aria-hidden="true" />
          </div>
          <p className="mt-2 text-2xl font-semibold tracking-tight tabular-nums text-dp-heading">
            {status ? status.envKeyCount : "—"}
          </p>
          <p className="mt-1.5 font-mono text-xs text-dp-secondary">
            Via <code className="font-mono">DUCKPARQ_INGEST_TOKEN</code> /{" "}
            <code className="font-mono">DUCKPARQ_INGEST_API_KEYS</code>
          </p>
        </div>
      </div>

      {/* Create key + one-time token display */}
      <section className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
        <div className="flex items-center gap-2">
          <KeyRound className="h-4 w-4 text-dp-accent-ink" />
          <h2 className="text-base font-semibold tracking-tight text-dp-heading">
            Ingest API Keys
          </h2>
        </div>
        <p className="mt-1 text-xs text-dp-secondary">
          Tokens are hashed with SHA-256 before storage. Create one key per application or
          environment so you can rotate or revoke access independently.
        </p>

        <form onSubmit={handleCreateKey} className="mt-4 flex flex-col gap-3 sm:flex-row">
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
            className="flex-1 rounded-lg border border-dp-default bg-dp-inset px-3.5 py-2 text-sm text-dp-primary placeholder:text-dp-muted transition duration-150 focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring focus:outline-none"
          />
          <button
            type="submit"
            disabled={creating || !keyName.trim()}
            className="inline-flex items-center justify-center gap-1.5 rounded-lg bg-dp-cta px-4 py-2 text-sm font-semibold text-dp-cta-ink transition duration-150 hover:bg-dp-cta-hover disabled:cursor-not-allowed disabled:bg-dp-elevated disabled:text-dp-muted"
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
            className="mt-3 flex items-start gap-2 rounded-lg border border-dp-err-border bg-dp-err-bg px-3 py-2 text-xs text-dp-err-ink"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{createError}</span>
          </div>
        )}

        {revealedKey && (
          <div
            role="status"
            className="mt-4 rounded-xl border border-dp-warn-border bg-dp-warn-bg p-4 text-dp-warn-ink"
          >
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
                onClick={() => setRevealedKey(null)}
                aria-label="Dismiss one-time token banner"
                className="rounded p-1 text-dp-warn-ink/80 transition duration-150 hover:bg-dp-butter-soft hover:text-dp-warn-ink"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dp-warn-border bg-dp-inset px-3.5 py-2.5">
              <code className="break-all font-mono text-xs text-dp-primary">
                {revealedKey.token}
              </code>
              <CopyButton value={revealedKey.token} label="Copy token" variant="primary" />
            </div>
          </div>
        )}

        {revokeError && (
          <div
            role="alert"
            className="mt-4 flex items-start gap-2 rounded-lg border border-dp-err-border bg-dp-err-bg px-3 py-2 text-xs text-dp-err-ink"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{revokeError}</span>
          </div>
        )}

        <div className="mt-5 overflow-x-auto">
          {loading && !status ? (
            <div className="flex items-center gap-2 py-6 font-mono text-xs text-dp-secondary">
              <Loader2 className="h-4 w-4 animate-spin text-dp-accent" />
              <span>Loading ingest keys...</span>
            </div>
          ) : keys.length === 0 ? (
            <div className="rounded-lg border border-dashed border-dp-default bg-dp-inset px-4 py-6 text-center text-xs text-dp-secondary">
              No database ingest keys created yet. Create one above to authenticate external apps.
            </div>
          ) : (
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-dp-subtle font-mono text-[11px] uppercase tracking-[0.06em] text-dp-muted">
                  <th className="py-2.5 pr-4 font-medium">Name</th>
                  <th className="py-2.5 pr-4 font-medium">Key Prefix</th>
                  <th className="py-2.5 pr-4 font-medium">Status</th>
                  <th className="py-2.5 pr-4 font-medium">Created</th>
                  <th className="py-2.5 pr-4 font-medium">Revoked</th>
                  <th className="py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-dp-subtle">
                {keys.map((item) => {
                  const isRevoked = Boolean(item.revokedAt);
                  const isConfirming = confirmRevokeId === item.id;
                  const isRevoking = revokingId === item.id;

                  return (
                    <tr key={item.id} className="text-dp-primary transition-colors hover:bg-dp-elevated/40">
                      <td className="py-3 pr-4 font-medium text-dp-primary">{item.name}</td>
                      <td className="py-3 pr-4 font-mono tabular-nums text-dp-accent-ink">
                        {item.keyPrefix}...
                      </td>
                      <td className="py-3 pr-4">
                        {isRevoked ? (
                          <span className="inline-flex items-center rounded-full border border-dp-default bg-dp-elevated px-2 py-0.5 font-mono text-[11px] font-medium text-dp-muted">
                            Revoked
                          </span>
                        ) : (
                          <span className="inline-flex items-center rounded-full border border-dp-ok-border bg-dp-ok-bg px-2 py-0.5 font-mono text-[11px] font-medium text-dp-ok-ink">
                            Active
                          </span>
                        )}
                      </td>
                      <td className="py-3 pr-4 font-mono tabular-nums text-dp-secondary">
                        {formatTimestamp(item.createdAt)}
                      </td>
                      <td className="py-3 pr-4 font-mono tabular-nums text-dp-secondary">
                        {formatTimestamp(item.revokedAt)}
                      </td>
                      <td className="py-3 text-right">
                        {isRevoked ? (
                          <span className="text-dp-muted">—</span>
                        ) : isConfirming ? (
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              onClick={() => void handleRevokeKey(item.id)}
                              disabled={isRevoking}
                              className="rounded-md bg-dp-err px-2.5 py-1 text-[11px] font-semibold text-dp-surface transition duration-150 hover:opacity-90 disabled:opacity-50"
                            >
                              {isRevoking ? "Revoking..." : "Confirm"}
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmRevokeId(null)}
                              disabled={isRevoking}
                              className="rounded-md border border-dp-default bg-dp-surface px-2 py-1 text-[11px] font-medium text-dp-secondary transition duration-150 hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary"
                            >
                              Cancel
                            </button>
                          </div>
                        ) : (
                          <button
                            type="button"
                            onClick={() => {
                              setRevokeError(null);
                              setConfirmRevokeId(item.id);
                            }}
                            className="inline-flex items-center gap-1 rounded-md border border-dp-default bg-dp-surface px-2.5 py-1 text-[11px] font-medium text-dp-secondary transition duration-150 hover:border-dp-err-border hover:bg-dp-err-bg hover:text-dp-err-ink"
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
      </section>

      {/* Setup snippets */}
      <section className="space-y-4">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <div className="flex items-center gap-2">
              <Terminal className="h-4 w-4 text-dp-accent-ink" />
              <h2 className="text-base font-semibold tracking-tight text-dp-heading">
                Telemetry Connection Snippets
              </h2>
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
              className="mt-1 w-full rounded-lg border border-dp-default bg-dp-inset px-3 py-1.5 font-mono text-xs text-dp-primary placeholder:text-dp-muted transition duration-150 focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring focus:outline-none"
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

        <div className="rounded-xl border border-dp-subtle bg-dp-surface p-4">
          <h3 className="text-sm font-semibold text-dp-heading">Reading the first metric</h3>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-xs leading-relaxed text-dp-secondary">
            <li>
              In Metrics Explorer, search for <code className="font-mono text-dp-accent-ink">demo.queue.depth</code> and select service{" "}
              <code className="font-mono text-dp-accent-ink">curl-metric-demo</code>.
            </li>
            <li>
              Ingest is accepted immediately, but chart discovery waits for the configured DuckLake
              flush interval (default <strong>1 minute</strong>, up to that delay after the first
              point). Select a window that contains the export timestamp.
            </li>
            <li>
              A <strong>missing</strong> point is an empty chart bucket and renders as null. A
              <strong>filtered</strong> metric has no matching service, tag, dimension, shape, or
              time range and produces no matching series at all.
            </li>
          </ul>
        </div>

        <div className="rounded-xl border border-dp-subtle bg-dp-surface p-5 shadow-[0_1px_2px_rgba(17,24,36,0.06)] dark:shadow-none">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex items-start gap-2.5">
              <Server className="mt-0.5 h-4 w-4 shrink-0 text-dp-accent-ink" />
              <div>
                <h3 className="text-sm font-semibold tracking-tight text-dp-heading">
                  Same-Project Railway Private Network
                </h3>
                <p className="mt-0.5 text-xs text-dp-secondary">
                  Services running in the same Railway project can send OTLP gRPC/HTTP, Datadog
                  APM, and DogStatsD directly to{" "}
                  <code className="rounded border border-dp-subtle bg-dp-inset px-1 py-0.5 font-mono text-[11px] text-dp-accent-ink">
                    otel-collector.railway.internal
                  </code>{" "}
                  without exposing collector ports publicly.
                </p>
              </div>
            </div>
            <CopyButton value={railwayInternalSnippet} />
          </div>
          <pre className="mt-3 overflow-x-auto rounded-lg border border-dp-subtle bg-dp-inset p-3.5 font-mono text-xs leading-relaxed text-dp-primary">
            <code>{railwayInternalSnippet}</code>
          </pre>
        </div>
      </section>
    </div>
  );
}
