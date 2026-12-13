import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_TRACE_LOCATION,
  buildTraceSearchURL,
  normalizeTraceID,
  readTraceLocation,
  writeTraceLocation,
  type TraceDetailResponse,
  type TraceSpan,
  type TraceSummary,
} from "../lib/traces";
import { buildTraceWaterfall } from "../lib/traceWaterfall";
import { Traces } from "./Traces";

const trace: TraceSummary = {
  trace_id: "0123456789abcdef0123456789abcdef",
  root_span_id: "0011223344556677",
  root_service: "checkout",
  root_operation: "POST /checkout",
  root_condition: "single",
  start_time: "2026-12-11T11:59:00Z",
  end_time: "2026-12-11T11:59:00.120Z",
  elapsed_ms: 120,
  span_count: 4,
  service_count: 2,
  error_count: 1,
};

const props = {
  location: { ...DEFAULT_TRACE_LOCATION },
  tagQuery: "",
  onLocationChange: vi.fn(),
  onClearFilters: vi.fn(),
  onConnect: vi.fn(),
  onOpenLogs: vi.fn(),
};

const at = (offset: number) => new Date(Date.parse(trace.start_time) + offset).toISOString();

function span(overrides: Partial<TraceSpan> & Pick<TraceSpan, "span_id" | "name">): TraceSpan {
  return {
    trace_id: trace.trace_id,
    span_id: overrides.span_id,
    parent_span_id: overrides.parent_span_id,
    service_name: overrides.service_name ?? "checkout",
    name: overrides.name,
    start_time: overrides.start_time ?? at(0),
    end_time: overrides.end_time ?? at(overrides.duration_ms ?? 10),
    duration_ms: overrides.duration_ms ?? 10,
    status_code: overrides.status_code,
    status_message: overrides.status_message,
    attributes: overrides.attributes,
    events: overrides.events,
    links: overrides.links,
    kind: overrides.kind,
    scope_name: overrides.scope_name,
    scope_version: overrides.scope_version,
    trace_state: overrides.trace_state,
  };
}

const rootSpan = span({
  span_id: trace.root_span_id,
  name: "POST /checkout",
  duration_ms: 120,
  end_time: at(120),
});
const childAtTen = span({
  span_id: "0011223344556678",
  parent_span_id: trace.root_span_id,
  name: "load cart",
  service_name: "cart",
  start_time: at(10),
  duration_ms: 20,
  end_time: at(30),
});
const childAtForty = span({
  span_id: "0011223344556679",
  parent_span_id: trace.root_span_id,
  name: "charge card",
  service_name: "payments",
  start_time: at(40),
  duration_ms: 35,
  end_time: at(75),
  status_code: "ERROR",
  status_message: "card_declined",
  kind: "CLIENT",
  scope_name: "payment-sdk",
  scope_version: "2.4.1",
  attributes: { "http.request.method": "POST", "payment.provider": "stripe" },
  events: [
    {
      timestamp: at(72),
      name: "exception",
      attributes: { "exception.type": "CardDeclined", "exception.message": "card declined" },
    },
  ],
  links: [
    {
      trace_id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      span_id: "bbbbbbbbbbbbbbbb",
      attributes: { relationship: "retry" },
    },
  ],
});

function detailResponse(spans = [rootSpan, childAtTen, childAtForty], truncated = false): TraceDetailResponse {
  return {
    trace_id: trace.trace_id,
    summary: { ...trace, span_count: spans.length, error_count: 1 },
    spans,
    count: spans.length,
    truncated,
  };
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ traces: [] })));
});

describe("trace query helpers", () => {
  it("preserves repeated tags, all filters, limit, and opaque cursors", () => {
    const url = new URL(
      buildTraceSearchURL(
        {
          ...DEFAULT_TRACE_LOCATION,
          range: "6h",
          service: "payments",
          operation: "charge",
          error: "true",
          minElapsedMs: "50",
          maxElapsedMs: "1500",
          cursor: "opaque/+ cursor",
        },
        "tag=environment:prod&tag=region:eu",
        Date.parse("2026-12-11T12:00:00Z"),
      ),
      "http://duckparq.test",
    );

    expect(url.searchParams.getAll("tag")).toEqual(["environment:prod", "region:eu"]);
    expect(url.searchParams.get("start")).toBe("2026-12-11T06:00:00.000Z");
    expect(url.searchParams.get("service")).toBe("payments");
    expect(url.searchParams.get("operation")).toBe("charge");
    expect(url.searchParams.get("error")).toBe("true");
    expect(url.searchParams.get("min_elapsed_ms")).toBe("50");
    expect(url.searchParams.get("max_elapsed_ms")).toBe("1500");
    expect(url.searchParams.get("cursor")).toBe("opaque/+ cursor");
    expect(url.searchParams.get("limit")).toBe("100");
  });

  it("round-trips URL state and validates trace IDs", () => {
    const params = new URLSearchParams("tag=environment:prod");
    writeTraceLocation(params, {
      ...DEFAULT_TRACE_LOCATION,
      range: "1h",
      service: "checkout",
      error: "false",
      cursor: "opaque",
      traceID: trace.trace_id,
    });

    expect(params.getAll("tag")).toEqual(["environment:prod"]);
    expect(readTraceLocation(params.toString())).toEqual({
      ...DEFAULT_TRACE_LOCATION,
      range: "1h",
      service: "checkout",
      error: "false",
      cursor: "opaque",
      traceID: trace.trace_id,
    });
    expect(normalizeTraceID(" ABCDEF0123456789ABCDEF0123456789 ")).toBe(
      "abcdef0123456789abcdef0123456789",
    );
    expect(normalizeTraceID("00000000000000000000000000000000")).toBeNull();
  });
});

