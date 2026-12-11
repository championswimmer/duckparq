import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { Connect } from "./Connect";

const token = "dpqa_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCd";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

interface AgentKeyRow {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  revokedAt?: string;
}

const activeKey: AgentKeyRow = {
  id: "ak1",
  name: "claude-laptop",
  keyPrefix: "dpqa_AbCdEfG",
  createdAt: "2026-12-10T10:00:00Z",
};
const revokedKey: AgentKeyRow = {
  id: "ak2",
  name: "old-ci",
  keyPrefix: "dpqa_ZyXwVuT",
  createdAt: "2026-11-01T10:00:00Z",
  revokedAt: "2026-12-01T10:00:00Z",
};

let agentKeys: AgentKeyRow[];
let envKeyCount: number;
let handlers: Record<string, (init: RequestInit | undefined) => Response>;

function installFetch() {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const method = init?.method ?? "GET";
    const handler = handlers[`${method} ${url}`];
    if (handler) return handler(init);
    if (method === "GET" && url === "/api/v1/auth/ingest-keys") {
      return jsonResponse({ keys: [], envKeyCount: 1, envKeys: [{ fingerprint: "deadbeef" }] });
    }
    if (method === "GET" && url === "/api/v1/auth/agent-keys") {
      return jsonResponse({ keys: agentKeys, envKeyCount });
    }
    return jsonResponse({ error: `unexpected ${method} ${url}` }, 500);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function agentSection() {
  return screen.getByRole("region", { name: /AI agent access/i });
}

beforeEach(() => {
  vi.clearAllMocks();
  agentKeys = [activeKey, revokedKey];
  envKeyCount = 2;
  handlers = {};
});

describe("Connect: AI agent access (MCP)", () => {
  it("lists agent keys with prefix, status, created and env key count", async () => {
    installFetch();
    render(<Connect />);

    const table = await within(agentSection()).findByRole("table", { name: "Agent keys" });
    expect(within(table).getByText("claude-laptop")).toBeTruthy();
    expect(within(table).getByText("dpqa_AbCdEfG...")).toBeTruthy();
    expect(within(table).getByText("old-ci")).toBeTruthy();
    expect(within(table).getByText("Active")).toBeTruthy();
    expect(within(table).getAllByText("Revoked")).toHaveLength(2); // header + badge
    expect(screen.getByTestId("agent-env-key-count").textContent).toBe("2");
  });

  it("lists environment-provided ingest keys by fingerprint, never plaintext", async () => {
    installFetch();
    render(<Connect />);

    const rows = await screen.findAllByTestId("env-ingest-key-row");
    expect(rows).toHaveLength(1);
    expect(rows[0].textContent).toContain("sha256:deadbeef");
    expect(rows[0].textContent).toContain("Active");
  });

  it("shows an empty state when there are no agent keys", async () => {
    agentKeys = [];
    installFetch();
    render(<Connect />);

    expect(await screen.findByText(/No agent keys created yet/)).toBeTruthy();
  });

  it("shows connection snippets with the instance origin and placeholder key", async () => {
    installFetch();
    render(<Connect />);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    const section = agentSection();
    const expected =
      `claude mcp add --transport http duckparq ${window.location.origin}/mcp ` +
      `--header "Authorization: Bearer <AGENT_KEY>"`;
    expect(within(section).getByText(expected)).toBeTruthy();
    expect(section.textContent).toContain("DUCKPARQ_URL=" + window.location.origin);
    expect(section.textContent).toContain("DUCKPARQ_AGENT_KEY=<AGENT_KEY>");
    expect(section.textContent).toContain("docs/mcp.md");
  });

  it("shows the created token once and fills it into the snippets", async () => {
    const user = userEvent.setup();
    const created: AgentKeyRow = {
      id: "ak3",
      name: "codex-ci",
      keyPrefix: token.slice(0, 12),
      createdAt: "2026-12-11T10:00:00Z",
    };
    handlers["POST /api/v1/auth/agent-keys"] = (init) => {
      expect(JSON.parse(String(init?.body))).toEqual({ name: "codex-ci" });
      agentKeys = [created, ...agentKeys];
      return jsonResponse({ key: created, token }, 201);
    };
    installFetch();
    render(<Connect />);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.type(screen.getByLabelText("Agent key name"), "codex-ci");
    await user.click(screen.getByRole("button", { name: /Create Agent Key/ }));

    const shown = await screen.findByTestId("agent-token");
    expect(shown.textContent).toBe(token);
    expect(agentSection().textContent).toContain(`Authorization: Bearer ${token}`);
    expect(agentSection().textContent).toContain(`DUCKPARQ_AGENT_KEY=${token}`);
    // The key list never contains the full token, only the prefix.
    const table = screen.getByRole("table", { name: "Agent keys" });
    expect(within(table).queryByText(token)).toBeNull();
    expect(within(table).getByText("codex-ci")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /Dismiss one-time agent token banner/ }));
    expect(screen.queryByTestId("agent-token")).toBeNull();
    expect(agentSection().textContent).not.toContain(token);
    expect(agentSection().textContent).toContain("Bearer <AGENT_KEY>");
  });

  it("does not call the API when the name is blank", async () => {
    const fetchMock = installFetch();
    render(<Connect />);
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

  it("surfaces revoke errors and keeps the key active", async () => {
    const user = userEvent.setup();
    handlers["DELETE /api/v1/auth/agent-keys/ak1"] = () =>
      jsonResponse({ error: "store unavailable" }, 500);
    installFetch();
    render(<Connect />);
    await within(agentSection()).findByRole("table", { name: "Agent keys" });

    await user.click(screen.getByRole("button", { name: "Revoke agent key claude-laptop" }));
    await user.click(screen.getByRole("button", { name: "Confirm" }));

    expect(await screen.findByText("store unavailable")).toBeTruthy();
    expect(within(screen.getByRole("table", { name: "Agent keys" })).getByText("Active")).toBeTruthy();
  });

  it("surfaces list load errors without breaking the ingest section", async () => {
    handlers["GET /api/v1/auth/agent-keys"] = () =>
      jsonResponse({ error: "forbidden" }, 403);
    installFetch();
    render(<Connect />);

    expect(await screen.findByText("forbidden")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Ingest API Keys" })).toBeTruthy();
    expect(screen.queryByRole("table", { name: "Agent keys" })).toBeNull();
  });
});
