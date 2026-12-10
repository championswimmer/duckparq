import { useCallback, useEffect, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  FileText,
  GitBranch,
  KeyRound,
  LineChart,
  Loader2,
  LogOut,
  RefreshCw,
  WifiOff,
  X,
} from "lucide-react";
import { Overview } from "./pages/Overview";
import { Traces } from "./pages/Traces";
import { Metrics } from "./pages/Metrics";
import { Logs } from "./pages/Logs";
import { Connect } from "./pages/Connect";
import { Onboarding } from "./pages/Onboarding";
import { Login } from "./pages/Login";
import { type AuthStatus, fetchAuthStatus, logoutAdmin } from "./lib/auth";

type Tab = "overview" | "traces" | "metrics" | "logs" | "connect";

interface HealthState {
  status: string;
  s3Enabled: boolean;
}

const NAV_ITEMS: { id: Tab; label: string; icon: typeof Activity }[] = [
  { id: "overview", label: "Overview", icon: Activity },
  { id: "traces", label: "Traces", icon: GitBranch },
  { id: "metrics", label: "Metrics", icon: LineChart },
  { id: "logs", label: "Logs", icon: FileText },
  { id: "connect", label: "Connect", icon: KeyRound },
];

export function App() {
  const [tab, setTab] = useState<Tab>("overview");
  const [health, setHealth] = useState<HealthState | null>(null);
  const [auth, setAuth] = useState<AuthStatus | null>(null);
  const [authLoading, setAuthLoading] = useState(true);
  const [authError, setAuthError] = useState<string | null>(null);
  const [loggingOut, setLoggingOut] = useState(false);
  const [envWarningDismissed, setEnvWarningDismissed] = useState(false);
  const requestSeqRef = useRef(0);

  const refreshHealth = useCallback(async (seq: number) => {
    try {
      const res = await fetch("/api/v1/health", { credentials: "same-origin" });
      if (!res.ok) {
        if (requestSeqRef.current === seq) setHealth(null);
        return;
      }
      const data = (await res.json()) as { status?: string; s3Enabled?: boolean };
      if (requestSeqRef.current === seq && data) {
        setHealth({ status: data.status ?? "ok", s3Enabled: Boolean(data.s3Enabled) });
      }
    } catch {
      if (requestSeqRef.current === seq) setHealth(null);
    }
  }, []);

  const refreshAuth = useCallback(async () => {
    const seq = ++requestSeqRef.current;
    setAuthLoading(true);
    setAuthError(null);

    const healthPromise = refreshHealth(seq);

    try {
      const status = await fetchAuthStatus();
      if (requestSeqRef.current === seq) {
        setAuth(status);
        setAuthError(null);
      }
    } catch (err) {
      if (requestSeqRef.current === seq) {
        setAuth(null);
        setAuthError(
          err instanceof Error ? err.message : "Unable to reach the duckparq backend.",
        );
      }
    } finally {
      await healthPromise;
      if (requestSeqRef.current === seq) {
        setAuthLoading(false);
      }
    }
  }, [refreshHealth]);

  useEffect(() => {
    void refreshAuth();
    return () => {
      requestSeqRef.current += 1;
    };
  }, [refreshAuth]);

  function handleAuthenticated(status: AuthStatus) {
    setAuth(status);
    setAuthError(null);
    setAuthLoading(false);
    void refreshHealth(requestSeqRef.current);
  }

  async function handleLogout() {
    setLoggingOut(true);
    try {
      await logoutAdmin();
      setAuth({ initialized: true, authenticated: false });
    } catch {
      await refreshAuth();
    } finally {
      setLoggingOut(false);
    }
  }

  if (authLoading && !auth) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-zinc-950 px-4 text-zinc-100">
        <div className="flex flex-col items-center gap-3 text-center">
          <img src="/favicon.svg" alt="duckparq logo" className="h-10 w-10" />
          <div className="flex items-center gap-2 text-sm text-zinc-400">
            <Loader2 className="h-4 w-4 animate-spin text-amber-400" />
            <span>Connecting to duckparq...</span>
          </div>
        </div>
      </div>
    );
  }

  if (authError || !auth) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-zinc-950 px-4 text-zinc-100">
        <div className="w-full max-w-md rounded-2xl border border-zinc-800 bg-zinc-900/70 p-6 text-center shadow-2xl sm:p-8">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-full border border-zinc-800 bg-zinc-950">
            <WifiOff className="h-5 w-5 text-amber-400" />
          </div>
          <h1 className="mt-4 text-lg font-semibold text-zinc-100">Backend Unreachable</h1>
          <p className="mt-1.5 text-xs leading-relaxed text-zinc-400">
            {authError || "Could not verify authentication status with the duckparq server."}
          </p>
          <button
            type="button"
            onClick={() => void refreshAuth()}
            disabled={authLoading}
            className="mt-5 inline-flex items-center gap-2 rounded-lg bg-amber-400 px-4 py-2 text-sm font-semibold text-zinc-950 transition hover:bg-amber-300 disabled:opacity-60"
          >
            <RefreshCw className={`h-4 w-4 ${authLoading ? "animate-spin" : ""}`} />
            <span>Retry</span>
          </button>
        </div>
      </div>
    );
  }

  if (!auth.initialized) {
    return (
      <Onboarding
        onAuthenticated={handleAuthenticated}
        onAlreadyInitialized={() => void refreshAuth()}
      />
    );
  }

  if (!auth.authenticated) {
    return <Login onAuthenticated={handleAuthenticated} />;
  }

  return (
    <div className="min-h-screen bg-zinc-950 text-zinc-100">
      <header className="border-b border-zinc-800/80 bg-zinc-950/90 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-4 py-3 sm:px-6">
          <div className="flex items-center gap-3">
            <img src="/favicon.svg" alt="duckparq logo" className="h-8 w-8" />
            <div>
              <span className="text-base font-semibold tracking-tight">duckparq</span>
              <span className="ml-2 rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-400">
                skeleton
              </span>
            </div>
          </div>

          <nav className="flex items-center gap-1">
            {NAV_ITEMS.map((item) => {
              const Icon = item.icon;
              const isActive = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setTab(item.id)}
                  className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm transition ${
                    isActive
                      ? "bg-zinc-800 text-amber-300"
                      : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
                  }`}
                >
                  <Icon className="h-4 w-4" />
                  <span>{item.label}</span>
                </button>
              );
            })}
          </nav>

          <div className="flex items-center gap-3 text-xs">
            <div className="flex items-center gap-2">
              <span
                className={`h-2 w-2 rounded-full ${
                  health?.status === "ok" ? "bg-emerald-400" : "bg-zinc-600"
                }`}
              />
              <span className="text-zinc-400">
                {health?.status === "ok"
                  ? `API online · S3 ${health.s3Enabled ? "on" : "stub"}`
                  : "API offline"}
              </span>
            </div>

            <button
              type="button"
              onClick={() => void handleLogout()}
              disabled={loggingOut}
              className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-800 bg-zinc-900/80 px-2.5 py-1 text-xs font-medium text-zinc-300 transition hover:border-zinc-700 hover:bg-zinc-800 hover:text-zinc-100 disabled:opacity-50"
            >
              <LogOut className="h-3.5 w-3.5" />
              <span>{loggingOut ? "Signing out..." : "Sign out"}</span>
            </button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl px-4 py-6 sm:px-6">
        {auth.envPasswordActive && !envWarningDismissed && (
          <div
            role="status"
            className="mb-5 flex items-start justify-between gap-3 rounded-xl border border-amber-400/30 bg-amber-400/10 px-4 py-3 text-xs text-amber-200"
          >
            <div className="flex items-start gap-2.5">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-400" />
              <p className="leading-relaxed">
                <span className="font-semibold text-amber-300">DUCKPARQ_ADMIN_PASSWORD</span> is
                currently set in plaintext in the server environment. Now that the salted hash is
                persisted in the local DB, consider unsetting it or relying on Trust-on-First-Use
                setup.
              </p>
            </div>
            <button
              type="button"
              onClick={() => setEnvWarningDismissed(true)}
              aria-label="Dismiss warning"
              className="rounded p-1 text-amber-300/70 transition hover:bg-amber-400/10 hover:text-amber-200"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}

        {tab === "overview" && <Overview />}
        {tab === "traces" && <Traces />}
        {tab === "metrics" && <Metrics />}
        {tab === "logs" && <Logs />}
        {tab === "connect" && <Connect />}
      </main>
    </div>
  );
}

export default App;
