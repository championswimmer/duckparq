import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_METRIC_LOCATION,
  buildMetricQuery,
  frozenMetricShareURL,
  readMetricLocation,
  writeMetricLocation,
  type MetricLocation,
  type MetricMetadata,
} from "../lib/metrics";
import { Metrics } from "./Metrics";
import { Services } from "./Services";

vi.mock("../components/TimeSeriesChart", () => ({
  TimeSeriesChart: ({
    title,
    subtitle,
    unit,
    data,
    series,
  }: {
    title: string;
    subtitle: string;
    unit: string;
    data: Array<Array<number | null>>;
    series: Array<{ label: string }>;
  }) => (
    <div data-testid="metric-chart" data-unit={unit} data-columns={data.length}>
      <h3>{title}</h3>
      <span>{subtitle}</span>
      {series.map((item) => <span key={item.label}>{item.label}</span>)}
      <span>{data.slice(1).flat().filter((value) => value == null).length} gaps</span>
    </div>
  ),
}));

const queue: MetricMetadata = {
  kind: "gauge",
  type: "gauge",
  name: "queue.depth",
  unit: "item",
  temporality: "",
  monotonic: false,
  services: ["worker"],
  last_seen: "2026-12-11T11:59:00.000Z",
  dimension_keys: ["queue"],
  dimension_values: { queue: ["critical", "default"] },
  valid_operations: ["gauge_level"],
};
const requests: MetricMetadata = {
  kind: "cumulative_counter",
  type: "sum",
  name: "http.server.requests",
  unit: "request",
  temporality: "CUMULATIVE",
  monotonic: true,
  services: ["api", "edge"],
  last_seen: "2026-12-11T11:58:00.000Z",
  dimension_keys: ["http.route", "http.method"],
  dimension_values: {
    "http.route": ["/checkout", "/health"],
    "http.method": ["GET", "POST"],
  },
  valid_operations: ["cumulative_increase", "throughput"],
};
const latency: MetricMetadata = {
  kind: "histogram",
  type: "histogram",
  name: "http.server.duration",
  unit: "ms",
  temporality: "DELTA",
  monotonic: false,
  services: ["api"],
  last_seen: "2026-12-11T11:57:00.000Z",
  dimension_keys: ["http.route"],
  dimension_values: { "http.route": ["/checkout", "/health"] },
  valid_operations: [
    "observation_count",
    "weighted_mean",
    "histogram_p50",
    "histogram_p95",
    "histogram_p99",
  ],
};
const oldHistogram: MetricMetadata = {
  ...latency,
  name: "legacy.duration",
  valid_operations: ["observation_count", "weighted_mean"],
  dimension_keys: [],
  dimension_values: {},
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const serviceResponse = (names = ["api", "edge", "worker"]) => ({
  serviceDetails: names.map((name) => ({ name, lastSeen: null, tags: {} })),
});

const baseLocation: MetricLocation = {
  ...DEFAULT_METRIC_LOCATION,
  start: "2026-12-11T11:00:00.000Z",
  end: "2026-12-11T12:00:00.000Z",
};

beforeEach(() => {
  vi.clearAllMocks();
  window.history.replaceState(null, "", "/metrics");
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText: vi.fn().mockResolvedValue(undefined) },
  });
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/metrics/discover")) {
        return Promise.resolve(jsonResponse({ metrics: [queue, requests, latency, oldHistogram] }));
      }
      if (url.includes("/api/v1/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return Promise.resolve(
        jsonResponse({
          timestamps: [Date.parse(baseLocation.start) / 1000, Date.parse(baseLocation.end) / 1000],
          series: [{ name: "api", values: [12, null] }],
          truncated: false,
          notices: [],
        }),
      );
    }),
  );
});

