import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ServiceDetail, TagAxes } from "../lib/tags";
import { Services } from "./Services";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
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
    {
      name: "api",
      lastSeen: "2026-12-11T12:00:00Z",
      tags: { team: "infra" },
    },
    {
      name: "billing",
      lastSeen: null,
      tags: { project: "onepixel" },
    },
  ];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "PUT") {
      puts.push(JSON.parse(String(init.body)));
      if (putStatus !== 200) {
        return jsonResponse({ error: "invalid service tags: at most 5 axes are allowed" }, putStatus);
      }
      return jsonResponse({});
    }
    if (url.startsWith("/api/v1/services")) {
      const wanted = new URLSearchParams(url.split("?")[1]).get("service");
      if (wanted) lookups.push(wanted);
      return jsonResponse({
        serviceDetails: wanted ? services.filter((service) => service.name === wanted) : services,
      });
    }
    throw new Error(`unexpected fetch ${url}`);
  }));
});

function renderServices(axes: TagAxes = {}) {
  const refresh = vi.fn();
  render(<Services axes={axes} query="" revision={0} refresh={refresh} />);
  return refresh;
}

async function openServiceTag(service: string) {
  await userEvent.click(await screen.findByRole("button", { name: `Add tag to ${service}` }));
  return screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
}

function optionNames() {
  return screen.queryAllByRole("option").map((option) => option.textContent);
}

