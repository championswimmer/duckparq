export const APP_VIEWS = ["dashboards", "traces", "metrics", "logs", "services", "connect"] as const;

export type AppView = (typeof APP_VIEWS)[number];

export interface AppRoute {
  view: AppView;
  dashboardID: number | null;
}

export function isAppView(value: string | null): value is AppView {
  return value !== null && APP_VIEWS.includes(value as AppView);
}

export function readAppRoute(pathname = window.location.pathname): AppRoute {
  const segments = pathname.split("/").filter(Boolean);
  const pathView = isAppView(segments[0]) ? segments[0] : null;
  const view = pathView ?? "dashboards";
  const dashboardValue =
    view === "dashboards" && segments.length === 2 ? segments[1] : null;
  const dashboardID = Number(dashboardValue);

  return {
    view,
    dashboardID:
      dashboardID > 0 && Number.isInteger(dashboardID) ? dashboardID : null,
  };
}

export function appRoutePath(view: AppView, dashboardID: number | null = null) {
  return view === "dashboards" && dashboardID !== null
    ? `/dashboards/${dashboardID}`
    : `/${view}`;
}

export function setAppRoute(url: URL, route: AppRoute) {
  url.pathname = appRoutePath(route.view, route.dashboardID);
  url.searchParams.delete("view");
  url.searchParams.delete("dashboard");
  return url;
}
