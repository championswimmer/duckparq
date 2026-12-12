import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { Connect } from "./Connect";

const agentToken = "dpqa_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCd";
const ingestToken = "dpq_ZxYwVuTsRqPoNmLkJiHgFeDcBa9876543210-_ZxYw";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function deferredResponse() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

interface KeyRow {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  revokedAt?: string;
}

const activeIngestKey: KeyRow = {
  id: "ik1",
  name: "billing-api-prod",
  keyPrefix: "dpq_AbCdEfGh",
  createdAt: "2026-12-10T09:00:00Z",
};

const revokedIngestKey: KeyRow = {
  id: "ik2",
  name: "legacy-shipper",
  keyPrefix: "dpq_ZyXwVuTs",
  createdAt: "2026-11-01T09:00:00Z",
  revokedAt: "2026-12-01T09:00:00Z",
};

const activeAgentKey: KeyRow = {
  id: "ak1",
  name: "claude-laptop",
  keyPrefix: "dpqa_AbCdEfG",
  createdAt: "2026-12-10T10:00:00Z",
};

const revokedAgentKey: KeyRow = {
  id: "ak2",
  name: "old-ci",
  keyPrefix: "dpqa_ZyXwVuT",
  createdAt: "2026-11-01T10:00:00Z",
  revokedAt: "2026-12-01T10:00:00Z",
};

let ingestKeys: KeyRow[];
let agentKeys: KeyRow[];
let handlers: Record<string, (init: RequestInit | undefined) => Response | Promise<Response>>;

function installFetch() {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    const handler = handlers[`${method} ${url}`];
    if (handler) return await handler(init);
    if (method === "GET" && url === "/api/v1/auth/ingest-keys") {
      return jsonResponse({ keys: ingestKeys });
    }
    if (method === "GET" && url === "/api/v1/auth/agent-keys") {
      return jsonResponse({ keys: agentKeys });
    }
    return jsonResponse({ error: `unexpected ${method} ${url}` }, 500);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function ingestionTab() {
  return screen.getByRole("tab", { name: "Ingestion" });
}

function mcpTab() {
  return screen.getByRole("tab", { name: "MCP" });
}

function ingestSection() {
  return screen.getByRole("region", { name: /Telemetry ingestion/i });
}

function agentSection() {
  return screen.getByRole("region", { name: /AI agent access/i });
}

async function openMcpTab(user: ReturnType<typeof userEvent.setup>) {
  await user.click(mcpTab());
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  sessionStorage.clear();
  ingestKeys = [activeIngestKey, revokedIngestKey];
  agentKeys = [activeAgentKey, revokedAgentKey];
  handlers = {};
});

