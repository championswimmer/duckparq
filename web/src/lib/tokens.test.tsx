import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ThemeProvider, useTheme } from "./theme";
import {
  readChartChrome,
  readChartSeriesColor,
  readCssToken,
  resolveCssColor,
} from "./tokens";

describe("tokens", () => {
  beforeEach(() => {
    document.documentElement.removeAttribute("data-theme");
    document.documentElement.classList.remove("dark");
    document.documentElement.style.cssText = "";
    localStorage.clear();
  });

  afterEach(() => {
    document.documentElement.style.cssText = "";
  });

  it("reads CSS custom properties with fallback support", () => {
    document.documentElement.style.setProperty("--dp-bg-canvas", "#0F141D");
    expect(readCssToken("--dp-bg-canvas")).toBe("#0F141D");
    expect(readCssToken("--dp-missing-token", "#123456")).toBe("#123456");
  });

  it("resolves var(--token) references for non-CSS sinks", () => {
    document.documentElement.style.setProperty("--dp-text-muted", "#849BB5");
    expect(resolveCssColor("var(--dp-text-muted)")).toBe("#849BB5");
    expect(resolveCssColor("var(--dp-missing, #abcdef)")).toBe("#abcdef");
    expect(resolveCssColor("#F0C654")).toBe("#F0C654");
  });

  it("reads chart chrome and series tokens including muted alias", () => {
    document.documentElement.style.setProperty("--dp-font-mono", "'Red Hat Mono', monospace");
    document.documentElement.style.setProperty("--dp-chart-axis", "#8DA4BF");
    document.documentElement.style.setProperty("--dp-chart-grid", "rgba(122, 179, 224, 0.14)");
    document.documentElement.style.setProperty("--dp-chart-tick", "rgba(122, 179, 224, 0.28)");
    document.documentElement.style.setProperty("--dp-chart-series-butter", "#F0C654");
    document.documentElement.style.setProperty(
      "--dp-chart-series-butter-fill",
      "rgba(240, 198, 84, 0.16)",
    );
    document.documentElement.style.setProperty("--dp-text-muted", "#849BB5");
    document.documentElement.style.setProperty(
      "--dp-chart-series-muted",
      "var(--dp-text-muted)",
    );

    expect(readChartChrome()).toEqual({
      axisStroke: "#8DA4BF",
      gridStroke: "rgba(122, 179, 224, 0.14)",
      tickStroke: "rgba(122, 179, 224, 0.28)",
      axisFont: "11px 'Red Hat Mono', monospace",
    });

    expect(readChartSeriesColor("butter")).toEqual({
      stroke: "#F0C654",
      fill: "rgba(240, 198, 84, 0.16)",
    });

    expect(readChartSeriesColor("muted")).toEqual({
      stroke: "#849BB5",
    });
  });

  it("applies data-theme before child useEffect hooks observe theme changes", async () => {
    const user = userEvent.setup();
    const observedDomThemes: Array<string | undefined> = [];

    function ThemeProbe() {
      const { theme, toggleTheme } = useTheme();
      useEffect(() => {
        observedDomThemes.push(document.documentElement.dataset.theme);
      }, [theme]);
      return (
        <button type="button" onClick={toggleTheme}>
          Theme: {theme}
        </button>
      );
    }

    document.documentElement.dataset.theme = "dark";

    render(
      <ThemeProvider>
        <ThemeProbe />
      </ThemeProvider>,
    );

    expect(observedDomThemes).toEqual(["dark"]);
    await user.click(screen.getByRole("button", { name: "Theme: dark" }));
    expect(observedDomThemes).toEqual(["dark", "light"]);
    await user.click(screen.getByRole("button", { name: "Theme: light" }));
    expect(observedDomThemes).toEqual(["dark", "light", "dark"]);
  });
});
