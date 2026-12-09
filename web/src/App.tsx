import { useEffect, useState } from "react";
import { Activity, Database, FileText, GitBranch, LineChart } from "lucide-react";
import { Overview } from "./pages/Overview";
import { Traces } from "./pages/Traces";
import { Metrics } from "./pages/Metrics";
import { Logs } from "./pages/Logs";

type Tab = "overview" | "traces" | "metrics" | "logs";

interface HealthState {
  status: string;
  s3Enabled: boolean;
}

const NAV_ITEMS: { id: Tab; label: string; icon: typeof Activity }[] = [
  { id: "overview", label: "Overview", icon: Activity },
  { id: "traces", label: "Traces", icon: GitBranch },
  { id: "metrics", label: "Metrics", icon: LineChart },
  { id: "logs", label: "Logs", icon: FileText },
];

export function App() {
  const [tab, setTab] = useState<Tab>("overview");
  const [health, setHealth] = useState<HealthState | null>(null);

  useEffect(() => {
    let active = true;
    fetch("/api/v1/health")
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => {
        if (active && data) {
          setHealth({ status: data.status ?? "ok", s3Enabled: Boolean(data.s3Enabled) });
        }
      })
      .catch(() => {
        if (active) setHealth(null);
      });
    return () => {
      active = false;
    };
  }, []);

  return (
    <div className="min-h-screen bg-zinc-950 text-zinc-100">
      <header className="border-b border-zinc-800/80 bg-zinc-950/90 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-4 py-3 sm:px-6">
          <div className="flex items-center gap-3">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-amber-400/15 text-amber-300">
              <Database className="h-4 w-4" />
            </div>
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

          <div className="flex items-center gap-2 text-xs">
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
        </div>
      </header>

      <main className="mx-auto max-w-7xl px-4 py-6 sm:px-6">
        {tab === "overview" && <Overview />}
        {tab === "traces" && <Traces />}
        {tab === "metrics" && <Metrics />}
        {tab === "logs" && <Logs />}
      </main>
    </div>
  );
}

export default App;