describe("Connect subsections", () => {
  it("defaults to Ingestion, hides MCP, and exposes accessible tab selection", async () => {
    const fetchMock = installFetch();
    render(<Connect />);

    expect(screen.getByRole("heading", { name: "Connect" })).toBeTruthy();
    const tablist = screen.getByRole("tablist", { name: "Connect subsections" });
    expect(within(tablist).getAllByRole("tab")).toHaveLength(2);
    expect(ingestionTab().getAttribute("aria-selected")).toBe("true");
    expect(mcpTab().getAttribute("aria-selected")).toBe("false");

    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });
    expect(screen.queryByRole("region", { name: /AI agent access/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /Create Agent Key/ })).toBeNull();
    expect(
      fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/ingest-keys"),
    ).toHaveLength(1);
    expect(
      fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/agent-keys"),
    ).toHaveLength(0);
  });

  it("switches between Ingestion and MCP via click and keyboard, even with zero ingest keys", async () => {
    ingestKeys = [];
    const user = userEvent.setup();
    installFetch();
    render(<Connect />);

    expect(await screen.findByText(/No ingest keys: all ingest requests are being rejected/)).toBeTruthy();

    await openMcpTab(user);
    expect(mcpTab().getAttribute("aria-selected")).toBe("true");
    expect(ingestionTab().getAttribute("aria-selected")).toBe("false");
    expect(screen.queryByText(/No ingest keys: all ingest requests are being rejected/)).toBeNull();
    expect(screen.queryByRole("heading", { name: "Ingest API Keys" })).toBeNull();
    expect(screen.queryByText("Telemetry Connection Snippets")).toBeNull();
    await within(agentSection()).findByRole("table", { name: "Agent keys" });
    expect(screen.getByRole("button", { name: /Create Agent Key/ })).toBeTruthy();

    // Keyboard navigation from MCP back to Ingestion and forward again.
    mcpTab().focus();
    await user.keyboard("{ArrowLeft}");
    expect(document.activeElement).toBe(ingestionTab());
    expect(ingestionTab().getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("heading", { name: "Ingest API Keys" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: /AI agent access/i })).toBeNull();

    await user.keyboard("{End}");
    expect(document.activeElement).toBe(mcpTab());
    expect(mcpTab().getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("button", { name: /Create Agent Key/ })).toBeTruthy();

    await user.keyboard("{Home}");
    expect(document.activeElement).toBe(ingestionTab());
    expect(ingestionTab().getAttribute("aria-selected")).toBe("true");
  });

  it("refreshes only the active subsection", async () => {
    const user = userEvent.setup();
    const fetchMock = installFetch();
    render(<Connect />);

    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });
    await user.click(screen.getByRole("button", { name: "Refresh ingest keys" }));

    await waitFor(() => {
      expect(
        fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/ingest-keys"),
      ).toHaveLength(2);
    });
    expect(
      fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/agent-keys"),
    ).toHaveLength(0);

    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });
    await user.click(screen.getByRole("button", { name: "Refresh agent keys" }));

    await waitFor(() => {
      expect(
        fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/agent-keys"),
      ).toHaveLength(2);
    });
    expect(
      fetchMock.mock.calls.filter(([url]) => url === "/api/v1/auth/ingest-keys"),
    ).toHaveLength(2);
  });

  it("isolates ingest errors from MCP", async () => {
    const user = userEvent.setup();
    handlers["GET /api/v1/auth/ingest-keys"] = () =>
      jsonResponse({ error: "ingest store offline" }, 503);
    installFetch();
    render(<Connect />);

    expect(await screen.findByText("ingest store offline")).toBeTruthy();

    await openMcpTab(user);
    expect(screen.queryByText("ingest store offline")).toBeNull();
    const table = await within(agentSection()).findByRole("table", { name: "Agent keys" });
    expect(within(table).getByText("claude-laptop")).toBeTruthy();

    await user.click(ingestionTab());
    expect(screen.getByText("ingest store offline")).toBeTruthy();
  });
});