function Harness({
  initial = baseLocation,
  tagQuery = "",
}: {
  initial?: MetricLocation;
  tagQuery?: string;
}) {
  const [location, setLocation] = useState(initial);
  return (
    <>
      <output data-testid="metric-url">{new URLSearchParams(
        writeMetricLocation(new URLSearchParams(), location),
      ).toString()}</output>
      <Metrics
        location={location}
        tagQuery={tagQuery}
        onLocationChange={setLocation}
        onConnect={vi.fn()}
      />
    </>
  );
}

describe("metric URL and contract helpers", () => {
  it("round-trips every selector and freezes the displayed UTC share window", () => {
    const location: MetricLocation = {
      ...baseLocation,
      search: "http.",
      metric: requests.name,
      kind: requests.kind,
      type: requests.type,
      unit: requests.unit,
      temporality: requests.temporality ?? "",
      monotonic: "true",
      service: "api",
      operation: "throughput",
      filters: [{ key: "http.route", value: "/checkout?a=b" }],
      groupBy: "http.route",
      range: "6h",
    };
    const params = new URLSearchParams("tag=environment:prod");
    writeMetricLocation(params, location);

    expect(readMetricLocation(params.toString())).toEqual(location);
    expect(params.getAll("tag")).toEqual(["environment:prod"]);
    expect(params.get("start")).toBe(location.start);
    expect(params.get("end")).toBe(location.end);
    const shared = new URL(frozenMetricShareURL("https://duckparq.test/traces?trace_id=x", location));
    expect(shared.pathname).toBe("/metrics");
    expect(shared.searchParams.get("view")).toBeNull();
    expect(shared.searchParams.get("metric")).toBe(requests.name);
    expect(shared.searchParams.get("start")).toBe(location.start);
    expect(shared.searchParams.get("trace_id")).toBe("x");
  });

  describe("metric service lookup sharing", () => {
    it("reuses the session's first Services navigation lookup", async () => {
      let serviceRequests = 0;
      vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/v1/services")) {
          serviceRequests += 1;
          return Promise.resolve(jsonResponse({
            serviceDetails: [{ name: "shared-registry", lastSeen: null, tags: {} }],
          }));
        }
        if (url.includes("/metrics/discover")) {
          return Promise.resolve(jsonResponse({ metrics: [] }));
        }
        return Promise.reject(new Error(`unexpected fetch ${url}`));
      }));

      const first = render(
        <Services axes={{}} query="" revision={0} refresh={vi.fn()} />,
      );
      expect(await screen.findByText("shared-registry")).toBeTruthy();
      first.unmount();

      render(<Harness />);
      await screen.findByRole("heading", { name: "Metric catalog" });
      expect(serviceRequests).toBe(1);
    });
  });

  it("builds the current exact metric query and preserves repeated global tags", () => {
    const spec = buildMetricQuery(
      {
        ...baseLocation,
        metric: requests.name,
        kind: requests.kind,
        type: requests.type,
        unit: requests.unit,
        temporality: "CUMULATIVE",
        monotonic: "true",
        service: "api",
        operation: "throughput",
        groupBy: "http.route",
        filters: [{ key: "http.method", value: "POST" }],
      },
      "tag=environment:prod&tag=region:eu",
    );

    expect(spec).toEqual(expect.objectContaining({
      signal: "metrics",
      name: requests.name,
      operation: "throughput",
      metric_type: "cumulative_counter",
      unit: "request",
      aggregation_temporality: "CUMULATIVE",
      monotonic: true,
      service: "api",
      filters: [{ key: "http.method", eq: "POST" }],
      group_by: "http.route",
      tags: { environment: "prod", region: "eu" },
      range: { start: baseLocation.start, end: baseLocation.end },
    }));
  });
});

