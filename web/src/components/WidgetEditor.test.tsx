import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { WidgetEditor } from "./WidgetEditor";
import { buildWidgetInput, mergeTags, type WidgetForm } from "../lib/dashboards";

const commonProps = {
  axes: { lang: ["go", "rust"], project: ["onepixel"] },
  dashboardTags: {},
  headerTags: {},
  range: "1h" as const,
  onSave: vi.fn(),
  onCancel: vi.fn(),
  onServices: vi.fn(),
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((url: string) =>
      Promise.resolve(
        new Response(
          JSON.stringify(
            url.includes("/attributes") ? { attributes: ["http.route"] } : { names: ["http.duration"] },
          ),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      ),
    ),
  );
});

describe("WidgetEditor", () => {
  it("reports the required title and signal name", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.click(screen.getByRole("button", { name: "Save widget" }));

    expect(screen.getByText("Title is required.")).toBeTruthy();
    expect(screen.getByText("Choose a telemetry name.")).toBeTruthy();
    expect(commonProps.onSave).not.toHaveBeenCalled();
  });

  it("rejects incomplete attribute filters", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.type(screen.getByLabelText("Title"), "Requests");
    await screen.findByRole("option", { name: "http.duration" });
    await user.selectOptions(screen.getByLabelText("Name"), "http.duration");
    await user.type(screen.getByLabelText("Filter 1 key"), "http.route");
    await user.click(screen.getByRole("button", { name: "Save widget" }));

    expect(screen.getByText("Each attribute filter needs both a key and value.")).toBeTruthy();
  });

  it("switches to Query mode, parses tag filters and split by tag, and saves", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.type(screen.getByLabelText("Title"), "API requests");
    await user.click(screen.getByRole("tab", { name: /Query/ }));

    const queryBox = screen.getByLabelText("Widget query");
    await user.click(queryBox);
    await user.paste('http.requests{tag:env=prod, http.route="/api"} | sum by tag:lang');
    await user.click(screen.getByRole("button", { name: "Save widget" }));

    expect(commonProps.onSave).toHaveBeenCalledWith({
      title: "API requests",
      kind: "line",
      width: "third",
      query: {
        signal: "metrics",
        name: "http.requests",
        filters: [{ key: "http.route", eq: "/api" }],
        agg: "sum",
        field: "value",
        group_by: "tag:lang",
        tags: { env: "prod" },
        range: "1h",
        shape: "timeseries",
      },
    });
  });

  it("supports structured metric query words and Builder <-> Query round-trip", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.type(screen.getByLabelText("Title"), "Throughput");
    await user.click(screen.getByRole("tab", { name: /Query/ }));

    const queryBox = screen.getByLabelText("Widget query");
    await user.click(queryBox);
    await user.paste(
      'http.requests{type=cumulative_counter, unit="request", tag:env=prod} | throughput by tag:lang',
    );

    // Round-trip to Builder and back to Query
    await user.click(screen.getByRole("tab", { name: /Builder/ }));
    expect((screen.getByLabelText("Name") as HTMLSelectElement).value).toBe("http.requests");
    expect((screen.getByLabelText("Group by") as HTMLSelectElement).value).toBe("tag:lang");
    expect((screen.getByLabelText("Metric type") as HTMLSelectElement).value).toBe("cumulative_counter");
    expect((screen.getByLabelText("Unit") as HTMLInputElement).value).toBe("request");

    await user.click(screen.getByRole("tab", { name: /Query/ }));
    expect((screen.getByLabelText("Widget query") as HTMLTextAreaElement).value).toBe(
      "http.requests{tag:env=prod, type=cumulative_counter, unit=request} | throughput by tag:lang",
    );

    await user.click(screen.getByRole("button", { name: "Save widget" }));
    expect(commonProps.onSave).toHaveBeenCalledWith({
      title: "Throughput",
      kind: "line",
      width: "third",
      query: {
        signal: "metrics",
        name: "http.requests",
        filters: [],
        operation: "throughput",
        metric_type: "cumulative_counter",
        unit: "request",
        group_by: "tag:lang",
        tags: { env: "prod" },
        range: "1h",
        shape: "timeseries",
      },
    });
  });

  it("saves histogram structured operations and reports syntax errors", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.type(screen.getByLabelText("Title"), "Latency p95");
    await user.click(screen.getByRole("tab", { name: /Query/ }));

    const queryBox = screen.getByLabelText("Widget query");
    await user.click(queryBox);
    await user.paste("http.duration{tag:env=prod");
    await user.click(screen.getByRole("button", { name: "Save widget" }));
    expect(commonProps.onSave).not.toHaveBeenCalled();
    expect(screen.getAllByText(/Unterminated/i).length).toBeGreaterThan(0);

    await user.clear(queryBox);
    await user.paste(
      'http.duration{type=histogram, temporality=DELTA, unit="ms"} | histogram_p95 by service',
    );
    await user.click(screen.getByRole("button", { name: "Save widget" }));

    expect(commonProps.onSave).toHaveBeenCalledWith({
      title: "Latency p95",
      kind: "line",
      width: "third",
      query: {
        signal: "metrics",
        name: "http.duration",
        filters: [],
        operation: "histogram_p95",
        metric_type: "histogram",
        aggregation_temporality: "DELTA",
        unit: "ms",
        group_by: "service_name",
        range: "1h",
        shape: "timeseries",
      },
    });
  });

  it("inserts structured qualifiers from autocomplete using discovered metrics", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("/metrics/discover")) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                metrics: [
                  {
                    kind: "cumulative_counter",
                    type: "sum",
                    name: "http.requests",
                    unit: "request",
                    temporality: "CUMULATIVE",
                    monotonic: true,
                    services: ["api"],
                    last_seen: "2026-12-18T00:00:00Z",
                    dimension_keys: ["http.method"],
                    dimension_values: { "http.method": ["GET"] },
                    valid_operations: ["cumulative_increase", "throughput"],
                  },
                ],
              }),
              { status: 200, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify(
              url.includes("/attributes") ? { attributes: ["http.route"] } : { names: ["http.requests"] },
            ),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
        );
      }),
    );

    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.click(screen.getByRole("tab", { name: /Query/ }));
    const queryBox = screen.getByLabelText("Widget query");
    await user.click(queryBox);
    await user.paste("http.requests | thr");

    const option = await screen.findByRole("option", { name: /throughput/ });
    await user.click(option);
    expect((queryBox as HTMLTextAreaElement).value).toBe(
      "http.requests{type=cumulative_counter, temporality=CUMULATIVE, unit=request} | throughput",
    );
  });

  it("rejects by-grouping in Query mode on stat widgets", async () => {
    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.type(screen.getByLabelText("Title"), "Total requests");
    await user.selectOptions(screen.getByLabelText("Kind"), "stat");
    await user.click(screen.getByRole("tab", { name: /Query/ }));

    const queryBox = screen.getByLabelText("Widget query");
    await user.click(queryBox);
    await user.paste("http.requests | sum by tag:lang");
    await user.click(screen.getByRole("button", { name: "Save widget" }));

    expect(screen.getByText("Stat widgets cannot use group by.")).toBeTruthy();
    expect(commonProps.onSave).not.toHaveBeenCalled();
  });

  it("autocompletes metrics when typing metric + partial or multi-word search and falls back on 422", async () => {
    let discoverCalls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("/metrics/discover")) {
          discoverCalls += 1;
          if (discoverCalls === 1) {
            return Promise.resolve(
              new Response(JSON.stringify({ error: "query exceeds 100000 matching rows" }), {
                status: 422,
                headers: { "Content-Type": "application/json" },
              }),
            );
          }
          return Promise.resolve(
            new Response(
              JSON.stringify({
                metrics: [
                  {
                    kind: "cumulative_counter",
                    type: "sum",
                    name: "http.requests",
                    unit: "request",
                    temporality: "CUMULATIVE",
                    monotonic: true,
                    services: ["api"],
                    last_seen: "2026-12-18T00:00:00Z",
                    dimension_keys: ["http.method"],
                    dimension_values: { "http.method": ["GET"] },
                    valid_operations: ["cumulative_increase", "throughput"],
                  },
                  {
                    kind: "histogram",
                    type: "histogram",
                    name: "http.server.duration",
                    unit: "ms",
                    temporality: "DELTA",
                    services: ["api"],
                    last_seen: "2026-12-18T00:00:00Z",
                    dimension_keys: ["http.route"],
                    dimension_values: { "http.route": ["/orders"] },
                    valid_operations: ["histogram_p95"],
                  },
                ],
              }),
              { status: 200, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        return Promise.resolve(
          new Response(JSON.stringify({ names: [] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }),
    );

    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} range="7d" />);

    await user.click(screen.getByRole("tab", { name: /Query/ }));
    const queryBox = screen.getByLabelText("Widget query") as HTMLTextAreaElement;
    await user.type(queryBox, "metric ");

    expect(await screen.findByRole("option", { name: /http\.requests/ })).toBeTruthy();
    expect(screen.getByRole("option", { name: /http\.server\.duration/ })).toBeTruthy();

    await user.type(queryBox, "http dur");
    expect(screen.queryByRole("option", { name: /http\.requests/ })).toBeNull();
    expect(screen.getByRole("option", { name: /http\.server\.duration/ })).toBeTruthy();

    await user.keyboard("{Enter}");
    expect(queryBox.value).toBe("metric http.server.duration");
    expect(discoverCalls).toBeGreaterThanOrEqual(2);
  });

  it("switches discovery to spans when typing spans prefix in Query mode", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("/query/names") && url.includes("signal=spans")) {
          return Promise.resolve(
            new Response(JSON.stringify({ names: ["POST /checkout", "GET /health"] }), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            }),
          );
        }
        return Promise.resolve(
          new Response(JSON.stringify({ metrics: [], names: ["http.requests"] }), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }),
    );

    const user = userEvent.setup();
    render(<WidgetEditor {...commonProps} />);

    await user.click(screen.getByRole("tab", { name: /Query/ }));
    const queryBox = screen.getByLabelText("Widget query") as HTMLTextAreaElement;
    await user.type(queryBox, "spans check");

    const option = await screen.findByRole("option", { name: /POST \/checkout/ });
    await user.click(option);
    expect(queryBox.value).toBe('spans "POST /checkout"');
  });
});

describe("buildWidgetInput", () => {
  it("builds the widget shape and filters using the selected range", () => {
    const form: WidgetForm = {
      title: "  p95 latency  ",
      kind: "table",
      width: "half",
      signal: "spans",
      name: "http.server.request",
      agg: "p95",
      groupBy: "tag:lang",
      filters: [
        { key: "http.route", eq: "/api" },
        { key: "", eq: "" },
      ],
      tags: { project: "onepixel" },
    };

    expect(buildWidgetInput(form, "7d")).toEqual({
      title: "p95 latency",
      kind: "table",
      width: "half",
      query: {
        signal: "spans",
        name: "http.server.request",
        filters: [{ key: "http.route", eq: "/api" }],
        agg: "p95",
        field: "duration_ms",
        group_by: "tag:lang",
        tags: { project: "onepixel" },
        range: "7d",
        shape: "top",
      },
    });
  });

  it("lets widget tags override dashboard and header filters", () => {
    expect(
      mergeTags(
        { project: "default", role: "api" },
        { project: "header", lang: "go" },
        { project: "widget" },
      ),
    ).toEqual({ project: "widget", role: "api", lang: "go" });
  });
});
