import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TimeRangePicker } from "./TimeRangePicker";

const relative = { kind: "relative", preset: "24h" } as const;
const effective = { effectiveStart: "2026-12-10T12:00:00Z", effectiveEnd: "2026-12-11T12:00:00Z" };
beforeEach(() => {
  // A non-UTC browser zone must not shift what the user types or sees.
  vi.stubEnv("TZ", "Asia/Kolkata");
});

afterEach(() => {
  vi.unstubAllEnvs();
});

function setField(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}

describe("TimeRangePicker", () => {
  it("renders nine pressed-state pills and selects a preset", async () => {
    const onChange = vi.fn();
    render(<TimeRangePicker value={relative} onChange={onChange} />);
    const group = screen.getByRole("group", { name: "Time range" });
    const pills = Array.from(group.querySelectorAll("button")).map((button) => button.textContent?.trim());
    expect(pills).toEqual(["15m", "30m", "1h", "6h", "12h", "1d", "2d", "1w", "1mo", "Custom"]);
    expect(screen.getByRole("button", { name: /^1d/ }).getAttribute("aria-pressed")).toBe("true");
    const month = screen.getByRole("button", { name: "1mo (Last 30 days)" });
    expect(month.getAttribute("title")).toBe("Last 30 days");
    await userEvent.click(month);
    expect(onChange).toHaveBeenCalledOnce();
    expect(onChange).toHaveBeenCalledWith({ kind: "relative", preset: "30d" });
  });

  it("prefills from the effective window and applies a range across midnight in UTC", async () => {
    // 23:30 UTC is already the next day in Kolkata.
    expect(new Date("2026-12-10T23:30:00Z").getDate()).toBe(11);
    const onChange = vi.fn();
    render(<TimeRangePicker value={relative} {...effective} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /Custom/ }));
    // Inputs may normalize away zero seconds; the parser accepts both forms.
    expect((screen.getByLabelText("From") as HTMLInputElement).value).toMatch(/^2026-12-10T12:00(:00)?$/);
    expect((screen.getByLabelText("To") as HTMLInputElement).value).toMatch(/^2026-12-11T12:00(:00)?$/);
    expect(document.activeElement).toBe(screen.getByLabelText("From"));

    setField("From", "2026-12-10T23:30:00");
    setField("To", "2026-12-11T00:30:15");
    expect(onChange).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(onChange).toHaveBeenCalledWith({
      kind: "fixed",
      start: "2026-12-10T23:30:00.000Z",
      end: "2026-12-11T00:30:15.000Z",
    });
    expect(screen.queryByLabelText("From")).toBeNull();
  });

  it("shows applied fixed bounds with Custom active and no preset", () => {
    render(
      <TimeRangePicker
        value={{ kind: "fixed", start: "2026-12-10T23:30:00Z", end: "2026-12-11T00:30:15Z" }}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByRole("button", { name: /Custom/ }).getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByRole("button", { name: /^1d/ }).getAttribute("aria-pressed")).toBe("false");
    expect(screen.getByLabelText("Applied fixed window").textContent).toBe(
      "2026-12-10 23:30:00 → 2026-12-11 00:30:15 UTC",
    );
  });

  it("discards edits on Cancel and Escape and restores focus to Custom", async () => {
    const onChange = vi.fn();
    render(<TimeRangePicker value={relative} {...effective} onChange={onChange} />);
    const custom = screen.getByRole("button", { name: /Custom/ });

    await userEvent.click(custom);
    setField("From", "2026-12-01T00:00:00");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByLabelText("From")).toBeNull();
    expect(document.activeElement).toBe(custom);

    await userEvent.click(custom);
    expect((screen.getByLabelText("From") as HTMLInputElement).value).toMatch(/^2026-12-10T12:00(:00)?$/);
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByLabelText("From")).toBeNull();
    expect(document.activeElement).toBe(custom);
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each([
    ["missing fields", "", "", /Enter a start date/],
    ["reversed dates", "2026-12-11T12:00:00", "2026-12-10T12:00:00", /End must be after start/],
    ["30 days plus one second", "2026-11-11T12:00:00", "2026-12-11T12:00:01", /cannot exceed 30 days/],
  ])("explains %s next to the fields without applying", async (_, from, to, message) => {
    const onChange = vi.fn();
    render(<TimeRangePicker value={relative} {...effective} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /Custom/ }));
    setField("From", from);
    setField("To", to);
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getAllByRole("alert").map((node) => node.textContent).join(" ")).toMatch(message);
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByLabelText("From")).toBeTruthy();
  });

  it("applies exactly 30 days, keeping the unchanged end as given", async () => {
    const onChange = vi.fn();
    render(<TimeRangePicker value={relative} {...effective} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /Custom/ }));
    setField("From", "2026-11-11T12:00:00");
    setField("To", "2026-12-11T12:00:00");
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(onChange).toHaveBeenCalledWith({
      kind: "fixed",
      start: "2026-11-11T12:00:00.000Z",
      end: "2026-12-11T12:00:00Z",
    });
  });

  it("preserves shared-URL precision for an unchanged endpoint", async () => {
    const onChange = vi.fn();
    const start = "2026-12-11T10:00:00.123456Z";
    render(<TimeRangePicker value={{ kind: "fixed", start, end: "2026-12-11T12:00:00Z" }} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /Custom/ }));
    setField("To", "2026-12-11T13:00:00");
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(onChange).toHaveBeenCalledWith({ kind: "fixed", start, end: "2026-12-11T13:00:00.000Z" });
  });
});
