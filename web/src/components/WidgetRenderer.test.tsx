import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { WidgetInput } from "../lib/dashboards";
import { WidgetRenderer } from "./WidgetRenderer";

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

const input: WidgetInput = {
  title: "Requests",
  kind: "stat",
  width: "third",
  query: {
    signal: "metrics",
    name: "http.requests",
    filters: [],
    agg: "sum",
    range: "1h",
    shape: "single",
  },
};

beforeEach(() => vi.clearAllMocks());

describe("WidgetRenderer service diagnostics", () => {
  it("does not block empty results and shares identical widget lookups", async () => {
    let resolveServices!: (value: Response) => void;
    let queryRequests = 0;
    let serviceRequests = 0;
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL) => {
      if (String(url) === "/api/v1/query") {
        queryRequests += 1;
        return Promise.resolve(jsonResponse({ value: null, previous: null, delta: null }));
      }
      if (String(url).startsWith("/api/v1/services")) {
        serviceRequests += 1;
        return new Promise<Response>((resolve) => { resolveServices = resolve; });
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));

    render(
      <>
        <WidgetRenderer input={input} range="1h" tags={{ project: "one" }} onServices={vi.fn()} />
        <WidgetRenderer
          input={{ ...input, title: "Other requests" }}
          range="1h"
          tags={{ project: "one" }}
          onServices={vi.fn()}
        />
      </>,
    );

    await waitFor(() => expect(screen.getAllByText("No data in this range")).toHaveLength(2));
    expect(queryRequests).toBe(2);
    expect(serviceRequests).toBe(1);
    await act(async () => resolveServices(jsonResponse({ serviceDetails: [] })));
    expect(await screen.findAllByText("No services match these tags")).toHaveLength(2);
  });

  it("only renders the latest widget response after rapid filter changes", async () => {
    const resolvers = new Map<string, (value: Response) => void>();
    vi.stubGlobal("fetch", vi.fn((_url, init) => {
      const body = JSON.parse(String(init?.body)) as { tags: Record<string, string> };
      return new Promise<Response>((resolve) => { resolvers.set(body.tags.project, resolve); });
    }));
    const view = render(
      <WidgetRenderer input={input} range="1h" tags={{ project: "old" }} onServices={vi.fn()} />,
    );
    view.rerender(
      <WidgetRenderer input={input} range="1h" tags={{ project: "latest" }} onServices={vi.fn()} />,
    );
    await waitFor(() => expect(resolvers.size).toBe(2));
    await act(async () => {
      resolvers.get("latest")!(jsonResponse({ value: 2, previous: 1, delta: 1 }));
    });
    expect(await screen.findByText("2")).toBeTruthy();
    await act(async () => {
      resolvers.get("old")!(jsonResponse({ value: 99, previous: 98, delta: 1 }));
    });
    expect(screen.queryByText("99")).toBeNull();
  });

  it("forces fresh diagnostics on dashboard refresh and still shares identical widgets", async () => {
    let serviceRequests = 0;
    const serviceResolvers: Array<(value: Response) => void> = [];
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL) => {
      if (String(url) === "/api/v1/query") {
        return Promise.resolve(jsonResponse({ value: null, previous: null, delta: null }));
      }
      if (String(url).startsWith("/api/v1/services")) {
        serviceRequests += 1;
        return new Promise<Response>((resolve) => { serviceResolvers.push(resolve); });
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));
    const common = { input, range: "1h" as const, tags: { project: "one" }, onServices: vi.fn() };
    const view = render(
      <>
        <WidgetRenderer {...common} />
        <WidgetRenderer {...common} input={{ ...input, title: "Other requests" }} />
      </>,
    );
    await waitFor(() => expect(serviceRequests).toBe(1));
    await act(async () => serviceResolvers[0](jsonResponse({
      serviceDetails: [{ name: "first", lastSeen: null, tags: { project: "one" } }],
    })));
    expect(await screen.findAllByText("No data in this range")).toHaveLength(2);

    view.rerender(
      <>
        <WidgetRenderer {...common} revision={1} />
        <WidgetRenderer {...common} input={{ ...input, title: "Other requests" }} revision={1} />
      </>,
    );
    await waitFor(() => expect(serviceRequests).toBe(2));
    await act(async () => serviceResolvers[1](jsonResponse({ serviceDetails: [] })));
    expect(await screen.findAllByText("No services match these tags")).toHaveLength(2);
  });

  it("reuses a settled refresh result for a staggered identical widget", async () => {
    let serviceRequests = 0;
    const serviceResolvers: Array<(value: Response) => void> = [];
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL) => {
      if (String(url) === "/api/v1/query") {
        return Promise.resolve(jsonResponse({ value: null, previous: null, delta: null }));
      }
      if (String(url).startsWith("/api/v1/services")) {
        serviceRequests += 1;
        return new Promise<Response>((resolve) => { serviceResolvers.push(resolve); });
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));
    const onServices = vi.fn();
    const common = { input, range: "1h" as const, tags: { project: "one" }, onServices };
    const view = render(<WidgetRenderer {...common} revision={0} />);
    await waitFor(() => expect(serviceRequests).toBe(1));
    await act(async () => serviceResolvers[0](jsonResponse({ serviceDetails: [] })));

    view.rerender(<WidgetRenderer {...common} revision={1} />);
    await waitFor(() => expect(serviceRequests).toBe(2));
    await act(async () => serviceResolvers[1](jsonResponse({ serviceDetails: [] })));
    expect(await screen.findByText("No services match these tags")).toBeTruthy();

    view.rerender(
      <>
        <WidgetRenderer key="first" {...common} revision={1} />
        <WidgetRenderer key="second" {...common} input={{ ...input, title: "Staggered" }} revision={1} />
      </>,
    );
    expect(await screen.findAllByText("No services match these tags")).toHaveLength(2);
    expect(serviceRequests).toBe(2);
  });

  it("fetches fresh services when a remounted widget advances generations", async () => {
    let serviceRequests = 0;
    const serviceResolvers: Array<(value: Response) => void> = [];
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL) => {
      if (String(url) === "/api/v1/query") {
        return Promise.resolve(jsonResponse({ value: null, previous: null, delta: null }));
      }
      if (String(url).startsWith("/api/v1/services")) {
        serviceRequests += 1;
        return new Promise<Response>((resolve) => { serviceResolvers.push(resolve); });
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));
    const common = { input, range: "1h" as const, tags: { project: "one" }, onServices: vi.fn() };
    const first = render(<WidgetRenderer {...common} revision={1} />);
    await waitFor(() => expect(serviceRequests).toBe(1));
    await act(async () => serviceResolvers[0](jsonResponse({
      serviceDetails: [{ name: "old", lastSeen: null, tags: { project: "one" } }],
    })));
    first.unmount();

    render(<WidgetRenderer {...common} revision={2} />);
    await waitFor(() => expect(serviceRequests).toBe(2));
    await act(async () => serviceResolvers[1](jsonResponse({ serviceDetails: [] })));
    expect(await screen.findByText("No services match these tags")).toBeTruthy();
  });

  it("displays structured operation subtitle, unit, and notices", async () => {
    vi.stubGlobal("fetch", vi.fn(() =>
      Promise.resolve(
        jsonResponse({
          value: 42.5,
          previous: 40,
          delta: 2.5,
          unit: "ms",
          notices: ["Estimated from explicit bins"],
        }),
      ),
    ));

    const structuredInput: WidgetInput = {
      title: "Latency p95",
      kind: "stat",
      width: "third",
      query: {
        signal: "metrics",
        name: "http.duration",
        filters: [],
        operation: "histogram_p95",
        metric_type: "histogram",
        aggregation_temporality: "DELTA",
        unit: "ms",
        range: "1h",
        shape: "single",
      },
    };

    render(<WidgetRenderer input={structuredInput} range="1h" tags={{}} onServices={vi.fn()} />);

    expect(await screen.findByText("metrics · histogram_p95 · 1h")).toBeTruthy();
    expect(screen.getByText("ms")).toBeTruthy();
    expect(screen.getByText("Estimated from explicit bins")).toBeTruthy();
  });
});
