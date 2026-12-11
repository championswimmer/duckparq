import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import {
  AlertCircle,
  AlertTriangle,
  Bot,
  Loader2,
  Plus,
  RefreshCw,
  Trash2,
  X,
} from "lucide-react";
import {
  type AgentKey,
  type AgentKeysStatus,
  createAgentKey,
  fetchAgentKeys,
  revokeAgentKey,
} from "../lib/auth";
import {
  CopyButton,
  MAX_KEY_NAME_LENGTH,
  SnippetCard,
  formatTimestamp,
} from "./ConnectShared";

export interface RevealedAgentKey {
  key: AgentKey;
  token: string;
}

export interface AgentKeysState {
  status: AgentKeysStatus | null;
  loading: boolean;
  error: string | null;
  keyName: string;
  setKeyName: (name: string) => void;
  creating: boolean;
  createError: string | null;
  revealed: RevealedAgentKey | null;
  revokingId: string | null;
  revokeError: string | null;
  clearRevokeError: () => void;
  load: () => Promise<void>;
  createKey: () => Promise<void>;
  dismissRevealed: () => void;
  revokeKey: (id: string) => Promise<boolean>;
}

const KEY_PLACEHOLDER = "<AGENT_KEY>";

/** Holds read-only MCP agent key state across Connect subsection switches without persisting secrets. */
export function useAgentKeysState(active: boolean): AgentKeysState {
  const [status, setStatus] = useState<AgentKeysStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [keyName, setKeyName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);
  const [revealed, setRevealed] = useState<RevealedAgentKey | null>(null);

  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const mountedRef = useRef(true);
  const hasLoadedRef = useRef(false);
  const loadSeqRef = useRef(0);
  const revealedRef = useRef<RevealedAgentKey | null>(null);
  revealedRef.current = revealed;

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
      const data = await fetchAgentKeys();
      if (!mountedRef.current || loadSeqRef.current !== seq) return;
      setStatus(data);
    } catch (err) {
      if (!mountedRef.current || loadSeqRef.current !== seq) return;
      setError(err instanceof Error ? err.message : "Failed to load agent keys");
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
      setCreateError("Please enter a descriptive name for this agent key.");
      return;
    }
    if (trimmed.length > MAX_KEY_NAME_LENGTH) {
      setCreateError(`Key name must be ${MAX_KEY_NAME_LENGTH} characters or fewer.`);
      return;
    }

    setCreating(true);
    setCreateError(null);
    try {
      const created = await createAgentKey(trimmed);
      if (!mountedRef.current) return;
      setRevealed(created);
      setKeyName("");
      await load();
    } catch (err) {
      if (!mountedRef.current) return;
      setCreateError(err instanceof Error ? err.message : "Failed to create agent key");
    } finally {
      if (mountedRef.current) {
        setCreating(false);
      }
    }
  }, [keyName, load]);

  const dismissRevealed = useCallback(() => {
    setRevealed(null);
  }, []);

  const revokeKey = useCallback(
    async (id: string) => {
      setRevokingId(id);
      setRevokeError(null);
      try {
        await revokeAgentKey(id);
        if (!mountedRef.current) return false;
        if (revealedRef.current?.key.id === id) {
          setRevealed(null);
        }
        await load();
        return true;
      } catch (err) {
        if (!mountedRef.current) return false;
        setRevokeError(err instanceof Error ? err.message : "Failed to revoke agent key");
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
    revealed,
    revokingId,
    revokeError,
    clearRevokeError,
    load,
    createKey,
    dismissRevealed,
    revokeKey,
  };
}

export function AgentAccess({
  origin,
  state,
}: {
  origin: string;
  state: AgentKeysState;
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
    revealed,
    revokingId,
    revokeError,
    clearRevokeError,
    load,
    createKey,
    dismissRevealed,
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
  const token = revealed?.token ?? KEY_PLACEHOLDER;

  const claudeCodeSnippet = `claude mcp add --transport http duckparq ${origin}/mcp --header "Authorization: Bearer ${token}"`;
  const stdioSnippet = `# Local stdio server (duckparq-mcp) talking to this instance over REST
DUCKPARQ_URL=${origin}
DUCKPARQ_AGENT_KEY=${token}`;

  return (
    <section className="space-y-4" aria-labelledby="agent-access-heading">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <Bot className="h-4 w-4 text-dp-accent-ink" aria-hidden="true" />
            <h2
              id="agent-access-heading"
              className="text-base font-semibold tracking-tight text-dp-heading"
            >
              AI agent access (MCP)
            </h2>
          </div>
          <p className="mt-1 max-w-3xl text-xs text-dp-secondary">
            Agent keys (<code className="font-mono text-dp-accent-ink">dpqa_...</code>) give coding
            agents and other MCP clients read-only access to services, metrics, logs, and traces at{" "}
            <code className="font-mono text-dp-accent-ink">{origin}/mcp</code>. They cannot ingest
            data or change settings, and are separate from ingest keys.
          </p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          disabled={loading}
          className="dp-btn-secondary shrink-0 px-3 py-1.5"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
          <span>Refresh agent keys</span>
        </button>
      </div>

      {error && (
        <div role="alert" className="dp-alert-err flex items-start gap-2.5">
          <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
          <span>{error}</span>
        </div>
      )}

      <div className="space-y-4">
        <div className="flex flex-wrap items-baseline justify-between gap-3 border-y border-dp-subtle py-3.5">
          <div>
            <p className="dp-label">Active Agent Keys</p>
            <p className="mt-1 font-mono text-xs text-dp-secondary">
              {status
                ? `${keys.length} total key${keys.length === 1 ? "" : "s"} managed in SQLite`
                : "Loading key store..."}
            </p>
          </div>
          <p className="text-2xl font-semibold tracking-tight tabular-nums text-dp-heading">
            {status ? activeKeyCount : "—"}
          </p>
        </div>

        <form onSubmit={handleSubmit} className="flex flex-col gap-3 sm:flex-row">
          <label htmlFor="agent-key-name" className="sr-only">
            Agent key name
          </label>
          <input
            id="agent-key-name"
            type="text"
            value={keyName}
            onChange={(e) => setKeyName(e.target.value)}
            maxLength={MAX_KEY_NAME_LENGTH}
            placeholder="e.g. claude-code-laptop, codex-ci"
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
            <span>{creating ? "Creating..." : "Create Agent Key"}</span>
          </button>
        </form>

        {createError && (
          <div role="alert" className="dp-alert-err flex items-start gap-2 px-3 py-2">
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{createError}</span>
          </div>
        )}

        {revealed && (
          <div role="status" className="dp-alert-warn p-4">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="flex items-start gap-2.5">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-dp-warn-ink" />
                <div>
                  <p className="text-sm font-semibold text-dp-warn-ink">
                    Copy your new agent key for &ldquo;{revealed.key.name}&rdquo;
                  </p>
                  <p className="mt-0.5 text-xs text-dp-warn-ink">
                    This <code className="font-mono font-semibold">dpqa_...</code> token is shown
                    only once and cannot be retrieved again after you dismiss this notice or leave
                    the page.
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={dismissRevealed}
                aria-label="Dismiss one-time agent token banner"
                className="rounded p-1 text-dp-warn-ink/80 transition duration-150 hover:bg-dp-butter-soft hover:text-dp-warn-ink"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 rounded border border-dp-warn-border bg-dp-inset px-3.5 py-2.5">
              <code
                className="break-all font-mono text-xs text-dp-primary"
                data-testid="agent-token"
              >
                {revealed.token}
              </code>
              <CopyButton value={revealed.token} label="Copy token" variant="primary" />
            </div>
          </div>
        )}

        {revokeError && (
          <div role="alert" className="dp-alert-err flex items-start gap-2 px-3 py-2">
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{revokeError}</span>
          </div>
        )}

        <div className="overflow-x-auto border-y border-dp-subtle">
          {loading && !status ? (
            <div className="flex items-center gap-2 py-6 font-mono text-xs text-dp-secondary">
              <Loader2 className="h-4 w-4 animate-spin text-dp-accent" />
              <span>Loading agent keys...</span>
            </div>
          ) : keys.length === 0 ? (
            <div className="px-4 py-8 text-center text-xs text-dp-secondary">
              No agent keys created yet. Create one above to let an AI agent query this instance.
            </div>
          ) : (
            <table aria-label="Agent keys" className="w-full border-collapse text-left text-xs">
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
                    <tr key={item.id} className="text-dp-primary transition-colors hover:bg-dp-elevated/40">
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
                            aria-label={`Revoke agent key ${item.name}`}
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

      <p className="text-xs text-dp-secondary">
        Snippets use <code className="font-mono text-dp-accent-ink">{origin}</code>
        {revealed
          ? ` and your newly created key "${revealed.key.name}".`
          : ` with the placeholder ${KEY_PLACEHOLDER}; create a key above to fill it in.`}{" "}
        Codex and agy setup is covered in{" "}
        <code className="dp-code-chip">docs/mcp.md</code>.
      </p>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <SnippetCard
          title="Claude Code (remote MCP)"
          subtitle="Register this instance as an HTTP MCP server with a bearer agent key"
          code={claudeCodeSnippet}
        />
        <SnippetCard
          title="stdio alternative"
          subtitle="Run duckparq-mcp locally; it reads these env vars and calls the REST API"
          code={stdioSnippet}
        />
      </div>
    </section>
  );
}
