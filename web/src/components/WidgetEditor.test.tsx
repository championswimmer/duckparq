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
