import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_LOG_LOCATION,
  buildLogSearchURL,
  readLogLocation,
  writeLogLocation,
  type LogRecord,
} from "../lib/logs";
import { Logs } from "./Logs";

const traceID = "0123456789abcdef0123456789abcdef";
const spanID = "0123456789abcdef";
const log: LogRecord = {
  id: "0002",
  timestamp: "2026-12-11T12:00:00.123Z",
  observed_timestamp: "2026-12-11T12:00:00.128Z",
  service_name: "checkout",
  severity: "ERROR",
  severity_number: 17,
  body: '{"error":"payment failed","stack":"one\\ntwo"}',
  trace_id: traceID,
  span_id: spanID,
  event_name: "exception",
  scope_name: "otel-node",
  scope_version: "1.2.3",
  attributes: { "http.route": "/checkout", "tenant.id": "acme" },
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const props = {
  location: { ...DEFAULT_LOG_LOCATION },
  tagQuery: "",
  onLocationChange: vi.fn(),
  onClearFilters: vi.fn(),
  onOpenTrace: vi.fn(),
  onConnect: vi.fn(),
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(jsonResponse({
      logs: [],
      count: 0,
      start: "2026-12-10T12:00:00Z",
      end: "2026-12-11T12:00:00Z",
    })),
  );
});

describe("log query helpers", () => {
  it("preserves repeated tags, fixed windows, and all filters", () => {
    const url = new URL(buildLogSearchURL({
      ...DEFAULT_LOG_LOCATION,
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
      service: "checkout",
      severity: "ERROR",
      q: "100%",
      eventName: "exception",
      attributeKey: "http.route",
      attributeValue: "/checkout",
      traceID,
      spanID,
      cursor: "opaque/+",
    }, "tag=environment:prod&tag=region:eu"), "http://duckparq.test");

    expect(url.searchParams.getAll("tag")).toEqual(["environment:prod", "region:eu"]);
    expect(url.searchParams.get("q")).toBe("100%");
    expect(url.searchParams.get("trace_id")).toBe(traceID);
    expect(url.searchParams.get("span_id")).toBe(spanID);
    expect(url.searchParams.get("attribute_key")).toBe("http.route");
    expect(url.searchParams.get("cursor")).toBe("opaque/+");
  });

  it("round-trips a fixed shared URL without losing tags", () => {
    const params = new URLSearchParams("tag=environment:prod");
    const location = {
      ...DEFAULT_LOG_LOCATION,
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
      q: "failed",
      severity: "ERROR",
      cursor: "cursor",
    };
    writeLogLocation(params, location);
    expect(params.getAll("tag")).toEqual(["environment:prod"]);
    expect(readLogLocation(params.toString())).toEqual(location);
  });
});

