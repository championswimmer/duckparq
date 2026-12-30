import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Settings } from "./Settings";
import { parseDurationMs } from "../lib/settings";

const defaults = {
  flush_interval: "1m",
  flush_max_batch: "5000",
  buffer_max_records: "100000",
  retention: "720h",
  compaction_interval: "1h",
  compaction_min_files: "8",
  compaction_max_file_size: "67108864",
  compaction_max_files: "64",
  session_ttl: "168h",
  duckdb_memory_limit: "536870912",
  duckdb_threads: "2",
  duckdb_max_temp_directory_size: "2147483648",
  dashboard_refresh_interval: "1m",
  logs_follow_interval: "5s",
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

afterEach(() => vi.unstubAllGlobals());

describe("parseDurationMs", () => {
  it("parses Go-style durations", () => {
    expect(parseDurationMs("0")).toBe(0);
    expect(parseDurationMs("5s")).toBe(5_000);
    expect(parseDurationMs("1h30m")).toBe(5_400_000);
    expect(parseDurationMs("soon")).toBeNull();
    expect(parseDurationMs(undefined)).toBeNull();
  });
});

describe("Settings", () => {
  it("saves only changed values and shows server validation errors", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ settings: defaults, defaults }))
      .mockResolvedValueOnce(
        jsonResponse({ error: "flush_interval: must be a positive duration", key: "flush_interval" }, 400),
      )
      .mockResolvedValueOnce(
        jsonResponse({ settings: { ...defaults, flush_interval: "30s" }, defaults }),
      );
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();
    render(<Settings />);

    const input = await screen.findByLabelText("Flush interval");
    const save = screen.getByRole("button", { name: "Save settings" });
    expect((save as HTMLButtonElement).disabled).toBe(true);

    await user.clear(input);
    await user.type(input, "0");
    await user.click(save);
    expect((await screen.findByRole("alert")).textContent).toContain("must be a positive duration");
    expect(input.getAttribute("aria-invalid")).toBe("true");

    await user.clear(input);
    await user.type(input, "30s");
    await user.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toContain("Settings saved"));

    const [, init] = fetchMock.mock.calls[2];
    expect(init.method).toBe("PUT");
    expect(JSON.parse(init.body)).toEqual({ settings: { flush_interval: "30s" } });
  });
});