describe("Connect: Ingestion", () => {
  it("lists ingest keys with prefix only and shows no-keys warning when empty", async () => {
    ingestKeys = [];
    installFetch();
    render(<Connect />);

    expect(await screen.findByText(/No ingest keys created yet/)).toBeTruthy();
    expect(screen.getByText(/No ingest keys: all ingest requests are being rejected/)).toBeTruthy();
  });

  it("creates an ingest key once, populates only ingestion snippets, and clears secrets on dismiss", async () => {
    const user = userEvent.setup();
    const created: KeyRow = {
      id: "ik3",
      name: "vercel-web",
      keyPrefix: ingestToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/ingest-keys"] = (init) => {
      expect(JSON.parse(String(init?.body))).toEqual({ name: "vercel-web" });
      ingestKeys = [created, ...ingestKeys];
      return jsonResponse({ key: created, token: ingestToken }, 201);
    };
    installFetch();
    render(<Connect />);
    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });

    await user.type(screen.getByLabelText("Ingest key name"), "vercel-web");
    await user.click(screen.getByRole("button", { name: /Create Ingest Key/ }));

    const shown = await screen.findByTestId("ingest-token");
    expect(shown.textContent).toBe(ingestToken);
    expect(ingestSection().textContent).toContain(`Authorization=Bearer ${ingestToken}`);
    expect((screen.getByLabelText("Token used in snippets") as HTMLInputElement).value).toBe(
      ingestToken,
    );

    const table = screen.getByRole("table", { name: "Ingest keys" });
    expect(within(table).queryByText(ingestToken)).toBeNull();
    expect(within(table).getByText("vercel-web")).toBeTruthy();
    expect(within(table).getByText(`${created.keyPrefix}...`)).toBeTruthy();

    // Switching to MCP must not leak the ingest token into MCP snippets.
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });
    expect(agentSection().textContent).not.toContain(ingestToken);
    expect(agentSection().textContent).toContain("Bearer <AGENT_KEY>");

    // Switching back keeps the banner until dismissed; dismissing clears snippets across switches.
    await user.click(ingestionTab());
    expect(screen.getByTestId("ingest-token").textContent).toBe(ingestToken);

    await user.click(screen.getByRole("button", { name: /Dismiss one-time token banner/ }));
    expect(screen.queryByTestId("ingest-token")).toBeNull();
    expect((screen.getByLabelText("Token used in snippets") as HTMLInputElement).value).toBe("");
    expect(ingestSection().textContent).not.toContain(ingestToken);
    expect(ingestSection().textContent).toContain("<YOUR_INGEST_TOKEN>");

    await openMcpTab(user);
    await user.click(ingestionTab());
    expect(screen.queryByTestId("ingest-token")).toBeNull();
    expect(ingestSection().textContent).not.toContain(ingestToken);
  });

  it("clears the revealed ingest secret from banner and snippets when revoked", async () => {
    const user = userEvent.setup();
    const created: KeyRow = {
      id: "ik3",
      name: "ephemeral-ingest",
      keyPrefix: ingestToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/ingest-keys"] = () => {
      ingestKeys = [created, ...ingestKeys];
      return jsonResponse({ key: created, token: ingestToken }, 201);
    };
    handlers["DELETE /api/v1/auth/ingest-keys/ik3"] = () => {
      ingestKeys = ingestKeys.map((k) =>
        k.id === "ik3" ? { ...k, revokedAt: "2026-12-11T11:00:00Z" } : k,
      );
      return jsonResponse({ key: ingestKeys[0] });
    };
    installFetch();
    render(<Connect />);
    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });

    await user.type(screen.getByLabelText("Ingest key name"), "ephemeral-ingest");
    await user.click(screen.getByRole("button", { name: /Create Ingest Key/ }));
    await screen.findByTestId("ingest-token");

    await user.click(screen.getByRole("button", { name: "Revoke ingest key ephemeral-ingest" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));

    await waitFor(() => {
      expect(screen.queryByTestId("ingest-token")).toBeNull();
    });
    expect(ingestSection().textContent).not.toContain(ingestToken);

    await openMcpTab(user);
    await user.click(ingestionTab());
    expect(screen.queryByTestId("ingest-token")).toBeNull();
    expect(ingestSection().textContent).not.toContain(ingestToken);
  });

  it("preserves a delayed ingest key creation across switching to MCP and back", async () => {
    const user = userEvent.setup();
    const deferred = deferredResponse();
    const created: KeyRow = {
      id: "ik3",
      name: "delayed-ingest",
      keyPrefix: ingestToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/ingest-keys"] = () => deferred.promise;
    installFetch();
    render(<Connect />);
    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });

    await user.type(screen.getByLabelText("Ingest key name"), "delayed-ingest");
    await user.click(screen.getByRole("button", { name: /Create Ingest Key/ }));

    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    ingestKeys = [created, ...ingestKeys];
    deferred.resolve(jsonResponse({ key: created, token: ingestToken }, 201));

    await waitFor(() => {
      expect(agentSection().textContent).not.toContain(ingestToken);
    });

    await user.click(ingestionTab());
    expect((await screen.findByTestId("ingest-token")).textContent).toBe(ingestToken);
    expect(ingestSection().textContent).toContain(`Authorization=Bearer ${ingestToken}`);
  });
});

