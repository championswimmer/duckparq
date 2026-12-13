import { describe, expect, it } from "vitest";
import { appRoutePath, readAppRoute, setAppRoute } from "./navigation";

describe("application navigation", () => {
  it("reads top-level and nested dashboard paths", () => {
    expect(readAppRoute("/traces")).toEqual({ view: "traces", dashboardID: null });
    expect(readAppRoute("/dashboards/42")).toEqual({
      view: "dashboards",
      dashboardID: 42,
    });
  });

  it("reads configuration routes from the config hierarchy", () => {
    expect(readAppRoute("/config/services")).toEqual({
      view: "services",
      dashboardID: null,
    });
    expect(readAppRoute("/config/connect")).toEqual({
      view: "connect",
      dashboardID: null,
    });
  });

  it("does not resolve former top-level configuration routes", () => {
    expect(readAppRoute("/services")).toEqual({ view: "dashboards", dashboardID: null });
    expect(readAppRoute("/connect")).toEqual({ view: "dashboards", dashboardID: null });
  });

  it("defaults unknown and query-only routes to dashboards", () => {
    expect(readAppRoute("/")).toEqual({ view: "dashboards", dashboardID: null });
    expect(readAppRoute("/unknown")).toEqual({ view: "dashboards", dashboardID: null });
  });

  it("builds canonical paths without route-state query parameters", () => {
    const url = new URL("https://duckparq.test/dashboards?tag=environment:prod");
    setAppRoute(url, { view: "dashboards", dashboardID: 3 });

    expect(url.pathname).toBe("/dashboards/3");
    expect(url.search).toBe("?tag=environment%3Aprod");
  });

  it("builds direct paths for each top-level view", () => {
    expect(appRoutePath("dashboards")).toBe("/dashboards");
    expect(appRoutePath("logs")).toBe("/logs");
    expect(appRoutePath("services")).toBe("/config/services");
    expect(appRoutePath("connect")).toBe("/config/connect");
    expect(appRoutePath("settings")).toBe("/config/settings");
    expect(readAppRoute("/config/settings").view).toBe("settings");
  });
});
