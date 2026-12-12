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
let lookups: string[];
let putStatus: number;

beforeEach(() => {
  puts = [];
  lookups = [];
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
      if (wanted) lookups.push(wanted);
      return jsonResponse({ serviceDetails: wanted ? services.filter((s) => s.name === wanted) : services });
    }
    throw new Error(`unexpected fetch ${url}`);
  }));
});

function renderServices(axes: TagAxes = {}, query = "") {
  const refresh = vi.fn();
  render(<Services axes={axes} query={query} revision={0} refresh={refresh} />);
  return refresh;
}

function tagInput() {
  return screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
}

function suggestions() {
  return within(screen.getByRole("listbox", { name: "Tag suggestions" }))
    .getAllByRole("option");
}

describe("Services tag combobox", () => {
  it("supports axis and value completion from a row without writing until submission", async () => {
    const user = userEvent.setup();
    const refresh = renderServices({ role: ["api", "worker"], team: ["platform"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to billing" }));

    const tag = tagInput();
    expect(document.activeElement).toBe(tag);
    expect(tag.getAttribute("aria-expanded")).toBe("true");
    expect(suggestions().map((option) => option.textContent)).toEqual(["project", "role", "lang", "team"]);

    await user.type(tag, "ro");
    expect(tag.value).toBe("ro");
    expect(suggestions()).toHaveLength(1);
    expect(suggestions()[0].getAttribute("aria-selected")).toBe("true");
    expect(tag.getAttribute("aria-controls")).toBe(screen.getByRole("listbox").id);
    expect(tag.getAttribute("aria-activedescendant")).toBe(suggestions()[0].id);
    await user.keyboard("{Tab}");
    expect(tag.value).toBe("role:");
    expect(tag.selectionStart).toBe(5);
    expect(suggestions().map((option) => option.textContent)).toEqual(["api", "worker"]);
    expect(puts).toEqual([]);

    await user.type(tag, "wo");
    await user.keyboard("{Tab}");
    expect(tag.value).toBe("role:worker");
    expect(tag.selectionStart).toBe(11);
    expect(tag.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(puts).toEqual([]);

    await user.keyboard("{Enter}");
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1));
    expect(lookups).toEqual(["billing"]);
    expect(puts).toEqual([{ service: "billing", tags: { project: "onepixel", role: "worker" } }]);
  });

  it("starts Tag a service on the service name and tabs into the same combobox", async () => {
    const user = userEvent.setup();
    renderServices({ team: ["platform"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Tag a service" }));
    const name = screen.getByRole("textbox", { name: "Service name" });
    expect(document.activeElement).toBe(name);

    await user.type(name, "billing");
    await user.keyboard("{Tab}");
    const tag = tagInput();
    expect(document.activeElement).toBe(tag);
    expect(suggestions().map((option) => option.textContent)).toEqual(["project", "role", "lang", "team"]);
    await user.type(tag, "team");
    await user.keyboard("{Tab}");
    await user.type(tag, "pla");
    await user.keyboard("{Tab}");
    expect(puts).toEqual([]);
    await user.keyboard("{Enter}");
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "onepixel", team: "platform" } });
  });

  it("offers starters on an empty registry and never promotes their example values", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    expect(suggestions().map((option) => option.textContent)).toEqual(["project", "role", "lang"]);

    const tag = tagInput();
    await user.type(tag, "role:");
    expect(screen.queryByRole("listbox")).toBeNull();
    await user.type(tag, "custom");
    expect(tag.value).toBe("role:custom");
  });

  it("normalizes and deduplicates saved axes and values with the starter axes", async () => {
    const user = userEvent.setup();
    renderServices({
      " Team ": [" Platform ", "platform"],
      team: ["Worker"],
      ROLE: ["api"],
    });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    expect(suggestions().map((option) => option.textContent)).toEqual(["project", "role", "lang", "team"]);
    await user.type(tagInput(), "team:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["platform", "worker"]);
  });

  it("uses saved values across services and does not leak them when the axis changes", async () => {
    const user = userEvent.setup();
    renderServices({ team: ["platform"], role: ["api"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const tag = tagInput();

    await user.type(tag, "role:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["api"]);
    await user.clear(tag);
    await user.type(tag, "team:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["platform"]);
    expect(screen.queryByRole("option", { name: "api" })).toBeNull();
  });

  it("supports ambiguous arrow selection, manual colons, and separator deletion", async () => {
    const user = userEvent.setup();
    renderServices({ "role-type": ["background"], role: ["api", "worker"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const tag = tagInput();

    await user.type(tag, "ro");
    expect(suggestions().map((option) => option.textContent)).toEqual(["role", "role-type"]);
    await user.keyboard("{ArrowDown}{Tab}");
    expect(tag.value).toBe("role-type:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["background"]);

    await user.clear(tag);
    await user.type(tag, "role:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["api", "worker"]);
    await user.keyboard("{Backspace}");
    expect(tag.value).toBe("role");
    expect(suggestions().map((option) => option.textContent)).toEqual(["role", "role-type"]);
    await user.keyboard(":");
    expect(tag.value).toBe("role:");
    expect(suggestions().map((option) => option.textContent)).toEqual(["api", "worker"]);
  });

  it("accepts pointer selections without submitting", async () => {
    const user = userEvent.setup();
    renderServices({ team: ["platform"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.click(screen.getByRole("option", { name: "team" }));
    expect(tagInput().value).toBe("team:");
    await user.click(screen.getByRole("option", { name: "platform" }));
    expect(tagInput().value).toBe("team:platform");
    expect(tagInput().getAttribute("aria-expanded")).toBe("false");
    expect(puts).toEqual([]);
  });

  it("supports paste and Escape so a new value can beat a pending suggestion", async () => {
    const user = userEvent.setup();
    const refresh = renderServices({ role: ["worker"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const tag = tagInput();

    await user.paste("role:wo");
    expect(tag.value).toBe("role:wo");
    expect(suggestions()[0].textContent).toBe("worker");
    await user.keyboard("{Escape}");
    expect(tag.getAttribute("aria-expanded")).toBe("false");
    expect(tag.value).toBe("role:wo");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(refresh).toHaveBeenCalled());
    expect(puts).toEqual([{ service: "api", tags: { role: "wo" } }]);
  });

  it("allows normal Tab and Shift+Tab when no completion is pending", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const tag = tagInput();

    await user.keyboard("{Tab}");
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Save tag" }));
    await user.click(tag);
    await user.type(tag, "ro");
    await user.keyboard("{Shift>}{Tab}{/Shift}");
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Service name" }));
    expect(tag.value).toBe("ro");
    await user.click(tag);
    await user.clear(tag);
    await user.paste("role:worker");
    await user.keyboard("{Tab}");
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Save tag" }));
    expect(puts).toEqual([]);
  });

  it("does not save on blur or cancellation", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.paste("team:platform");
    await user.click(screen.getByRole("button", { name: "Tag a service" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(puts).toEqual([]);
  });

  it("allows new axes and values with an empty registry", async () => {
    const user = userEvent.setup();
    const refresh = renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.paste(" Customer-Tier : Gold ");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(refresh).toHaveBeenCalled());
    expect(puts).toEqual([{ service: "api", tags: { "customer-tier": "gold" } }]);
  });

  it.each([
    ["missing separator", "role"],
    ["missing axis", ":worker"],
    ["missing value", "role:"],
    ["extra separator", "role:worker:blue"],
    ["invalid axis", "role_name:worker"],
    ["invalid value", "role:front_end"],
  ])("rejects an invalid draft with %s", async (_name, draft) => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.paste(draft);
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(tagInput().getAttribute("aria-invalid")).toBe("true");
    expect(tagInput().value).toBe(draft);
    expect(puts).toEqual([]);
  });

  it("preserves the draft and reports server errors", async () => {
    const user = userEvent.setup();
    putStatus = 400;
    const refresh = renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    await user.paste("lang:go");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    expect((await screen.findByRole("alert")).textContent).toContain("at most 5 axes");
    expect(tagInput().value).toBe("lang:go");
    expect(refresh).not.toHaveBeenCalled();
  });

  it("keeps the axis locked while editing only its value", async () => {
    const user = userEvent.setup();
    services[1].tags = { project: "onepixel", role: "api" };
    renderServices({ project: ["onepixel"] });
    await user.click(await screen.findByRole("button", { name: "Edit project:onepixel for billing" }));
    const tag = tagInput();
    expect(tag.value).toBe("project:onepixel");
    expect(document.activeElement).toBe(tag);

    await user.clear(tag);
    await user.type(tag, "duckparq");
    expect(tag.value).toBe("project:duckparq");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "duckparq", role: "api" } });
  });

  it("removes a tag without depending on the draft", async () => {
    const user = userEvent.setup();
    services[1].tags = { project: "onepixel", role: "api" };
    renderServices({ project: ["onepixel"], role: ["api"] });
    await user.click(await screen.findByRole("button", { name: "Edit role:api for billing" }));
    await user.click(screen.getByRole("button", { name: "Remove tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).toEqual({ service: "billing", tags: { project: "onepixel" } });
  });

  it("uses visible focus and theme tokens for the narrow-screen menu", async () => {
    const user = userEvent.setup();
    renderServices();
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Add tag to api" }));
    const tag = tagInput();
    const list = screen.getByRole("listbox");
    expect(tag.className).toContain("dp-input");
    expect(list.className).toContain("bg-dp-surface");
    expect(list.className).toContain("w-full");
    expect(list.className).toContain("max-h-48");
    await user.type(tag, "ro");
    expect(screen.getByRole("option", { name: "role" }).className).toContain("text-dp-heading");
  });
});
