import { type KeyboardEvent, useMemo, useRef, useState } from "react";
import { Bot, KeyRound } from "lucide-react";
import { AgentAccess, useAgentKeysState } from "../components/AgentAccess";
import { IngestAccess, useIngestKeysState } from "../components/IngestAccess";

type ConnectTab = "ingestion" | "mcp";

const TABS: { id: ConnectTab; label: string }[] = [
  { id: "ingestion", label: "Ingestion" },
  { id: "mcp", label: "MCP" },
];

export function Connect() {
  const [activeTab, setActiveTab] = useState<ConnectTab>("ingestion");
  const ingestTabRef = useRef<HTMLButtonElement | null>(null);
  const mcpTabRef = useRef<HTMLButtonElement | null>(null);

  const origin = useMemo(() => {
    if (typeof window !== "undefined" && window.location?.origin) {
      return window.location.origin;
    }
    return "https://your-duckparq-domain";
  }, []);

  const ingestState = useIngestKeysState(activeTab === "ingestion");
  const agentState = useAgentKeysState(activeTab === "mcp");

  function selectAndFocusTab(nextTab: ConnectTab) {
    setActiveTab(nextTab);
    if (nextTab === "ingestion") {
      ingestTabRef.current?.focus();
    } else {
      mcpTabRef.current?.focus();
    }
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    if (event.key === "ArrowRight") {
      event.preventDefault();
      selectAndFocusTab(TABS[(index + 1) % TABS.length].id);
    } else if (event.key === "ArrowLeft") {
      event.preventDefault();
      selectAndFocusTab(TABS[(index - 1 + TABS.length) % TABS.length].id);
    } else if (event.key === "Home") {
      event.preventDefault();
      selectAndFocusTab(TABS[0].id);
    } else if (event.key === "End") {
      event.preventDefault();
      selectAndFocusTab(TABS[TABS.length - 1].id);
    }
  }

  return (
    <div className="space-y-6">
      <div>
        <p className="dp-eyebrow">05 // Connect</p>
        <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Connect</h1>
        <p className="mt-1 text-sm text-dp-secondary">
          Manage telemetry ingestion keys and read-only MCP agent access for{" "}
          <code className="dp-code-chip">{origin}</code>.
        </p>
      </div>

      <div
        role="tablist"
        aria-label="Connect subsections"
        className="grid grid-cols-2 gap-1.5 rounded-xl border border-dp-subtle bg-dp-surface p-1.5 sm:inline-grid sm:min-w-[22rem]"
      >
        {TABS.map((tab, index) => {
          const isSelected = activeTab === tab.id;
          const Icon = tab.id === "ingestion" ? KeyRound : Bot;
          const hasPendingOrRevealed =
            tab.id === "ingestion"
              ? !isSelected && (ingestState.creating || Boolean(ingestState.revealedKey))
              : !isSelected && (agentState.creating || Boolean(agentState.revealed));

          return (
            <button
              key={tab.id}
              ref={tab.id === "ingestion" ? ingestTabRef : mcpTabRef}
              id={`connect-tab-${tab.id}`}
              type="button"
              role="tab"
              aria-selected={isSelected}
              aria-controls={`connect-panel-${tab.id}`}
              tabIndex={isSelected ? 0 : -1}
              onClick={() => setActiveTab(tab.id)}
              onKeyDown={(event) => handleTabKeyDown(event, index)}
              className={`inline-flex items-center justify-center gap-2 rounded-lg border px-4 py-2 text-sm transition duration-150 focus-visible:border-dp-focus focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none ${
                isSelected
                  ? "border-dp-nav-active-border bg-dp-nav-active font-medium text-dp-nav-active-ink"
                  : "border-transparent text-dp-secondary hover:bg-dp-elevated hover:text-dp-primary"
              }`}
            >
              <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
              <span>{tab.label}</span>
              {hasPendingOrRevealed && (
                <span
                  className="h-1.5 w-1.5 shrink-0 rounded-full bg-dp-accent"
                  aria-hidden="true"
                />
              )}
            </button>
          );
        })}
      </div>

      {activeTab === "ingestion" ? (
        <div
          id="connect-panel-ingestion"
          role="tabpanel"
          aria-labelledby="connect-tab-ingestion"
        >
          <IngestAccess origin={origin} state={ingestState} />
        </div>
      ) : (
        <div
          id="connect-panel-mcp"
          role="tabpanel"
          aria-labelledby="connect-tab-mcp"
        >
          <AgentAccess origin={origin} state={agentState} />
        </div>
      )}
    </div>
  );
}