describe("Metrics", () => {
  it("finds by search, passes global tags, and picks operation defaults for each metric kind", async () => {
    const user = userEvent.setup();
    render(<Harness tagQuery="tag=environment:prod&tag=region:eu" />);
    await screen.findByRole("button", { name: /queue\.depth/ });

    await user.type(screen.getByLabelText("Search metrics"), "http.");
    await user.click(screen.getByRole("button", { name: "Find metrics" }));
    await waitFor(() => {
      const discovery = vi.mocked(fetch).mock.calls.find(
        ([url]) => String(url).includes("/discover") && new URL(String(url), "http://test").searchParams.get("q") === "http.",
      );
      const parsed = new URL(String(discovery?.[0]), "http://test");
      expect(parsed.searchParams.getAll("tag")).toEqual(["environment:prod", "region:eu"]);
    });

    await user.click(screen.getByRole("button", { name: /queue\.depth/ }));
    expect((await screen.findByLabelText("Operation") as HTMLSelectElement).value).toBe("gauge_level");
    await user.click(screen.getByRole("button", { name: /http\.server\.requests/ }));
    expect((await screen.findByLabelText("Operation") as HTMLSelectElement).value).toBe("throughput");
    await user.click(screen.getByRole("button", { name: /http\.server\.duration/ }));
    expect((await screen.findByLabelText("Operation") as HTMLSelectElement).value).toBe("histogram_p95");
    await user.click(screen.getByRole("button", { name: /legacy\.duration/ }));
    expect((await screen.findByLabelText("Operation") as HTMLSelectElement).value).toBe("weighted_mean");
  });

  it("searches as you type with a debounce, ranks matches, and highlights words", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    await screen.findByRole("button", { name: /queue\.depth/ });
    const discoveryQueries = () => vi.mocked(fetch).mock.calls
      .filter(([url]) => String(url).includes("/metrics/discover"))
      .map(([url]) => new URL(String(url), "http://test").searchParams.get("q"));
    expect(discoveryQueries()).toEqual([null]);

    const input = screen.getByLabelText("Search metrics");
    expect(input.getAttribute("placeholder")).toBe("http request");
    await user.type(input, "server http");
    // Typing alone, without Enter, applies the search once the debounce settles.
    await waitFor(() => expect(discoveryQueries()).toContain("server http"), { timeout: 2000 });
    expect(discoveryQueries().filter((q) => q !== null && q !== "server http")).toEqual([]);
    expect(screen.getByTestId("metric-url").textContent).toContain("metric_q=server+http");

    const list = await screen.findByLabelText("Discovered metrics");
    const marks = Array.from(list.querySelectorAll("mark")).map((mark) => mark.textContent);
    expect(marks).toContain("http");
    expect(marks).toContain("server");
    // Mocked response order is queue, requests, latency; ranking puts the
    // name that starts with a token and is shorter first.
    const order = within(list).getAllByRole("button").map((button) => button.textContent ?? "");
    expect(order[0]).toMatch(/^http\.server\.duration/);
    expect(order[1]).toMatch(/^http\.server\.requests/);
    expect(screen.getByText(/metric shapes/).getAttribute("aria-live")).toBe("polite");
  });

  it("does not wipe the selected metric when the debounced search is unchanged", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    await user.click(await screen.findByRole("button", { name: /queue\.depth/ }));
    await screen.findByLabelText("Operation");
    const input = screen.getByLabelText("Search metrics");
    await user.type(input, "  ");
    await new Promise((resolve) => setTimeout(resolve, 400));
    expect(screen.getByTestId("metric-url").textContent).toContain("metric=queue.depth");
    expect(screen.getByLabelText("Operation")).toBeTruthy();
  });

  it("applies an Enter submit immediately and cancels the pending debounce", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    await screen.findByRole("button", { name: /queue\.depth/ });
    const input = screen.getByLabelText("Search metrics");
    await user.type(input, "queue{Enter}");
    expect(screen.getByTestId("metric-url").textContent).toContain("metric_q=queue");
    const before = vi.mocked(fetch).mock.calls.length;
    await new Promise((resolve) => setTimeout(resolve, 400));
    const discoveries = vi.mocked(fetch).mock.calls.slice(before)
      .filter(([url]) => String(url).includes("/metrics/discover"));
    expect(discoveries).toHaveLength(0);
  });

  it("keeps a trailing space typed between words", async () => {
    const user = userEvent.setup();
    render(<Harness />);
    await screen.findByRole("button", { name: /queue\.depth/ });
    const input = screen.getByLabelText("Search metrics") as HTMLInputElement;
    await user.type(input, "http ");
    await waitFor(() => expect(screen.getByTestId("metric-url").textContent).toContain("metric_q=http"));
    expect(input.value).toBe("http ");
  });

  it("queries a route-grouped p95 with service and dimension selections", async () => {
    const user = userEvent.setup();
    render(<Harness tagQuery="tag=environment:prod" />);
    await screen.findByRole("button", { name: /http\.server\.duration/ });
    await user.selectOptions(screen.getByLabelText("Service"), "api");
    await user.click(screen.getByRole("button", { name: /http\.server\.duration/ }));
    await user.selectOptions(screen.getByLabelText("Group series by"), "http.route");
    await user.click(screen.getByRole("button", { name: "Add filter" }));
    await waitFor(() => {
      const queryCall = vi.mocked(fetch).mock.calls.find(
        ([url, init]) => String(url) === "/api/v1/query" && init?.body && JSON.parse(String(init.body)).group_by === "http.route",
      );
      expect(queryCall).toBeTruthy();
      expect(JSON.parse(String((queryCall?.[1] as RequestInit).body))).toEqual(expect.objectContaining({
        name: latency.name,
        operation: "histogram_p95",
        metric_type: "histogram",
        unit: "ms",
        aggregation_temporality: "DELTA",
        monotonic: false,
        tags: { environment: "prod" },
        service: "api",
        group_by: "http.route",
      }));
    });
    expect(screen.getByTestId("metric-chart").getAttribute("data-unit")).toBe("ms");
  });

  it("reopens a shared exact metric and shares the frozen window again", async () => {
    const shared = new URLSearchParams(
      "metric=http.server.requests&metric_kind=cumulative_counter&metric_type=sum&unit=request&temporality=CUMULATIVE&monotonic=true&operation=throughput&service=api&range=1h&start=2026-12-11T11%3A00%3A00.000Z&end=2026-12-11T12%3A00%3A00.000Z",
    );
    render(<Harness initial={readMetricLocation(shared.toString())} />);

    expect(await screen.findByRole("heading", { name: "Throughput" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Share" }));
    const copied = vi.mocked(navigator.clipboard.writeText).mock.calls[0][0];
    const url = new URL(copied);
    expect(url.searchParams.get("metric")).toBe(requests.name);
    expect(url.searchParams.get("start")).toBe("2026-12-11T11:00:00.000Z");
    expect(url.searchParams.get("end")).toBe("2026-12-11T12:00:00.000Z");
  });

  it("aborts obsolete discovery and query requests", async () => {
    const pendingDiscovery: Array<{ signal?: AbortSignal | null }> = [];
    let resolveQuery!: (response: Response) => void;
    const pendingQuery = new Promise<Response>((resolve) => { resolveQuery = resolve; });
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.includes("/metrics/discover")) {
          pendingDiscovery.push({ signal: init?.signal });
          return new Promise<Response>(() => {});
        }
        if (url.includes("/api/v1/services")) return Promise.resolve(jsonResponse(serviceResponse()));
        return pendingQuery;
      }),
    );
    const view = render(<Metrics location={baseLocation} tagQuery="" onLocationChange={vi.fn()} onConnect={vi.fn()} />);
    view.rerender(
      <Metrics
        location={{ ...baseLocation, search: "http." }}
        tagQuery=""
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    expect(pendingDiscovery[0]?.signal?.aborted).toBe(true);

    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL) => {
      if (String(input).includes("/metrics/discover")) {
        return Promise.resolve(jsonResponse({ metrics: [requests, latency] }));
      }
      if (String(input).includes("/api/v1/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return pendingQuery;
    });
    view.rerender(
      <Metrics
        location={{ ...baseLocation, metric: requests.name, kind: requests.kind, type: requests.type, unit: requests.unit, temporality: requests.temporality ?? "", monotonic: "true", operation: "throughput" }}
        tagQuery=""
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    await screen.findByRole("heading", { name: "http.server.requests" });
    const firstQuerySignal = vi.mocked(fetch).mock.calls.find(
      ([url]) => String(url) === "/api/v1/query",
    )?.[1]?.signal;
    view.rerender(
      <Metrics
        location={{ ...baseLocation, metric: requests.name, kind: requests.kind, type: requests.type, unit: requests.unit, temporality: requests.temporality ?? "", monotonic: "true", operation: "cumulative_increase" }}
        tagQuery=""
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    expect(firstQuerySignal?.aborted).toBe(true);
    await act(async () => resolveQuery(jsonResponse({ timestamps: [], series: [], truncated: false })));
  });

  it("distinguishes empty catalog, no range matches, and no tagged service", async () => {
    vi.mocked(fetch).mockImplementation((input) => {
      if (String(input).includes("/discover")) return Promise.resolve(jsonResponse({ metrics: [] }));
      if (String(input).includes("/services")) return Promise.resolve(jsonResponse(serviceResponse([])));
      return Promise.resolve(jsonResponse({ timestamps: [], series: [], truncated: false }));
    });
    const view = render(<Metrics location={baseLocation} tagQuery="" onLocationChange={vi.fn()} onConnect={vi.fn()} />);
    expect(await screen.findByRole("heading", { name: "No metrics yet" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Connect a source" }));

    view.rerender(
      <Metrics
        location={{ ...baseLocation, search: "missing" }}
        tagQuery=""
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    expect(await screen.findByRole("heading", { name: "No metrics match this range" })).toBeTruthy();

    view.rerender(
      <Metrics
        location={baseLocation}
        tagQuery="tag=environment:prod"
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    expect(await screen.findByRole("heading", { name: "No services match these tags" })).toBeTruthy();
  });

  it("preserves the primary empty state while service diagnostics are pending or fail", async () => {
    let rejectServices!: (error: Error) => void;
    vi.mocked(fetch).mockImplementation((input) => {
      if (String(input).includes("/discover")) return Promise.resolve(jsonResponse({ metrics: [] }));
      if (String(input).includes("/services")) {
        return new Promise<Response>((_resolve, reject) => { rejectServices = reject; });
      }
      return Promise.reject(new Error(`unexpected fetch ${input}`));
    });

    render(
      <Metrics
        location={baseLocation}
        tagQuery="tag=environment:prod"
        onLocationChange={vi.fn()}
        onConnect={vi.fn()}
      />,
    );
    expect(await screen.findByRole("heading", { name: "No metrics match this range" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "No services match these tags" })).toBeNull();

    await act(async () => rejectServices(new Error("registry unavailable")));
    expect(screen.getByRole("heading", { name: "No metrics match this range" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "No services match these tags" })).toBeNull();
  });

  it("renders 422 and load failures with retry, then recovers from empty queries", async () => {
    vi.mocked(fetch).mockImplementationOnce((input) =>
      String(input).includes("/discover")
        ? Promise.resolve(jsonResponse({ metrics: [queue] }))
        : Promise.resolve(jsonResponse(serviceResponse())),
    );
    vi.mocked(fetch).mockImplementation((input) => {
      if (String(input).includes("/discover")) return Promise.resolve(jsonResponse({ metrics: [queue] }));
      if (String(input).includes("/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return Promise.resolve(jsonResponse({ error: "query exceeds 100000 matching rows" }, 422));
    });
    const selected = {
      ...baseLocation,
      metric: queue.name,
      kind: queue.kind,
      type: queue.type,
      unit: queue.unit,
      monotonic: "false" as const,
      operation: "gauge_level" as const,
    };
    const view = render(<Metrics location={selected} tagQuery="" onLocationChange={vi.fn()} onConnect={vi.fn()} />);
    expect(await screen.findByRole("heading", { name: "Query is too broad" })).toBeTruthy();

    vi.mocked(fetch).mockImplementation((input) => {
      if (String(input).includes("/discover")) return Promise.resolve(jsonResponse({ metrics: [queue] }));
      if (String(input).includes("/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return Promise.resolve(jsonResponse({ error: "backend unavailable" }, 503));
    });
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "Metric series could not be loaded" })).toBeTruthy();

    vi.mocked(fetch).mockImplementation((input) => {
      if (String(input).includes("/discover")) return Promise.resolve(jsonResponse({ error: "backend unavailable" }, 503));
      if (String(input).includes("/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return Promise.resolve(jsonResponse({ timestamps: [], series: [], truncated: false }));
    });
    view.rerender(<Metrics location={baseLocation} tagQuery="" onLocationChange={vi.fn()} onConnect={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByRole("heading", { name: "Metrics could not be loaded" })).toBeTruthy();
  });

  it("uses theme-safe responsive layout and exposes gap and zero point values accessibly", async () => {
    render(<Harness initial={{
      ...baseLocation,
      metric: requests.name,
      kind: requests.kind,
      type: requests.type,
      unit: requests.unit,
      temporality: requests.temporality ?? "",
      monotonic: "true",
      operation: "throughput",
      service: "api",
    }} />);
    expect(await screen.findByTestId("metric-chart")).toBeTruthy();
    const chart = screen.getByTestId("metric-chart");
    expect(chart.getAttribute("data-unit")).toBe("request/s");
    expect(chart.textContent).toContain("1 gaps");
    const layout = screen.getByRole("heading", { name: "Metrics Explorer" }).closest("section");
    expect(layout?.className).toContain("min-w-0");
    expect(layout?.innerHTML).toContain("border-dp-subtle");
    expect(layout?.innerHTML).toContain("text-dp-secondary");

    await userEvent.click(screen.getByText("Accessible point values"));
    const table = screen.getByRole("table");
    expect(within(table).getByText("No point")).toBeTruthy();
    expect(within(table).getByText("api (request/s)")).toBeTruthy();
  });

  it("shows human-readable relative last-seen times with exact UTC timestamps in tooltips", async () => {
    const fourHoursAgo: MetricMetadata = {
      ...latency,
      name: "worker.jobs.duration",
      last_seen: "2026-12-11T08:00:00.000Z",
    };
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/metrics/discover")) {
        return Promise.resolve(jsonResponse({ metrics: [queue, fourHoursAgo] }));
      }
      if (url.includes("/api/v1/services")) return Promise.resolve(jsonResponse(serviceResponse()));
      return Promise.resolve(jsonResponse({ timestamps: [], series: [], truncated: false, notices: [] }));
    });

    const spy = vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-12-11T12:00:00.000Z"));
    try {
      const user = userEvent.setup();
      render(<Harness />);

      const queueButton = await screen.findByRole("button", { name: /queue\.depth/ });
      expect(queueButton.textContent).toContain("Last seen 1min ago · 1 service");
      const queueTime = within(queueButton).getByText("1min ago");
      expect(queueTime.tagName).toBe("TIME");
      expect(queueTime.getAttribute("dateTime")).toBe("2026-12-11T11:59:00.000Z");
      expect(queueTime.getAttribute("title")).toBe("2026-12-11T11:59:00Z");

      const fourHourButton = screen.getByRole("button", { name: /worker\.jobs\.duration/ });
      expect(fourHourButton.textContent).toContain("4hrs ago");

      await user.click(queueButton);
      const configHeading = await screen.findByRole("heading", { name: "queue.depth" });
      const configHeader = configHeading.closest("div")?.parentElement as HTMLElement;
      expect(configHeader.textContent).toContain("Last seen 1min ago");
      const configTime = within(configHeader).getByText("1min ago");
      expect(configTime.getAttribute("dateTime")).toBe("2026-12-11T11:59:00.000Z");
      expect(configTime.getAttribute("title")).toBe("2026-12-11T11:59:00Z");
    } finally {
      spy.mockRestore();
    }
  });
});