describe("Connect: MCP", () => {
  it("lists agent keys with prefix, status, and created", async () => {
    const user = userEvent.setup();
    installFetch();
    render(<Connect />);
    await openMcpTab(user);

    const table = await within(agentSection()).findByRole("table", { name: "Agent keys" });
    expect(within(table).getByText("claude-laptop")).toBeTruthy();
    expect(within(table).getByText("dpqa_AbCdEfG...")).toBeTruthy();
    expect(within(table).getByText("old-ci")).toBeTruthy();
    expect(within(table).getByText("Active")).toBeTruthy();
    expect(within(table).getAllByText("Revoked")).toHaveLength(2); // header + badge
  });

  it("shows an empty state when there are no agent keys", async () => {
    agentKeys = [];
    const user = userEvent.setup();
    installFetch();
    render(<Connect />);
    await openMcpTab(user);

    expect(await screen.findByText(/No agent keys created yet/)).toBeTruthy();
  });

  it("shows a per-agent setup command for each coding agent pill, with no local stdio info", async () => {
    const user = userEvent.setup();
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    const origin = window.location.origin;
    const setup = screen.getByTestId("mcp-setup");
    const pills = within(setup).getAllByRole("tab");
    expect(pills.map((p) => p.textContent)).toEqual([
      "Claude Code",
      "Codex",
      "OpenCode",
      "Antigravity",
      "Pi",
    ]);
    expect(pills[0].getAttribute("aria-selected")).toBe("true");

    const panel = () => within(setup).getByRole("tabpanel");
    const expected: Array<[string, string]> = [
      [
        "Claude Code",
        `claude mcp add --transport http duckparq ${origin}/mcp --header "Authorization: Bearer <AGENT_KEY>"`,
      ],
      [
        "Codex",
        `export DUCKPARQ_AGENT_KEY=<AGENT_KEY>\ncodex mcp add duckparq --url ${origin}/mcp --bearer-token-env-var DUCKPARQ_AGENT_KEY`,
      ],
      [
        "OpenCode",
        `opencode mcp add duckparq --global --url ${origin}/mcp --header "Authorization=Bearer <AGENT_KEY>"`,
      ],
      [
        "Antigravity",
        `agy mcp add --header "Authorization: Bearer <AGENT_KEY>" duckparq ${origin}/mcp`,
      ],
      [
        "Pi",
        `pi mcp add duckparq --url ${origin}/mcp --header "Authorization=Bearer <AGENT_KEY>"`,
      ],
    ];
    for (const [label, command] of expected) {
      await user.click(within(setup).getByRole("tab", { name: label }));
      expect(within(setup).getByRole("tab", { name: label }).getAttribute("aria-selected")).toBe(
        "true",
      );
      expect(panel().querySelector("pre")?.textContent).toBe(command);
    }

    // Arrow keys move between pills.
    within(setup).getByRole("tab", { name: "Pi" }).focus();
    await user.keyboard("{ArrowRight}");
    expect(document.activeElement?.textContent).toBe("Claude Code");
    expect(panel().textContent).toContain("claude mcp add");

    const section = agentSection();
    expect(section.textContent).not.toContain("DUCKPARQ_URL");
    expect(section.textContent).not.toContain("duckparq-mcp");
    expect(section.textContent).not.toContain("stdio");
  });

  it("shows the created token once, fills it into MCP snippets, and stays cleared after dismiss and tab switch", async () => {
    const user = userEvent.setup();
    const created: KeyRow = {
      id: "ak3",
      name: "codex-ci",
      keyPrefix: agentToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/agent-keys"] = (init) => {
      expect(JSON.parse(String(init?.body))).toEqual({ name: "codex-ci" });
      agentKeys = [created, ...agentKeys];
      return jsonResponse({ key: created, token: agentToken }, 201);
    };
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.type(screen.getByLabelText("Agent key name"), "codex-ci");
    await user.click(screen.getByRole("button", { name: /Create Agent Key/ }));

    const shown = await screen.findByTestId("agent-token");
    expect(shown.textContent).toBe(agentToken);
    expect(agentSection().textContent).toContain(`Authorization: Bearer ${agentToken}`);
    await user.click(within(screen.getByTestId("mcp-setup")).getByRole("tab", { name: "Codex" }));
    expect(agentSection().textContent).toContain(`DUCKPARQ_AGENT_KEY=${agentToken}`);
    // The key list never contains the full token, only the prefix.
    const table = screen.getByRole("table", { name: "Agent keys" });
    expect(within(table).queryByText(agentToken)).toBeNull();
    expect(within(table).getByText("codex-ci")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /Dismiss one-time agent token banner/ }));
    expect(screen.queryByTestId("agent-token")).toBeNull();
    expect(agentSection().textContent).not.toContain(agentToken);
    expect(agentSection().textContent).toContain("DUCKPARQ_AGENT_KEY=<AGENT_KEY>");

    await user.click(ingestionTab());
    await openMcpTab(user);
    expect(screen.queryByTestId("agent-token")).toBeNull();
    expect(agentSection().textContent).not.toContain(agentToken);
  });

  it("preserves a delayed agent key creation across switching to Ingestion and back without leaking to URL or storage", async () => {
    const user = userEvent.setup();
    const deferred = deferredResponse();
    const created: KeyRow = {
      id: "ak3",
      name: "delayed-agent",
      keyPrefix: agentToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/agent-keys"] = () => deferred.promise;
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.type(screen.getByLabelText("Agent key name"), "delayed-agent");
    await user.click(screen.getByRole("button", { name: /Create Agent Key/ }));

    await user.click(ingestionTab());
    await within(ingestSection()).findByRole("table", { name: "Ingest keys" });

    agentKeys = [created, ...agentKeys];
    deferred.resolve(jsonResponse({ key: created, token: agentToken }, 201));

    await waitFor(() => {
      expect(ingestSection().textContent).not.toContain(agentToken);
    });

    await openMcpTab(user);
    expect((await screen.findByTestId("agent-token")).textContent).toBe(agentToken);
    expect(agentSection().textContent).toContain(`Authorization: Bearer ${agentToken}`);
    expect(window.location.href).not.toContain(agentToken);
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);
  });

  it("does not call the API when the name is blank", async () => {
    const user = userEvent.setup();
    const fetchMock = installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    const button = screen.getByRole("button", { name: /Create Agent Key/ });
    expect((button as HTMLButtonElement).disabled).toBe(true);
    expect(
      fetchMock.mock.calls.filter(([, init]) => init?.method === "POST"),
    ).toHaveLength(0);
  });

  it("surfaces create errors and shows no token", async () => {
    const user = userEvent.setup();
    handlers["POST /api/v1/auth/agent-keys"] = () =>
      jsonResponse({ error: "name already exists" }, 409);
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.type(screen.getByLabelText("Agent key name"), "claude-laptop");
    await user.click(screen.getByRole("button", { name: /Create Agent Key/ }));

    const alert = await screen.findByText("name already exists");
    expect(alert).toBeTruthy();
    expect(screen.queryByTestId("agent-token")).toBeNull();
  });

  it("revokes a key after confirmation and reloads the list", async () => {
    const user = userEvent.setup();
    handlers["DELETE /api/v1/auth/agent-keys/ak1"] = () => {
      agentKeys = agentKeys.map((k) =>
        k.id === "ak1" ? { ...k, revokedAt: "2026-12-11T11:00:00Z" } : k,
      );
      return jsonResponse({ key: agentKeys[0] });
    };
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.click(screen.getByRole("button", { name: "Revoke agent key claude-laptop" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));

    await waitFor(() => {
      const table = screen.getByRole("table", { name: "Agent keys" });
      expect(within(table).queryByText("Active")).toBeNull();
      // Column header plus one badge per revoked key.
      expect(within(table).getAllByText("Revoked")).toHaveLength(3);
    });
    expect(screen.queryByRole("button", { name: /Revoke agent key/ })).toBeNull();
  });

  it("clears the revealed agent secret when revoked and stays cleared after switching away and back", async () => {
    const user = userEvent.setup();
    const created: KeyRow = {
      id: "ak3",
      name: "ephemeral-agent",
      keyPrefix: agentToken.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/agent-keys"] = () => {
      agentKeys = [created, ...agentKeys];
      return jsonResponse({ key: created, token: agentToken }, 201);
    };
    handlers["DELETE /api/v1/auth/agent-keys/ak3"] = () => {
      agentKeys = agentKeys.map((k) =>
        k.id === "ak3" ? { ...k, revokedAt: "2026-12-11T11:00:00Z" } : k,
      );
      return jsonResponse({ key: agentKeys[0] });
    };
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.type(screen.getByLabelText("Agent key name"), "ephemeral-agent");
    await user.click(screen.getByRole("button", { name: /Create Agent Key/ }));
    await screen.findByTestId("agent-token");

    await user.click(screen.getByRole("button", { name: "Revoke agent key ephemeral-agent" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));

    await waitFor(() => {
      expect(screen.queryByTestId("agent-token")).toBeNull();
    });
    expect(agentSection().textContent).not.toContain(agentToken);

    await user.click(ingestionTab());
    await openMcpTab(user);
    expect(screen.queryByTestId("agent-token")).toBeNull();
    expect(agentSection().textContent).not.toContain(agentToken);
  });

  it("surfaces revoke errors and keeps the key active", async () => {
    const user = userEvent.setup();
    handlers["DELETE /api/v1/auth/agent-keys/ak1"] = () =>
      jsonResponse({ error: "store unavailable" }, 500);
    installFetch();
    render(<Connect />);
    await openMcpTab(user);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.click(screen.getByRole("button", { name: "Revoke agent key claude-laptop" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));

    expect(await screen.findByText("store unavailable")).toBeTruthy();
    expect(within(screen.getByRole("table", { name: "Agent keys" })).getByText("Active")).toBeTruthy();
  });

  it("surfaces list load errors in MCP without breaking the Ingestion subsection", async () => {
    const user = userEvent.setup();
    handlers["GET /api/v1/auth/agent-keys"] = () =>
      jsonResponse({ error: "forbidden" }, 403);
    installFetch();
    render(<Connect />);
    await openMcpTab(user);

    expect(await screen.findByText("forbidden")).toBeTruthy();
    expect(screen.queryByRole("table", { name: "Agent keys" })).toBeNull();

    await user.click(ingestionTab());
    expect(screen.queryByText("forbidden")).toBeNull();
    expect(screen.getByRole("heading", { name: "Ingest API Keys" })).toBeTruthy();
  });
});
