import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_TRACE_LOCATION,
  buildTraceSearchURL,
  normalizeTraceID,
  readTraceLocation,
  writeTraceLocation,
  type TraceSummary,
} from "../lib/traces";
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
};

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
    const params = new URLSearchParams("view=traces&tag=environment:prod");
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

  it("loads a selected trace URL without waiting for the waterfall layer", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) =>
        Promise.resolve(
          url.includes("/search?")
            ? jsonResponse({ traces: [trace] })
            : jsonResponse({
                trace_id: trace.trace_id,
                summary: trace,
                spans: [],
                count: 4,
                truncated: false,
              }),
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
    expect(await screen.findByText("Trace selected and addressable.", { exact: false })).toBeTruthy();
    const detailCall = vi.mocked(fetch).mock.calls.find(([url]) => String(url).includes(trace.trace_id));
    expect(detailCall?.[1]).toEqual(expect.objectContaining({ credentials: "same-origin" }));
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