describe("Logs", () => {
  it("paginates with the effective fixed window and preserves tied events", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({
      logs: [log, { ...log, id: "0001" }],
      count: 2,
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
      next_cursor: "opaque-page-two",
    })));
    const onLocationChange = vi.fn();
    render(<Logs {...props} onLocationChange={onLocationChange} />);

    await screen.findAllByText("checkout");
    await userEvent.click(screen.getByRole("button", { name: "Older events" }));
    expect(onLocationChange).toHaveBeenCalledWith(expect.objectContaining({
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
      cursor: "opaque-page-two",
    }));
  });

  it("opens full structured bodies from the keyboard and links to a matching span", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({
      logs: [log],
      count: 1,
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
    })));
    const onOpenTrace = vi.fn();
    render(<Logs {...props} onOpenTrace={onOpenTrace} />);

    const row = await screen.findByRole("row", { name: /Open log 0002/ });
    row.focus();
    await userEvent.keyboard("{Enter}");
    expect(await screen.findByRole("region", { name: "Log inspector" })).toBeTruthy();
    expect(screen.getByText(/"error": "payment failed"/)).toBeTruthy();
    expect(screen.getByText("otel-node @ 1.2.3")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Open matching trace" }));
    expect(onOpenTrace).toHaveBeenCalledWith(traceID, spanID);
  });

  it("submits combined filters, follows, and recovers from a refresh failure", async () => {
    const search = vi.fn()
      .mockResolvedValueOnce(jsonResponse({ logs: [log], count: 1, start: "", end: "" }))
      .mockResolvedValueOnce(jsonResponse({ error: "temporary outage" }, 503))
      .mockResolvedValueOnce(jsonResponse({ logs: [log], count: 1, start: "", end: "" }));
    vi.stubGlobal("fetch", search);
    const onLocationChange = vi.fn();
    render(
      <Logs
        {...props}
        location={{
          ...DEFAULT_LOG_LOCATION,
          start: "2026-12-11T10:00:00Z",
          end: "2026-12-11T12:00:00Z",
        }}
        onLocationChange={onLocationChange}
      />,
    );
    await screen.findByText("checkout");

    await userEvent.type(screen.getByLabelText("Message contains"), "failed");
    await userEvent.selectOptions(screen.getByLabelText("Severity"), "ERROR");
    await userEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(onLocationChange).toHaveBeenCalledWith(expect.objectContaining({
      q: "failed",
      severity: "ERROR",
      cursor: "",
      start: "2026-12-11T10:00:00Z",
      end: "2026-12-11T12:00:00Z",
    }));

    await userEvent.click(screen.getByRole("button", { name: "Follow" }));
    expect(screen.getByRole("button", { name: "Pause follow" }).getAttribute("aria-pressed")).toBe("true");
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByRole("heading", { name: "Logs could not be loaded" })).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("checkout")).toBeTruthy();
  });

  it("ignores stale responses after filters change", async () => {
    let resolveFirst!: (value: Response) => void;
    let resolveSecond!: (value: Response) => void;
    vi.stubGlobal("fetch", vi.fn()
      .mockReturnValueOnce(new Promise<Response>((resolve) => { resolveFirst = resolve; }))
      .mockReturnValueOnce(new Promise<Response>((resolve) => { resolveSecond = resolve; })));
    const view = render(<Logs {...props} />);
    view.rerender(<Logs {...props} location={{ ...DEFAULT_LOG_LOCATION, service: "payments" }} />);

    await act(async () => resolveSecond(jsonResponse({
      logs: [{ ...log, id: "new", service_name: "payments" }],
      count: 1, start: "", end: "",
    })));
    expect(await screen.findByText("payments")).toBeTruthy();
    await act(async () => resolveFirst(jsonResponse({
      logs: [{ ...log, id: "old", service_name: "stale" }],
      count: 1, start: "", end: "",
    })));
    await waitFor(() => expect(screen.queryByText("stale")).toBeNull());
  });

  it("switches from a continuation page to a preset with current filter drafts", async () => {
    const onLocationChange = vi.fn();
    const continuation = {
      ...DEFAULT_LOG_LOCATION,
      start: "2026-12-11T11:00:00Z",
      end: "2026-12-11T12:00:00Z",
      service: "checkout",
      cursor: "opaque-page-two",
    };
    render(<Logs {...props} location={continuation} tagQuery="tag=env:prod&tag=region:eu" onLocationChange={onLocationChange} />);
    await screen.findByText(/0 events/);
    expect(screen.getByRole("button", { name: /Custom/ }).getAttribute("aria-pressed")).toBe("true");

    await userEvent.type(screen.getByLabelText("Message contains"), "timeout");
    await userEvent.click(screen.getByRole("button", { name: "1w (Last 7 days)" }));
    expect(onLocationChange).toHaveBeenCalledOnce();
    expect(onLocationChange).toHaveBeenCalledWith({
      ...continuation,
      range: "7d",
      start: "",
      end: "",
      cursor: "",
      q: "timeout",
    });
  });

  it("applies a custom range once and issues no request on cancel or invalid input", async () => {
    const search = vi.fn().mockImplementation(async () => jsonResponse({
      logs: [], count: 0, start: "2026-12-10T12:00:00Z", end: "2026-12-11T12:00:00Z",
    }));
    vi.stubGlobal("fetch", search);
    const onLocationChange = vi.fn();
    render(<Logs {...props} onLocationChange={onLocationChange} />);
    await screen.findByText(/0 events/);
    expect(search).toHaveBeenCalledTimes(1);

    const custom = screen.getByRole("button", { name: /Custom/ });
    await userEvent.click(custom);
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-12-09T00:00:00" } });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(await screen.findByText("End must be after start.")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(search).toHaveBeenCalledTimes(1);
    expect(onLocationChange).not.toHaveBeenCalled();

    await userEvent.click(custom);
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-12-10T23:30:00" } });
    fireEvent.change(screen.getByLabelText("To"), { target: { value: "2026-12-11T00:30:00" } });
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(onLocationChange).toHaveBeenCalledOnce();
    expect(onLocationChange).toHaveBeenCalledWith(expect.objectContaining({
      start: "2026-12-10T23:30:00.000Z",
      end: "2026-12-11T00:30:00.000Z",
      cursor: "",
    }));
  });

  it("advances relative windows on refresh and keeps fixed bounds fixed", async () => {
    const search = vi.fn().mockImplementation(async () => jsonResponse({ logs: [], count: 0, start: "", end: "" }));
    vi.stubGlobal("fetch", search);
    const clock = vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-12-11T12:00:00Z"));
    const view = render(<Logs {...props} location={{ ...DEFAULT_LOG_LOCATION, range: "48h" }} />);
    await screen.findByText(/0 events/);
    clock.mockReturnValue(Date.parse("2026-12-11T12:05:00Z"));
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(search).toHaveBeenCalledTimes(2));
    const bounds = (call: number) => {
      const url = new URL(search.mock.calls[call][0] as string, "http://duckparq.test");
      return [url.searchParams.get("start"), url.searchParams.get("end")];
    };
    expect(bounds(0)).toEqual(["2026-12-09T12:00:00.000Z", "2026-12-11T12:00:00.000Z"]);
    expect(bounds(1)).toEqual(["2026-12-09T12:05:00.000Z", "2026-12-11T12:05:00.000Z"]);

    const fixed = { ...DEFAULT_LOG_LOCATION, start: "2026-12-10T23:30:00Z", end: "2026-12-11T00:30:00Z" };
    view.rerender(<Logs {...props} location={fixed} />);
    await waitFor(() => expect(search).toHaveBeenCalledTimes(3));
    await screen.findByText(/0 events/);
    clock.mockReturnValue(Date.parse("2026-12-11T12:10:00Z"));
    await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(search).toHaveBeenCalledTimes(4));
    expect(bounds(2)).toEqual([fixed.start, fixed.end]);
    expect(bounds(3)).toEqual([fixed.start, fixed.end]);
    clock.mockRestore();
  });

  it("refreshes instead of navigating when the active preset is selected again", async () => {
    const search = vi.fn().mockImplementation(async () => jsonResponse({ logs: [], count: 0, start: "", end: "" }));
    vi.stubGlobal("fetch", search);
    const onLocationChange = vi.fn();
    render(<Logs {...props} onLocationChange={onLocationChange} />);
    await screen.findByText(/0 events/);
    await userEvent.click(screen.getByRole("button", { name: "1d (Last 24 hours)" }));
    await waitFor(() => expect(search).toHaveBeenCalledTimes(2));
    expect(onLocationChange).not.toHaveBeenCalled();
  });
});