describe("Services TagInput", () => {
  it("completes the full keyboard walkthrough before one merged PUT", async () => {
    const user = userEvent.setup();
    const refresh = renderServices({
      role: ["api", "worker"],
      team: ["platform"],
    });
    const tag = await openServiceTag("api");

    expect(document.activeElement).toBe(tag);
    expect(tag.getAttribute("aria-expanded")).toBe("true");
    expect(optionNames()).toEqual(["project", "role", "lang", "team"]);
    expect(puts).toEqual([]);

    await user.type(tag, "ro");
    expect(optionNames()).toEqual(["role"]);
    expect(tag.getAttribute("aria-activedescendant")).toBe(
      screen.getByRole("option", { name: "role" }).id,
    );
    await user.keyboard("{Tab}");
    expect(tag.value).toBe("role:");
    expect(tag.selectionStart).toBe(5);
    expect(tag.selectionEnd).toBe(5);
    expect(document.activeElement).toBe(tag);
    expect(optionNames()).toEqual(["api", "worker"]);
    expect(puts).toEqual([]);

    await user.type(tag, "wo");
    expect(screen.getByRole("option", { name: "worker" }).getAttribute("aria-selected")).toBe("true");
    await user.keyboard("{Tab}");
    expect(tag.value).toBe("role:worker");
    expect(tag.selectionStart).toBe(11);
    expect(document.activeElement).toBe(tag);
    expect(tag.getAttribute("aria-expanded")).toBe("false");
    expect(puts).toEqual([]);

    await user.keyboard("{Enter}");
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1));
    expect(lookups).toEqual(["api"]);
    expect(puts).toEqual([{
      service: "api",
      tags: { team: "infra", role: "worker" },
    }]);
  });

  it("starts Tag a service at its name and tabs into the same controlled input", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    await screen.findByText("billing");
    await user.click(screen.getByRole("button", { name: "Tag a service" }));
    const name = screen.getByLabelText("Service name") as HTMLInputElement;
    const tag = screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
    expect(document.activeElement).toBe(name);

    await user.type(name, "billing");
    await user.keyboard("{Tab}");
    expect(document.activeElement).toBe(tag);
    await user.type(tag, "Role:Worker");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(lookups).toEqual(["billing"]);
    expect(puts[0]).toEqual({
      service: "billing",
      tags: { project: "onepixel", role: "worker" },
    });
  });

  it("shows each normalized saved starter once while retaining custom axes", async () => {
    renderServices({ " Project ": ["onepixel"], " Role ": ["worker"], Team: ["platform"], team: ["sandbox"] });
    await openServiceTag("api");
    expect(optionNames()).toEqual(["project", "role", "lang", "team"]);

    const tag = screen.getByRole("combobox", { name: "Tag" });
    await userEvent.type(tag, "team:");
    expect(optionNames()).toEqual(["platform", "sandbox"]);
  });

  it("reuses custom values without leaking values when the axis changes", async () => {
    const user = userEvent.setup();
    renderServices({ team: ["platform"], role: ["worker"] });
    const tag = await openServiceTag("api");
    await user.type(tag, "team:");
    expect(optionNames()).toEqual(["platform"]);

    await user.clear(tag);
    await user.type(tag, "role:");
    expect(optionNames()).toEqual(["worker"]);
    expect(screen.queryByRole("option", { name: "platform" })).toBeNull();
  });

  it("supports ambiguous prefixes, arrow selection, and pointer completion without saving", async () => {
    const user = userEvent.setup();
    renderServices({ roster: ["alpha"], role: ["api"] });
    const tag = await openServiceTag("api");
    await user.type(tag, "ro");
    expect(optionNames()).toEqual(["role", "roster"]);
    await user.keyboard("{ArrowDown}{Tab}");
    expect(tag.value).toBe("roster:");
    expect(optionNames()).toEqual(["alpha"]);

    await user.click(screen.getByRole("option", { name: "alpha" }));
    expect(tag.value).toBe("roster:alpha");
    expect(document.activeElement).toBe(tag);
    expect(tag.getAttribute("aria-expanded")).toBe("false");
    expect(puts).toEqual([]);
  });

  it("scrolls the arrow-selected option into view", async () => {
    const scrollIntoView = vi.fn();
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
      configurable: true,
      value: scrollIntoView,
    });
    try {
      const user = userEvent.setup();
      renderServices({ region: ["us", "eu"] });
      const tag = await openServiceTag("api");
      await user.type(tag, "re");
      await user.keyboard("{ArrowDown}");
      expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    } finally {
      delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView;
    }
  });

  it("accepts a manually typed colon literally and returns to axis mode after backspace", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    const tag = await openServiceTag("api");
    await user.type(tag, "ro:");
    expect(tag.value).toBe("ro:");
    expect(screen.queryByRole("option", { name: "worker" })).toBeNull();

    await user.keyboard("{Backspace}");
    expect(tag.value).toBe("ro");
    expect(optionNames()).toEqual(["role"]);
  });

  it("supports pasting a complete pair and submitting it directly", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    const tag = await openServiceTag("api");
    await user.paste("role:worker");
    expect(tag.value).toBe("role:worker");
    expect(screen.getByRole("option", { name: "worker" }).getAttribute("aria-selected")).toBe("true");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].tags).toEqual({ team: "infra", role: "worker" });
  });

  it("dismisses suggestions with Escape while preserving a new prefix value for Enter submission", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    const tag = await openServiceTag("api");
    await user.type(tag, "role:work");
    expect(optionNames()).toEqual(["worker"]);
    await user.keyboard("{Escape}");
    expect(tag.value).toBe("role:work");
    expect(tag.getAttribute("aria-expanded")).toBe("false");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].tags.role).toBe("work");
  });

  it("lets Tab and Shift+Tab leave an empty field instead of trapping focus", async () => {
    const user = userEvent.setup();
    renderServices();
    const tag = await openServiceTag("api");
    await user.keyboard("{Tab}");
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Save tag" }));

    await user.click(tag);
    await user.keyboard("{Shift>}{Tab}{/Shift}");
    expect(document.activeElement).toBe(screen.getByLabelText("Service name"));
  });

  it("restores a locked separator without duplicating the axis on Backspace", async () => {
    const user = userEvent.setup();
    renderServices({ project: ["onepixel"] });
    await user.click(await screen.findByRole("button", {
      name: "Edit project:onepixel for billing",
    }));
    const tag = screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
    tag.setSelectionRange(8, 8);
    await user.keyboard("{Backspace}");
    expect(tag.value).toBe("project:onepixel");
    expect(tag.selectionStart).toBe(8);
    expect(puts).toEqual([]);
  });

  it("does not complete for composition keys and saves nothing on blur or cancel", async () => {
    const user = userEvent.setup();
    renderServices({ role: ["worker"] });
    const tag = await openServiceTag("api");
    await user.type(tag, "ro");
    fireEvent.compositionStart(tag);
    fireEvent.keyDown(tag, { key: "Tab", isComposing: true });
    expect(tag.value).toBe("ro");
    fireEvent.compositionEnd(tag);

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(puts).toEqual([]);
    expect(screen.queryByRole("combobox", { name: "Tag" })).toBeNull();
  });

  it.each([
    ["role", /axis:value/],
    ["role:worker:extra", /only one colon/],
    [":worker", /Axis must be/],
    ["bad_axis:worker", /Axis must be/],
    ["role:bad.value", /Value must be/],
  ])("rejects invalid draft %s inline without any request", async (draft, message) => {
    const user = userEvent.setup();
    renderServices();
    const tag = await openServiceTag("api");
    await user.clear(tag);
    await user.paste(draft);
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    expect((await screen.findByRole("alert")).textContent).toMatch(message);
    expect(tag.value).toBe(draft);
    expect(lookups).toEqual([]);
    expect(puts).toEqual([]);
  });

  it("preserves the draft when the server rejects instance limits", async () => {
    const user = userEvent.setup();
    putStatus = 400;
    const refresh = renderServices();
    const tag = await openServiceTag("api");
    await user.paste("env:production");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    expect((await screen.findByRole("alert")).textContent).toContain("at most 5 axes");
    expect(tag.value).toBe("env:production");
    expect(puts).toHaveLength(1);
    expect(refresh).not.toHaveBeenCalled();
  });

  it("restores combobox focus and caret after a failed async submission", async () => {
    const user = userEvent.setup();
    putStatus = 400;
    renderServices();
    const tag = await openServiceTag("api");
    await user.paste("role:work");
    tag.setSelectionRange(6, 6);
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await screen.findByRole("alert");
    expect(document.activeElement).toBe(tag);
    expect(tag.value).toBe("role:work");
    expect(tag.selectionStart).toBe(6);
    expect(tag.selectionEnd).toBe(6);
  });

  it("submits only once while a save is already in flight", async () => {
    renderServices();
    const tag = await openServiceTag("api");
    const form = tag.closest("form");
    fireEvent.change(tag, { target: { value: "role:worker" } });
    fireEvent.submit(form!);
    fireEvent.submit(form!);
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(lookups).toEqual(["api"]);
  });

  it("does not let a stale save completion close a newer editor", async () => {
    const user = userEvent.setup();
    const refresh = renderServices();
    await screen.findByText("billing");
    const fetchMock = vi.mocked(fetch);
    const originalFetch = fetchMock.getMockImplementation()!;
    let resolvePut!: (response: Response) => void;
    fetchMock.mockImplementation((input, init) => {
      if (init?.method === "PUT") {
        puts.push(JSON.parse(String(init.body)));
        return new Promise((resolve) => { resolvePut = resolve; });
      }
      return originalFetch(input, init);
    });

    const first = await openServiceTag("api");
    await user.click(first);
    await user.paste("role:worker");
    fireEvent.submit(first.closest("form")!);
    await waitFor(() => expect(puts).toHaveLength(1));

    const secondButton = screen.getByRole("button", { name: "Add tag to billing" });
    await user.click(secondButton);
    const second = screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
    expect((screen.getByLabelText("Service name") as HTMLInputElement).value).toBe("billing");
    expect(second.matches(":disabled")).toBe(false);
    expect((screen.getByRole("button", { name: "Save tag" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.submit(second.closest("form")!);
    expect(puts).toHaveLength(1);

    await act(async () => {
      resolvePut(jsonResponse({}));
      await Promise.resolve();
    });
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("combobox", { name: "Tag" })).toBe(second);
    expect((screen.getByLabelText("Service name") as HTMLInputElement).value).toBe("billing");
    expect((screen.getByRole("button", { name: "Save tag" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("keeps the axis locked while editing and merges an exact-service lookup", async () => {
    const user = userEvent.setup();
    renderServices({ project: ["onepixel", "duckparq"] });
    await user.click(await screen.findByRole("button", {
      name: "Edit project:onepixel for billing",
    }));
    const tag = screen.getByRole("combobox", { name: "Tag" }) as HTMLInputElement;
    expect(tag.value).toBe("project:onepixel");
    await user.clear(tag);
    expect(tag.value).toBe("project:");
    await user.type(tag, "duckparq");
    await user.click(screen.getByRole("button", { name: "Save tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(lookups).toEqual(["billing"]);
    expect(puts[0]).toEqual({
      service: "billing",
      tags: { project: "duckparq" },
    });
  });

  it("removes a locked tag while preserving unrelated tags", async () => {
    const user = userEvent.setup();
    services[1].tags = { project: "onepixel", role: "api" };
    renderServices({ project: ["onepixel"], role: ["api"] });
    await user.click(await screen.findByRole("button", { name: "Edit role:api for billing" }));
    await user.click(screen.getByRole("button", { name: "Remove tag" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(lookups).toEqual(["billing"]);
    expect(puts[0]).toEqual({
      service: "billing",
      tags: { project: "onepixel" },
    });
  });

  it("exposes listbox state and active option while using full-width theme-token styling", async () => {
    renderServices({ role: ["api", "worker"] });
    const tag = await openServiceTag("api");
    const listbox = screen.getByRole("listbox", { name: "Tag suggestions" });
    expect(tag.getAttribute("aria-controls")).toBe(listbox.id);
    expect(tag.getAttribute("aria-autocomplete")).toBe("list");
    expect(listbox.className).toContain("w-full");
    expect(listbox.className).toContain("max-h-48");
    expect(listbox.className).toContain("bg-dp-surface");

    await userEvent.type(tag, "ro");
    const option = within(listbox).getByRole("option", { name: "role" });
    expect(tag.getAttribute("aria-activedescendant")).toBe(option.id);
    expect(option.className).toContain("bg-dp-mist-soft");
  });
});
