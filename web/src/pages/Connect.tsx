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
          ? "inline-flex items-center gap-1.5 rounded-lg bg-amber-400 px-3 py-1.5 text-xs font-semibold text-zinc-950 transition hover:bg-amber-300"
          : "inline-flex items-center gap-1.5 rounded-lg border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-xs font-medium text-zinc-200 transition hover:border-zinc-600 hover:bg-zinc-800"
      }
    >
      {copied ? (
        <>
          <Check className="h-3.5 w-3.5 text-emerald-500" />
          <span>Copied</span>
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
    <div className="flex flex-col rounded-xl border border-zinc-800 bg-zinc-900/60">
      <div className="flex items-start justify-between gap-3 border-b border-zinc-800/80 px-4 py-3">
        <div>
          <h3 className="text-sm font-medium text-zinc-100">{title}</h3>
          <p className="mt-0.5 text-xs text-zinc-400">{subtitle}</p>
        </div>
        <CopyButton value={code} />
      </div>
      <pre className="overflow-x-auto p-4 font-mono text-xs leading-relaxed text-zinc-200">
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
  -d '{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"curl-smoke-test"}}]},"scopeSpans":[{"spans":[{"traceId":"AQIDBAUGBwgJCgsMDQ4PEA==","spanId":"AQIDBAUGBwg=","name":"GET /health","kind":2,"startTimeUnixNano":"'"$(date +%s)000000000"'","endTimeUnixNano":"'"$(date +%s)001000000"'"}]}]}]}'`;

  const railwayInternalSnippet = `OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector.railway.internal:4318
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
# Or OTLP gRPC: http://otel-collector.railway.internal:4317
DD_TRACE_AGENT_URL=http://otel-collector.railway.internal:8126
DD_DOGSTATSD_URL=udp://otel-collector.railway.internal:8125`;

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-zinc-100">
            Connect &amp; Ingest Keys
          </h1>
          <p className="mt-1 text-sm text-zinc-400">
            Create API keys for external apps and copy pre-configured OpenTelemetry &amp; Datadog
            snippets for <span className="font-mono text-zinc-200">{origin}</span>.
          </p>
        </div>

        <button
          type="button"
          onClick={() => void loadIngestKeys()}
          disabled={loading}
          className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-800 bg-zinc-900/80 px-3 py-1.5 text-xs font-medium text-zinc-300 transition hover:border-zinc-700 hover:bg-zinc-800 hover:text-zinc-100 disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
          <span>Refresh</span>
        </button>
      </div>

      {error && (
        <div
          role="alert"
          className="flex items-start gap-2.5 rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-200"
        >
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
          <span>{error}</span>
        </div>
      )}

      {status && !status.ingestAuthActive && (
        <div
          role="status"
          className="flex items-start gap-3 rounded-xl border border-amber-400/40 bg-amber-400/10 px-4 py-3.5 text-xs text-amber-100"
        >
          <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-400" />
          <div className="space-y-1 leading-relaxed">
            <p className="font-semibold text-amber-300">
              Warning: Ingest endpoints are currently unauthenticated
            </p>
            <p className="text-amber-200/90">
              Any client that can reach <code className="font-mono">/v1/*</code> can currently send
              telemetry without an API key. Create an ingest key below or set{" "}
              <code className="font-mono">DUCKPARQ_INGEST_AUTH_REQUIRED=true</code> in the server
              environment to require authentication.
            </p>
          </div>
        </div>
      )}

      {/* Live ingest auth status summary */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-4">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
            Ingest Auth Status
          </p>
          <div className="mt-2 flex items-center gap-2">
            {loading && !status ? (
              <Loader2 className="h-4 w-4 animate-spin text-zinc-400" />
            ) : status?.ingestAuthActive ? (
              <>
                <ShieldCheck className="h-5 w-5 text-emerald-400" />
                <span className="text-lg font-semibold text-emerald-300">Protected</span>
              </>
            ) : (
              <>
                <AlertTriangle className="h-5 w-5 text-amber-400" />
                <span className="text-lg font-semibold text-amber-300">Open (Unauthenticated)</span>
              </>
            )}
          </div>
          <p className="mt-1 text-xs text-zinc-500">
            {status?.ingestAuthRequired
              ? "DUCKPARQ_INGEST_AUTH_REQUIRED=true (enforced)"
              : "DUCKPARQ_INGEST_AUTH_REQUIRED=false (activates when keys exist)"}
          </p>
        </div>

        <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-4">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
            Active DB Keys
          </p>
          <p className="mt-2 text-2xl font-semibold text-zinc-100">
            {status ? activeKeyCount : "—"}
          </p>
          <p className="mt-1 text-xs text-zinc-500">
            {status
              ? `${keys.length} total key${keys.length === 1 ? "" : "s"} managed in SQLite`
              : "Loading key store..."}
          </p>
        </div>

        <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-4">
          <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
            Environment Keys
          </p>
          <p className="mt-2 text-2xl font-semibold text-zinc-100">
            {status ? status.envKeyCount : "—"}
          </p>
          <p className="mt-1 text-xs text-zinc-500">
            Via <code className="font-mono">DUCKPARQ_INGEST_TOKEN</code> /{" "}
            <code className="font-mono">DUCKPARQ_INGEST_API_KEYS</code>
          </p>
        </div>
      </div>

      {/* Create key + one-time token display */}
      <section className="rounded-xl border border-zinc-800 bg-zinc-900/60 p-5">
        <div className="flex items-center gap-2">
          <KeyRound className="h-4 w-4 text-amber-400" />
          <h2 className="text-base font-semibold text-zinc-100">Ingest API Keys</h2>
        </div>
        <p className="mt-1 text-xs text-zinc-400">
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
            className="flex-1 rounded-lg border border-zinc-800 bg-zinc-950 px-3.5 py-2 text-sm text-zinc-100 placeholder-zinc-600 focus:border-amber-400/70 focus:outline-none"
          />
          <button
            type="submit"
            disabled={creating || !keyName.trim()}
            className="inline-flex items-center justify-center gap-1.5 rounded-lg bg-amber-400 px-4 py-2 text-sm font-semibold text-zinc-950 transition hover:bg-amber-300 disabled:cursor-not-allowed disabled:bg-zinc-800 disabled:text-zinc-500"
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
            className="mt-3 flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
            <span>{createError}</span>
          </div>
        )}

        {revealedKey && (
          <div
            role="status"
            className="mt-4 rounded-xl border border-amber-400/40 bg-amber-400/10 p-4"
          >
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="flex items-start gap-2.5">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-400" />
                <div>
                  <p className="text-sm font-semibold text-amber-200">
                    Copy your new ingest key for &ldquo;{revealedKey.key.name}&rdquo;
                  </p>
                  <p className="mt-0.5 text-xs text-amber-200/80">
                    This <code className="font-mono">dpq_...</code> token is shown only once and
                    cannot be retrieved again after you dismiss this notice or leave the page.
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setRevealedKey(null)}
                aria-label="Dismiss one-time token banner"
                className="rounded p-1 text-amber-300/70 transition hover:bg-amber-400/10 hover:text-amber-200"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-400/30 bg-zinc-950/90 px-3.5 py-2.5">
              <code className="break-all font-mono text-xs text-amber-200">
                {revealedKey.token}
              </code>
              <CopyButton value={revealedKey.token} label="Copy token" variant="primary" />
            </div>
          </div>
        )}

        {revokeError && (
          <div
            role="alert"
            className="mt-4 flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
            <span>{revokeError}</span>
          </div>
        )}

        <div className="mt-5 overflow-x-auto">
          {loading && !status ? (
            <div className="flex items-center gap-2 py-6 text-xs text-zinc-400">
              <Loader2 className="h-4 w-4 animate-spin text-amber-400" />
              <span>Loading ingest keys...</span>
            </div>
          ) : keys.length === 0 ? (
            <div className="rounded-lg border border-dashed border-zinc-800 bg-zinc-950/50 px-4 py-6 text-center text-xs text-zinc-500">
              No database ingest keys created yet. Create one above to authenticate external apps.
            </div>
          ) : (
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-zinc-800 text-zinc-400">
                  <th className="py-2.5 pr-4 font-medium">Name</th>
                  <th className="py-2.5 pr-4 font-medium">Key Prefix</th>
                  <th className="py-2.5 pr-4 font-medium">Status</th>
                  <th className="py-2.5 pr-4 font-medium">Created</th>
                  <th className="py-2.5 pr-4 font-medium">Revoked</th>
                  <th className="py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {keys.map((item) => {
                  const isRevoked = Boolean(item.revokedAt);
                  const isConfirming = confirmRevokeId === item.id;
                  const isRevoking = revokingId === item.id;

                  return (
                    <tr key={item.id} className="text-zinc-200">
                      <td className="py-3 pr-4 font-medium text-zinc-100">{item.name}</td>
                      <td className="py-3 pr-4 font-mono text-zinc-300">{item.keyPrefix}...</td>
                      <td className="py-3 pr-4">
                        {isRevoked ? (
                          <span className="inline-flex items-center rounded-full border border-zinc-700 bg-zinc-800/80 px-2 py-0.5 text-[11px] font-medium text-zinc-400">
                            Revoked
                          </span>
                        ) : (
                          <span className="inline-flex items-center rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                            Active
                          </span>
                        )}
                      </td>
                      <td className="py-3 pr-4 text-zinc-400">
                        {formatTimestamp(item.createdAt)}
                      </td>
                      <td className="py-3 pr-4 text-zinc-400">
                        {formatTimestamp(item.revokedAt)}
                      </td>
                      <td className="py-3 text-right">
                        {isRevoked ? (
                          <span className="text-zinc-600">—</span>
                        ) : isConfirming ? (
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              onClick={() => void handleRevokeKey(item.id)}
                              disabled={isRevoking}
                              className="rounded-md bg-rose-500 px-2.5 py-1 text-[11px] font-semibold text-white transition hover:bg-rose-400 disabled:opacity-50"
                            >
                              {isRevoking ? "Revoking..." : "Confirm"}
                            </button>
                            <button
                              type="button"
                              onClick={() => setConfirmRevokeId(null)}
                              disabled={isRevoking}
                              className="rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-[11px] text-zinc-300 transition hover:bg-zinc-800"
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
                            className="inline-flex items-center gap-1 rounded-md border border-zinc-800 bg-zinc-950 px-2.5 py-1 text-[11px] font-medium text-zinc-300 transition hover:border-rose-500/40 hover:bg-rose-500/10 hover:text-rose-200"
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
              <Terminal className="h-4 w-4 text-amber-400" />
              <h2 className="text-base font-semibold text-zinc-100">
                Telemetry Connection Snippets
              </h2>
            </div>
            <p className="mt-1 text-xs text-zinc-400">
              Pre-filled with your current endpoint (<code className="font-mono">{origin}</code>)
              {revealedKey
                ? ` and newly created key "${revealedKey.key.name}".`
                : ". Create or paste a token to populate snippets."}
            </p>
          </div>

          <div className="w-full sm:w-80">
            <label
              htmlFor="snippet-token-input"
              className="block text-[11px] font-medium text-zinc-400"
            >
              Token used in snippets
            </label>
            <input
              id="snippet-token-input"
              type="text"
              value={snippetTokenOverride}
              onChange={(e) => setSnippetTokenOverride(e.target.value)}
              placeholder={revealedKey?.token ?? "dpq_... (paste token or create one above)"}
              className="mt-1 w-full rounded-lg border border-zinc-800 bg-zinc-950 px-3 py-1.5 font-mono text-xs text-zinc-100 placeholder-zinc-600 focus:border-amber-400/70 focus:outline-none"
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
            subtitle="Send a sample OTLP trace span immediately and verify ingestion"
            code={curlSmokeSnippet}
          />
        </div>

        <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex items-start gap-2.5">
              <Server className="mt-0.5 h-4 w-4 shrink-0 text-amber-400" />
              <div>
                <h3 className="text-sm font-medium text-zinc-100">
                  Same-Project Railway Private Network
                </h3>
                <p className="mt-0.5 text-xs text-zinc-400">
                  Services running in the same Railway project can send OTLP gRPC/HTTP, Datadog
                  APM, and DogStatsD directly to{" "}
                  <code className="font-mono text-zinc-200">otel-collector.railway.internal</code>{" "}
                  without exposing collector ports publicly.
                </p>
              </div>
            </div>
            <CopyButton value={railwayInternalSnippet} />
          </div>
          <pre className="mt-3 overflow-x-auto rounded-lg border border-zinc-800/80 bg-zinc-950/70 p-3 font-mono text-xs leading-relaxed text-zinc-300">
            <code>{railwayInternalSnippet}</code>
          </pre>
        </div>
      </section>
    </div>
  );
}