describe("Traces", () => {
  it("passes repeated tag filters and paginates with the server cursor", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse({ traces: [trace], next_cursor: "cursor:do/not+change==" }),
      ),
    );
    const onLocationChange = vi.fn();
    const user = userEvent.setup();
    render(
      <Traces
        {...props}
        tagQuery="tag=project:one&tag=environment:prod"
        onLocationChange={onLocationChange}
      />,
    );

    expect(screen.getByRole("status", { name: "" }).textContent).toContain("Loading traces");
    await screen.findByText("checkout");
    const request = new URL(vi.mocked(fetch).mock.calls[0][0] as string, "http://duckparq.test");
    expect(request.searchParams.getAll("tag")).toEqual(["project:one", "environment:prod"]);

    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(onLocationChange).toHaveBeenCalledWith(
      expect.objectContaining({ cursor: "cursor:do/not+change==", traceID: "" }),
    );
  });

  it("distinguishes no traces from no filter matches and offers actions", async () => {
    const onClearFilters = vi.fn();
    const onConnect = vi.fn();
    const view = render(
      <Traces {...props} onClearFilters={onClearFilters} onConnect={onConnect} />,
    );
    await screen.findByRole("heading", { name: "No traces yet" });
    await userEvent.click(screen.getByRole("button", { name: "Connect a source" }));
    expect(onConnect).toHaveBeenCalledOnce();

    vi.mocked(fetch).mockResolvedValue(jsonResponse({ traces: [] }));
    view.rerender(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, service: "missing" }}
        onClearFilters={onClearFilters}
        onConnect={onConnect}
      />,
    );
    await screen.findByRole("heading", { name: "No traces match these filters" });
    await userEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(onClearFilters).toHaveBeenCalledOnce();
  });

  it("renders fetch failures with a retry action", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn()
        .mockResolvedValueOnce(jsonResponse({ error: "backend unavailable" }, 503))
        .mockResolvedValueOnce(jsonResponse({ traces: [trace] })),
    );
    render(<Traces {...props} />);

    await screen.findByRole("heading", { name: "Traces could not be loaded" });
    expect(screen.getByText("backend unavailable")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("checkout")).toBeTruthy();
  });

  it("canonicalizes a pasted trace ID and rejects malformed input", async () => {
    const onLocationChange = vi.fn();
    const user = userEvent.setup();
    render(<Traces {...props} onLocationChange={onLocationChange} />);
    const input = screen.getByLabelText("Open an exact trace ID");

    await user.type(input, "bad");
    await user.click(screen.getByRole("button", { name: "Open trace" }));
    expect(screen.getByRole("alert").textContent).toContain("32-character hexadecimal");

    await user.clear(input);
    await user.type(input, "  ABCDEF0123456789ABCDEF0123456789  ");
    await user.click(screen.getByRole("button", { name: "Open trace" }));
    expect(onLocationChange).toHaveBeenCalledWith(
      expect.objectContaining({ traceID: "abcdef0123456789abcdef0123456789" }),
    );
  });

  it("opens and copies row trace IDs as independent actions", async () => {
    const secondTrace = {
      ...trace,
      trace_id: "abcdef0123456789abcdef0123456789",
      root_span_id: "",
      root_condition: "missing" as const,
      root_operation: "GET /cart",
    };
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [trace, secondTrace] })
            : jsonResponse({
                ...detailResponse(),
                trace_id: secondTrace.trace_id,
                summary: secondTrace,
                spans: detailResponse().spans.map((item) => ({
                  ...item,
                  trace_id: secondTrace.trace_id,
                })),
              }),
        ),
      ),
    );
    const scrollIntoView = vi.fn();
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
      configurable: true,
      value: scrollIntoView,
    });
    const onLocationChange = vi.fn();
    const location = {
      ...DEFAULT_TRACE_LOCATION,
      range: "6h" as const,
      service: "checkout",
      cursor: "opaque/+ cursor",
      spanID: "stale-span",
    };
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    const view = render(
      <Traces
        {...props}
        location={location}
        tagQuery="tag=environment:prod&tag=region:eu"
        onLocationChange={onLocationChange}
      />,
    );

    const openSecond = await screen.findByRole("button", {
      name: `Open trace ${secondTrace.trace_id}`,
    });
    openSecond.focus();
    await user.keyboard("{Enter}");
    expect(onLocationChange).toHaveBeenCalledOnce();
    expect(onLocationChange).toHaveBeenLastCalledWith({
      ...location,
      traceID: secondTrace.trace_id,
      spanID: "",
    });
    expect(writeText).not.toHaveBeenCalled();

    const selected = onLocationChange.mock.calls[0][0];
    view.rerender(
      <Traces
        {...props}
        location={selected}
        tagQuery="tag=environment:prod&tag=region:eu"
        onLocationChange={onLocationChange}
      />,
    );
    const selectedHeading = await screen.findByRole("heading", {
      name: secondTrace.trace_id,
    });
    expect(document.activeElement).toBe(selectedHeading);
    expect(scrollIntoView).toHaveBeenCalledOnce();
    expect(screen.getByRole("row", { selected: true })).toBeTruthy();

    const detailURL = vi.mocked(fetch).mock.calls
      .map(([url]) => String(url))
      .find((url) => url.includes(`/api/v1/traces/${secondTrace.trace_id}?`));
    expect(new URL(detailURL ?? "", "http://duckparq.test").searchParams.get("start")).toBe(
      secondTrace.start_time,
    );
    const detailRequests = vi.mocked(fetch).mock.calls.filter(([url]) =>
      String(url).includes(secondTrace.trace_id),
    ).length;
    const copyFirst = screen.getByRole("button", {
      name: `Copy trace ID ${trace.trace_id}`,
    });
    copyFirst.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(trace.trace_id));
    expect(onLocationChange).toHaveBeenCalledOnce();
    expect(
      vi.mocked(fetch).mock.calls.filter(([url]) =>
        String(url).includes(secondTrace.trace_id),
      ),
    ).toHaveLength(detailRequests);
    expect(screen.getByRole("heading", { name: secondTrace.trace_id })).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Back to list" }));
    expect(onLocationChange).toHaveBeenLastCalledWith({
      ...location,
      traceID: "",
      spanID: "",
    });
  });

  it("renders a selected trace waterfall and its selected exception inspector", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [trace] })
            : jsonResponse(detailResponse()),
        ),
      ),
    );
    render(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, traceID: trace.trace_id }}
      />,
    );

    expect(
      await screen.findByRole("heading", { name: trace.trace_id }),
    ).toBeTruthy();
    const rows = within(
      await screen.findByRole("listbox", { name: /Trace spans/ }),
    ).getAllByRole("option");
    expect(rows.map((row) => row.getAttribute("aria-label"))).toEqual([
      expect.stringContaining("POST /checkout"),
      expect.stringContaining("load cart"),
      expect.stringContaining("charge card"),
    ]);
    const root = rows[0];
    root.focus();
    await userEvent.keyboard("{ArrowDown}{ArrowDown}");
    expect(await screen.findByRole("complementary", { name: "Span inspector: charge card" })).toBeTruthy();
    expect(screen.getByText("card_declined")).toBeTruthy();
    expect(screen.getByText("CardDeclined")).toBeTruthy();
    expect(screen.getByText("2026-12-11T11:59:00.072Z")).toBeTruthy();
    expect(screen.getByText("payment-sdk @ 2.4.1")).toBeTruthy();
    expect(screen.getByText("relationship")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Back to list" })).toBeTruthy();
    const detailCall = vi.mocked(fetch).mock.calls.find(([url]) => String(url).includes(trace.trace_id));
    expect(detailCall?.[1]).toEqual(expect.objectContaining({ credentials: "same-origin" }));
  });

  it("shows a capped trace response explicitly", async () => {
    const capped = detailResponse([rootSpan], true);
    capped.summary.span_count = 125;
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [] })
            : jsonResponse(capped),
        ),
      ),
    );
    render(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, traceID: trace.trace_id }}
      />,
    );

    expect(await screen.findByText(/Partial trace: showing 1 of 125 retained spans/)).toBeTruthy();
  });

  it("restores a selected span and opens its cross-service logs", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [trace] })
            : jsonResponse(detailResponse()),
        ),
      ),
    );
    const onOpenLogs = vi.fn();
    render(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, traceID: trace.trace_id, spanID: childAtForty.span_id }}
        onOpenLogs={onOpenLogs}
      />,
    );
    expect(await screen.findByRole("complementary", { name: "Span inspector: charge card" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "View span logs" }));
    expect(onOpenLogs).toHaveBeenCalledWith(trace.trace_id, childAtForty.span_id);
  });

  it("distinguishes an unknown trace from a listed trace that expired", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [] })
            : jsonResponse({ error: "trace not found" }, 404),
        ),
      ),
    );
    const view = render(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, traceID: trace.trace_id }}
      />,
    );
    expect(await screen.findByRole("heading", { name: "Unknown trace" })).toBeTruthy();

    vi.mocked(fetch).mockImplementation((input) =>
      Promise.resolve(
        String(input).includes("/search?")
          ? jsonResponse({ traces: [trace] })
          : jsonResponse({ error: "trace not found" }, 404),
      ),
    );
    view.rerender(
      <Traces
        {...props}
        location={{ ...DEFAULT_TRACE_LOCATION, traceID: trace.trace_id, range: "1h" }}
      />,
    );
    expect(await screen.findByRole("heading", { name: "Trace expired" })).toBeTruthy();
  });

  it("ignores stale search responses after filters change", async () => {
    let resolveFirst!: (value: Response) => void;
    let resolveSecond!: (value: Response) => void;
    const first = new Promise<Response>((resolve) => {
      resolveFirst = resolve;
    });
    const second = new Promise<Response>((resolve) => {
      resolveSecond = resolve;
    });
    vi.stubGlobal("fetch", vi.fn().mockReturnValueOnce(first).mockReturnValueOnce(second));
    const view = render(<Traces {...props} />);

    view.rerender(
      <Traces {...props} location={{ ...DEFAULT_TRACE_LOCATION, service: "payments" }} />,
    );

    await act(async () => resolveSecond(jsonResponse({ traces: [trace] })));
    expect(await screen.findByText("checkout")).toBeTruthy();

    await act(async () =>
      resolveFirst(
        jsonResponse({
          traces: [{ ...trace, trace_id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", root_service: "stale" }],
        }),
      ),
    );
    await waitFor(() => expect(screen.queryByText("stale")).toBeNull());
    expect(screen.getByText("checkout")).toBeTruthy();
  });
});

