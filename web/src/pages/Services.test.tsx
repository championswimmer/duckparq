import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ServiceDetail, TagAxes } from "../lib/tags";
import { Services } from "./Services";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

let services: ServiceDetail[];
let puts: { service: string; tags: Record<string, string> }[];
let putStatus: number;

beforeEach(() => {
  puts = [];
  putStatus = 200;
  services = [
    { name: "api", lastSeen: "2026-12-11T12:00:00Z", tags: {} },
    { name: "billing", lastSeen: null, tags: { project: "onepixel" } },
  ];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "PUT") {
      const body = JSON.parse(String(init.body));
      puts.push(body);
      if (putStatus !== 200) return jsonResponse({ error: "invalid service tags: at most 5 axes are allowed" }, putStatus);
      return jsonResponse({});
    }
    if (url.startsWith("/api/v1/services")) {
      const wanted = new URLSearchParams(url.split("?")[1]).get("service");
      return jsonResponse({ serviceDetails: wanted ? services.filter((s) => s.name === wanted) : services });
    }
    throw new Error(`unexpected fetch ${url}`);
  }));
});

function renderServices(axes: TagAxes = {}) {
  const refresh = vi.fn();
  render(<Services axes={axes} query="" revision={0} refresh={refresh} />);
  return refresh;
}

function axisOptions() {
  return Array.from(document.querySelectorAll("#tag-axes option")).map((o) => (o as HTMLOptionElement).value);
}
function valueOptions() {
  return Array.from(document.querySelectorAll("#tag-values option")).map((o) => (o as HTMLOptionElement).value);
}

describe("Services tag suggestions", () => {
  it("offers starter axes on an empty registry before typing, for a new service name", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Tag a service" }));
    const group = screen.getByRole("group", { name: "Suggested axes" });
    expect(within(group).getAllByRole("button").map((b) => b.textContent)).toEqual(["project", "role", "lang"]);
    expect(axisOptions()).toEqual(["project", "role", "lang"]);
    expect((screen.getByLabelText("Service name") as HTMLInputElement).readOnly).toBe(false);
  });

  it("updates axis and value guidance, focuses Value, and saves only the typed tag", async () => {
    const user = userEvent.setup();
    const refresh = renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const group = screen.getByRole("group", { name: "Suggested axes" });

    await user.click(within(group).getByRole("button", { name: "role" }));
    expect((screen.getByLabelText("Axis") as HTMLInputElement).value).toBe("role");
    expect((screen.getByLabelText("Value") as HTMLInputElement).value).toBe("");
    expect(document.activeElement).toBe(screen.getByLabelText("Value"));
    expect((screen.getByLabelText("Value") as HTMLInputElement).placeholder).toBe("api");
    expect(screen.getByText(/role:api, role:worker/)).toBeTruthy();
    expect(within(group).getByRole("button", { name: "role" }).getAttribute("aria-pressed")).toBe("true");

    await user.click(within(group).getByRole("button", { name: "lang" }));
    expect((screen.getByLabelText("Axis") as HTMLInputElement).value).toBe("lang");
    expect(screen.getByText(/lang:go, lang:python/)).toBeTruthy();

    await user.click(within(group).getByRole("button", { name: "role" }));
    await user.type(screen.getByLabelText("Value"), "worker");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await waitFor(() => expect(refresh).toHaveBeenCalled());
    expect(puts).toEqual([{ service: "api", tags: { role: "worker" } }]);
  });

  it("is keyboard selectable", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Tag a service" }));
    const group = screen.getByRole("group", { name: "Suggested axes" });
    within(group).getByRole("button", { name: "lang" }).focus();
    await user.keyboard("{Enter}");
    expect((screen.getByLabelText("Axis") as HTMLInputElement).value).toBe("lang");
    expect(document.activeElement).toBe(screen.getByLabelText("Value"));
  });

  it("makes no write on cancel", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.click(screen.getByRole("button", { name: "project" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(puts).toEqual([]);
    expect(screen.queryByRole("group", { name: "Suggested axes" })).toBeNull();
  });

  it("dedupes saved axes with starters and still offers the rest", async () => {
    const user = userEvent.setup();
    renderServices({ project: ["onepixel"], Team: ["platform"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    expect(axisOptions()).toEqual(["project", "role", "lang", "team"]);
    expect(within(screen.getByRole("group", { name: "Suggested axes" })).getAllByRole("button")).toHaveLength(3);
    await user.click(screen.getByRole("button", { name: "project" }));
    expect(valueOptions()).toEqual(["onepixel"]);
  });

  it("creates a custom axis without a starter and merges with existing tags", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to billing" }));
    await user.type(screen.getByLabelText("Axis"), "Team");
    expect((screen.getByLabelText("Value") as HTMLInputElement).placeholder).toBe("value");
    await user.type(screen.getByLabelText("Value"), "platform");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "onepixel", team: "platform" } });
  });

  it("reuses a custom axis and its saved values on another service", async () => {
    const user = userEvent.setup();
    renderServices({ team: ["platform"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.type(screen.getByLabelText("Axis"), "team");
    expect(valueOptions()).toEqual(["platform"]);
  });

  it("edits a tag with the axis locked and hides starter suggestions", async () => {
    const user = userEvent.setup();
    renderServices({ project: ["onepixel"] });
    await user.click(await screen.findByRole("button", { name: "Edit project:onepixel for billing" }));
    expect((screen.getByLabelText("Axis") as HTMLInputElement).readOnly).toBe(true);
    expect(screen.queryByRole("group", { name: "Suggested axes" })).toBeNull();
    await user.clear(screen.getByLabelText("Value"));
    await user.type(screen.getByLabelText("Value"), "duckparq");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "duckparq" } });
  });

  it("removes a tag", async () => {
    const user = userEvent.setup();
    services[1].tags = { project: "onepixel", role: "api" };
    renderServices({ project: ["onepixel"], role: ["api"] });
    await user.click(await screen.findByRole("button", { name: "Edit role:api for billing" }));
    await user.click(screen.getByRole("button", { name: "Remove tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "onepixel" } });
  });

  it("surfaces validation errors and keeps the editor open", async () => {
    const user = userEvent.setup();
    putStatus = 400;
    const refresh = renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.click(screen.getByRole("button", { name: "lang" }));
    await user.type(screen.getByLabelText("Value"), "go");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    expect((await screen.findByRole("alert")).textContent).toContain("at most 5 axes");
    expect(refresh).not.toHaveBeenCalled();
    expect((screen.getByLabelText("Axis") as HTMLInputElement).value).toBe("lang");
  });
});
