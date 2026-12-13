import { useCallback, useEffect, useRef, useState, type MouseEvent } from "react";
import {
  Tags,
  AlertTriangle,
  ChevronRight,
  FileText,
  GitBranch,
  KeyRound,
  LayoutDashboard,
  LineChart,
  Loader2,
  LogOut,
  Menu,
  Settings as SettingsIcon,
  RefreshCw,
  WifiOff,
  X,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { Services } from "./pages/Services";
import { TagFilters } from "./components/TagFilters";
import { invalidateServiceLookups, useTagAxes, useTagQuery } from "./lib/tags";
import { DashboardList, DashboardView } from "./pages/Dashboards";
import { Traces } from "./pages/Traces";
import { Metrics } from "./pages/Metrics";
import { Logs } from "./pages/Logs";
import { Connect } from "./pages/Connect";
import { Settings } from "./pages/Settings";
import { preloadSettings } from "./lib/settings";
import { Onboarding } from "./pages/Onboarding";
import { Login } from "./pages/Login";
import { type AuthStatus, fetchAuthStatus, logoutAdmin } from "./lib/auth";
import { BrandMark } from "./components/BrandMark";
import { ThemeToggle } from "./components/ThemeToggle";
import {
  DEFAULT_TRACE_LOCATION,
  readTraceLocation,
  writeTraceLocation,
  type TraceLocation,
} from "./lib/traces";
import {
  DEFAULT_LOG_LOCATION,
  readLogLocation,
  writeLogLocation,
  type LogLocation,
} from "./lib/logs";
import {
  readMetricLocation,
  writeMetricLocation,
  type MetricLocation,
} from "./lib/metrics";
import {
  appRoutePath,
  readAppRoute,
  setAppRoute,
  type AppView,
} from "./lib/navigation";

type Tab = AppView;

interface HealthState {
  status: string;
  s3Enabled: boolean;
}

interface NavGroup {
  label: "Visualize" | "Investigate" | "Config";
  items: { id: Tab; label: string; icon: LucideIcon }[];
}

const NAV_GROUPS: NavGroup[] = [
  {
    label: "Visualize",
    items: [{ id: "dashboards", label: "Dashboards", icon: LayoutDashboard }],
  },
  {
    label: "Investigate",
    items: [
      { id: "traces", label: "Traces", icon: GitBranch },
      { id: "metrics", label: "Metrics", icon: LineChart },
      { id: "logs", label: "Logs", icon: FileText },
    ],
  },
  {
    label: "Config",
    items: [
      { id: "services", label: "Services", icon: Tags },
      { id: "connect", label: "Connect", icon: KeyRound },
      { id: "settings", label: "Settings", icon: SettingsIcon },
    ],
  },
];

const NAV_ITEM_BY_TAB = Object.fromEntries(
  NAV_GROUPS.flatMap((group) =>
    group.items.map((item) => [
      item.id,
      { ...item, group: group.label },
    ]),
  ),
) as Record<Tab, { id: Tab; label: string; group: string; icon: LucideIcon }>;

export function App() {
  const [tab, setTab] = useState<Tab>(readTab);
  const [dashboardID, setDashboardID] = useState<number | null>(readDashboardID);
  const [health, setHealth] = useState<HealthState | null>(null);
  const [auth, setAuth] = useState<AuthStatus | null>(null);
  const [authLoading, setAuthLoading] = useState(true);
  const [authError, setAuthError] = useState<string | null>(null);
  const [loggingOut, setLoggingOut] = useState(false);
  const [envWarningDismissed, setEnvWarningDismissed] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const [tagRevision, setTagRevision] = useState(0);
  const [traceLocation, setTraceLocation] = useState<TraceLocation>(readTraceLocation);
  const [logLocation, setLogLocation] = useState<LogLocation>(readLogLocation);
  const [metricLocation, setMetricLocation] = useState<MetricLocation>(readMetricLocation);
  const refreshTags = () => {
    invalidateServiceLookups();
    setTagRevision((revision) => revision + 1);
  };
  const { query, select, clear: clearTagQuery } = useTagQuery();
  const tagAxes = useTagAxes(Boolean(auth?.authenticated), tagRevision);
  useEffect(() => {
    if (auth?.authenticated) preloadSettings();
  }, [auth?.authenticated]);
  const requestSeqRef = useRef(0);

  useEffect(() => {
    const onPopState = () => {
      setTab(readTab());
      setDashboardID(readDashboardID());
      setTraceLocation(readTraceLocation());
      setLogLocation(readLogLocation());
      setMetricLocation(readMetricLocation());
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  useEffect(() => {
    const route = readAppRoute();
    const url = setAppRoute(new URL(window.location.href), route);
    if (url.href !== window.location.href) {
      window.history.replaceState(null, "", url);
    }
  }, []);

  function navigate(nextTab: Tab, nextDashboardID: number | null = null) {
    const url = new URL(window.location.href);
    setAppRoute(url, { view: nextTab, dashboardID: nextDashboardID });
    if (nextTab === "traces") {
      writeTraceLocation(url.searchParams, DEFAULT_TRACE_LOCATION);
      setTraceLocation({ ...DEFAULT_TRACE_LOCATION });
    } else if (nextTab === "logs") {
      writeLogLocation(url.searchParams, DEFAULT_LOG_LOCATION);
      setLogLocation({ ...DEFAULT_LOG_LOCATION });
    } else if (nextTab === "metrics") {
      writeMetricLocation(url.searchParams, metricLocation);
    }
    window.history.pushState(null, "", url);
    setTab(nextTab);
    setDashboardID(nextDashboardID);
  }

  function navigateTrace(nextLocation: TraceLocation) {
    const url = new URL(window.location.href);
    setAppRoute(url, { view: "traces", dashboardID: null });
    writeTraceLocation(url.searchParams, nextLocation);
    window.history.pushState(null, "", url);
    setTab("traces");
    setDashboardID(null);
    setTraceLocation(nextLocation);
  }

  function navigateLogs(nextLocation: LogLocation) {
    const url = new URL(window.location.href);
    setAppRoute(url, { view: "logs", dashboardID: null });
    writeLogLocation(url.searchParams, nextLocation);
    window.history.pushState(null, "", url);
    setTab("logs");
    setDashboardID(null);
    setLogLocation(nextLocation);
  }

  function openTraceFromLog(traceID: string, spanID = "") {
    navigateTrace({ ...DEFAULT_TRACE_LOCATION, traceID, spanID, range: "7d" });
  }

  function openLogsFromTrace(traceID: string, spanID = "") {
    // Correlated logs show every level: a trace's DEBUG lines are often the point.
    navigateLogs({ ...DEFAULT_LOG_LOCATION, severities: [], traceID, spanID, range: "30d" });
  }

  function navigateMetric(nextLocation: MetricLocation) {
    const url = new URL(window.location.href);
    setAppRoute(url, { view: "metrics", dashboardID: null });
    writeMetricLocation(url.searchParams, nextLocation);
    window.history.pushState(null, "", url);
    setTab("metrics");
    setDashboardID(null);
    setMetricLocation(nextLocation);
  }

  function handleNavClick(event: MouseEvent<HTMLAnchorElement>, nextTab: Tab) {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
      return;
    }
    event.preventDefault();
    setMenuOpen(false);
    navigate(nextTab);
  }

  function selectServiceTag(axis: string, value: string) {
    if (traceLocation.cursor) {
      const url = new URL(window.location.href);
      const location = { ...traceLocation, cursor: "" };
      writeTraceLocation(url.searchParams, location);
      window.history.replaceState(null, "", url);
      setTraceLocation(location);
    }
    if (tab === "logs" && logLocation.cursor) {
      const url = new URL(window.location.href);
      const location = { ...logLocation, cursor: "" };
      writeLogLocation(url.searchParams, location);
      window.history.replaceState(null, "", url);
      setLogLocation(location);
    }
    select(axis, value);
  }

  function clearTraceFilters() {
    navigateTrace({ ...DEFAULT_TRACE_LOCATION });
    clearTagQuery(true);
  }

  function clearLogFilters() {
    navigateLogs({ ...DEFAULT_LOG_LOCATION });
    clearTagQuery(true);
  }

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
        invalidateServiceLookups();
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

  // Close the mobile menu on any route change, including back/forward.
  useEffect(() => {
    setMenuOpen(false);
  }, [tab, dashboardID]);

  useEffect(() => {
    if (!menuOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setMenuOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [menuOpen]);

  function handleAuthenticated(status: AuthStatus) {
    invalidateServiceLookups();
    setAuth(status);
    setAuthError(null);
    setAuthLoading(false);
    void refreshHealth(requestSeqRef.current);
  }

  async function handleLogout() {
    setLoggingOut(true);
    try {
      await logoutAdmin();
      invalidateServiceLookups();
      setAuth({ initialized: true, authenticated: false });
    } catch {
      await refreshAuth();
    } finally {
      setLoggingOut(false);
    }
  }

  if (authLoading && !auth) {
    return (
      <div className="relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 text-dp-primary">
        <div className="absolute top-4 right-4">
          <ThemeToggle />
        </div>
        <div className="flex flex-col items-center gap-3 text-center">
          <BrandMark size="md" />
          <div className="flex items-center gap-2 font-mono text-xs text-dp-secondary">
            <Loader2 className="h-3.5 w-3.5 animate-spin text-dp-accent" />
            <span>Connecting to duckparq...</span>
          </div>
        </div>
      </div>
    );
  }

  if (authError || !auth) {
    return (
      <div className="relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 text-dp-primary">
        <div className="absolute top-4 right-4">
          <ThemeToggle />
        </div>
        <div className="dp-modal-card w-full max-w-md p-6 text-center sm:p-8">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-md border border-dp-subtle bg-dp-inset">
            <WifiOff className="h-5 w-5 text-dp-accent-ink" />
          </div>
          <h1 className="mt-4 text-lg font-semibold tracking-tight text-dp-heading">
            Backend Unreachable
          </h1>
          <p className="mt-1.5 text-xs leading-relaxed text-dp-secondary">
            {authError || "Could not verify authentication status with the duckparq server."}
          </p>
          <button
            type="button"
            onClick={() => void refreshAuth()}
            disabled={authLoading}
            className="dp-btn-primary mt-5 gap-2 px-4 disabled:opacity-60"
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

  const activeNavItem = NAV_ITEM_BY_TAB[tab];
  const healthLabel =
    health?.status === "ok" ? `API online · S3 ${health.s3Enabled ? "on" : "stub"}` : "API offline";

  return (
    <div className="min-h-screen bg-dp-canvas text-dp-primary">
      <header className="sticky top-0 z-20 border-b border-dp-subtle bg-dp-surface/95 backdrop-blur-sm">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-x-3 gap-y-2.5 px-4 py-2.5 sm:px-6 md:pb-0 md:pt-3">
          <div className="flex min-w-0 items-center gap-2.5">
            <BrandMark size="sm" />
            <span className="hidden rounded border border-dp-subtle bg-dp-inset px-1.5 py-0.5 font-mono text-[10px] font-medium uppercase tracking-[0.08em] text-dp-muted min-[380px]:inline">
              skeleton
            </span>
          </div>

          <nav
            aria-label="Primary navigation"
            className="order-3 hidden w-full items-stretch gap-3 overflow-x-auto border-t border-dp-subtle pt-1 [scrollbar-width:none] md:flex [&::-webkit-scrollbar]:hidden"
          >
            {NAV_GROUPS.map((group, groupIndex) => (
              <div
                key={group.label}
                className={`flex shrink-0 items-center gap-1 ${
                  groupIndex > 0 ? "border-l border-dp-subtle pl-3" : ""
                }`}
              >
                <span className="hidden pr-1.5 font-mono text-[9px] font-medium uppercase tracking-[0.12em] text-dp-muted lg:inline">
                  {group.label}
                </span>
                {group.items.map((item) => {
                  const Icon = item.icon;
                  const isActive = tab === item.id;
                  return (
                    <a
                      key={item.id}
                      href={appRoutePath(item.id)}
                      onClick={(event) => handleNavClick(event, item.id)}
                      aria-current={isActive ? "page" : undefined}
                      className={`-mb-px flex shrink-0 items-center gap-1.5 rounded-t border-b-2 px-2 py-2 text-sm transition duration-150 focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none ${
                        isActive
                          ? "border-dp-accent font-medium text-dp-heading"
                          : "border-transparent text-dp-secondary hover:text-dp-primary"
                      }`}
                    >
                      <Icon className={`h-4 w-4 ${isActive ? "text-dp-accent-ink" : ""}`} />
                      <span>{item.label}</span>
                    </a>
                  );
                })}
              </div>
            ))}
          </nav>

          <div className="order-2 flex shrink-0 items-center gap-2 text-xs sm:gap-3">
            <div className="hidden items-center gap-2 md:inline-flex">
              <span
                className={`h-2 w-2 rounded-full ${
                  health?.status === "ok" ? "bg-dp-ok" : "bg-dp-muted"
                }`}
              />
              <span className="font-mono text-[11px] tabular-nums text-dp-secondary">
                {healthLabel}
              </span>
            </div>

            <ThemeToggle />

            <button
              type="button"
              onClick={() => void handleLogout()}
              disabled={loggingOut}
              className="dp-btn-secondary hidden py-1.5 md:inline-flex"
            >
              <LogOut className="h-3.5 w-3.5" />
              <span>{loggingOut ? "Signing out..." : "Sign out"}</span>
            </button>

            <button
              type="button"
              onClick={() => setMenuOpen((open) => !open)}
              aria-expanded={menuOpen}
              aria-controls="mobile-navigation"
              aria-label={menuOpen ? "Close menu" : "Open menu"}
              className="dp-btn-secondary h-8 w-8 px-0 py-0 md:hidden"
            >
              {menuOpen ? <X className="h-4 w-4" /> : <Menu className="h-4 w-4" />}
            </button>
          </div>
        </div>

        {menuOpen && (
          <div
            id="mobile-navigation"
            className="max-h-[calc(100dvh-3.5rem)] overflow-y-auto border-t border-dp-subtle md:hidden"
          >
            <nav aria-label="Mobile navigation" className="mx-auto max-w-7xl px-4 py-3 sm:px-6">
              {NAV_GROUPS.map((group, groupIndex) => (
                <div key={group.label} className={groupIndex > 0 ? "mt-3 border-t border-dp-subtle pt-3" : ""}>
                  <p className="px-2 pb-1 font-mono text-[10px] font-medium uppercase tracking-[0.12em] text-dp-muted">
                    {group.label}
                  </p>
                  <ul className="grid gap-0.5">
                    {group.items.map((item) => {
                      const Icon = item.icon;
                      const isActive = tab === item.id;
                      return (
                        <li key={item.id}>
                          <a
                            href={appRoutePath(item.id)}
                            onClick={(event) => handleNavClick(event, item.id)}
                            aria-current={isActive ? "page" : undefined}
                            className={`flex items-center gap-2.5 rounded border-l-2 px-2.5 py-2 text-sm transition duration-150 focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none ${
                              isActive
                                ? "border-dp-accent bg-dp-inset font-medium text-dp-heading"
                                : "border-transparent text-dp-secondary hover:bg-dp-inset hover:text-dp-primary"
                            }`}
                          >
                            <Icon className={`h-4 w-4 ${isActive ? "text-dp-accent-ink" : ""}`} />
                            <span>{item.label}</span>
                          </a>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              ))}
            </nav>
            <div className="mx-auto flex max-w-7xl items-center justify-between gap-3 border-t border-dp-subtle px-4 py-3 sm:px-6">
              <div className="flex min-w-0 items-center gap-2">
                <span
                  className={`h-2 w-2 shrink-0 rounded-full ${
                    health?.status === "ok" ? "bg-dp-ok" : "bg-dp-muted"
                  }`}
                />
                <span className="truncate font-mono text-[11px] tabular-nums text-dp-secondary">
                  {healthLabel}
                </span>
              </div>
              <button
                type="button"
                onClick={() => void handleLogout()}
                disabled={loggingOut}
                className="dp-btn-secondary shrink-0 py-1.5"
              >
                <LogOut className="h-3.5 w-3.5" />
                <span>{loggingOut ? "Signing out..." : "Sign out"}</span>
              </button>
            </div>
          </div>
        )}
        <TagFilters axes={tagAxes.axes} query={query} select={selectServiceTag} />
        {tagAxes.error && <p role="alert" className="mx-auto max-w-7xl px-4 pb-2 text-xs text-dp-err-ink">
          Unable to load tag filters. <button className="underline" onClick={refreshTags}>Retry</button>
        </p>}
      </header>

      <main className="mx-auto max-w-7xl px-4 py-6 sm:px-6">
        <nav aria-label="Breadcrumb" className="mb-5 flex items-center gap-1.5 text-xs">
          <a
            href="/dashboards"
            onClick={(event) => handleNavClick(event, "dashboards")}
            className="font-medium text-dp-secondary hover:text-dp-primary"
          >
            Workspace
          </a>
          <ChevronRight className="h-3 w-3 text-dp-muted" aria-hidden="true" />
          <span className="font-mono uppercase tracking-[0.08em] text-dp-muted">
            {activeNavItem.group}
          </span>
          <ChevronRight className="h-3 w-3 text-dp-muted" aria-hidden="true" />
          {dashboardID ? (
            <>
              <a
                href="/dashboards"
                onClick={(event) => handleNavClick(event, "dashboards")}
                className="font-medium text-dp-secondary hover:text-dp-primary"
              >
                Dashboards
              </a>
              <ChevronRight className="h-3 w-3 text-dp-muted" aria-hidden="true" />
              <span aria-current="page" className="font-mono tabular-nums text-dp-primary">
                Dashboard #{dashboardID}
              </span>
            </>
          ) : (
            <span aria-current="page" className="font-medium text-dp-primary">
              {activeNavItem.label}
            </span>
          )}
        </nav>
        {auth.envPasswordActive && !envWarningDismissed && (
          <div
            role="status"
            className="dp-alert-warn mb-5 flex items-start justify-between gap-3"
          >
            <div className="flex items-start gap-2.5">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-dp-warn-ink" />
              <p className="leading-relaxed">
                <span className="font-mono font-semibold">DUCKPARQ_ADMIN_PASSWORD</span> is
                currently set in plaintext in the server environment. Now that the salted hash is
                persisted in the local DB, consider unsetting it or relying on Trust-on-First-Use
                setup.
              </p>
            </div>
            <button
              type="button"
              onClick={() => setEnvWarningDismissed(true)}
              aria-label="Dismiss warning"
              className="rounded p-1 text-dp-warn-ink/80 transition duration-150 hover:bg-dp-butter-soft hover:text-dp-warn-ink"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        )}

        {tab === "dashboards" && (
          dashboardID ? (
            <DashboardView
              id={dashboardID}
              axes={tagAxes.axes}
              query={query}
              onServices={() => navigate("services")}
              onBack={() => navigate("dashboards")}
            />
          ) : (
            <DashboardList
              axes={tagAxes.axes}
              query={query}
              onServices={() => navigate("services")}
              onOpen={(id) => navigate("dashboards", id)}
            />
          )
        )}
        {tab === "traces" && (
          <Traces
            location={traceLocation}
            tagQuery={query}
            onLocationChange={navigateTrace}
            onClearFilters={clearTraceFilters}
            onConnect={() => navigate("connect")}
            onOpenLogs={openLogsFromTrace}
          />
        )}
        {tab === "metrics" && (
          <Metrics
            location={metricLocation}
            tagQuery={query}
            onLocationChange={navigateMetric}
            onConnect={() => navigate("connect")}
          />
        )}
        {tab === "logs" && (
          <Logs
            location={logLocation}
            tagQuery={query}
            onLocationChange={navigateLogs}
            onClearFilters={clearLogFilters}
            onOpenTrace={openTraceFromLog}
            onConnect={() => navigate("connect")}
          />
        )}
        {tab === "services" && <Services axes={tagAxes.axes} query={query} revision={tagRevision} refresh={refreshTags} />}
        {tab === "connect" && <Connect />}
        {tab === "settings" && <Settings />}
      </main>
    </div>
  );
}

export default App;

function readTab(): Tab {
  return readAppRoute().view;
}

function readDashboardID() {
  return readAppRoute().dashboardID;
}