describe("trace waterfall hierarchy", () => {
  it("orders child-before-parent input on one elapsed axis and keeps overlapping siblings", () => {
    const model = buildTraceWaterfall([childAtForty, childAtTen, rootSpan]);

    expect(model.rows.map((row) => row.span.name)).toEqual([
      "POST /checkout",
      "load cart",
      "charge card",
    ]);
    expect(model.rows.map((row) => row.depth)).toEqual([0, 1, 1]);
    expect(model.rows[1].offsetMs).toBe(10);
    expect(model.rows[2].offsetMs).toBe(40);
    expect(model.spanMs).toBe(120);
  });

  it("recovers missing roots, cycles, duplicate IDs, and zero-duration spans deterministically", () => {
    const orphan = span({
      span_id: "orphan",
      parent_span_id: "absent",
      name: "orphan",
      duration_ms: 0,
      start_time: at(5),
      end_time: at(5),
    });
    const a = span({ span_id: "cycle-a", parent_span_id: "cycle-b", name: "cycle a", start_time: at(2) });
    const b = span({ span_id: "cycle-b", parent_span_id: "cycle-a", name: "cycle b", start_time: at(1) });
    const duplicateOne = span({ span_id: "same", name: "duplicate one", start_time: at(3) });
    const duplicateTwo = span({ span_id: "same", name: "duplicate two", start_time: at(4) });

    const missing = buildTraceWaterfall([orphan]);
    expect(missing.rows[0].depth).toBe(0);
    expect(missing.rows[0].issues).toContain("missing parent absent");
    expect(missing.rows[0].widthPercent).toBe(0);

    const cyclic = buildTraceWaterfall([a, b]);
    expect(cyclic.rows).toHaveLength(2);
    expect(cyclic.issues).toContain("cycle");
    expect(cyclic.rows.map((row) => row.depth)).toEqual([0, 1]);
    expect(cyclic.rows.map((row) => row.span.name)).toEqual(["cycle b", "cycle a"]);

    const duplicated = buildTraceWaterfall([duplicateOne, duplicateTwo]);
    expect(duplicated.issues).toContain("duplicate span IDs");
    expect(duplicated.roots).toBe(2);
    expect(duplicated.rows.map((row) => row.span.name)).toEqual(["duplicate one", "duplicate two"]);
  });
});
