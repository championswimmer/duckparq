import { useEffect, useState } from "react";

export type TagAxes = Record<string, string[]>;
export interface ServiceDetail {
  name: string;
  lastSeen: string | null;
  tags: Record<string, string>;
}

export async function fetchServices(query: URLSearchParams, signal?: AbortSignal) {
  const response = await fetch(`/api/v1/services?${query}`, { signal });
  if (!response.ok) throw new Error("Unable to load services.");
  return (await response.json()).serviceDetails as ServiceDetail[];
}

export async function replaceTags(name: string, tags: ServiceDetail["tags"]) {
  const response = await fetch("/api/v1/service-tags", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ service: name, tags }),
  });
  if (!response.ok) {
    const body = await response.json();
    throw new Error(body.error || "Unable to save service tags.");
  }
}

function readTagQuery() {
  const query = new URLSearchParams();
  for (const tag of new URLSearchParams(window.location.search).getAll("tag")) {
    if (tag.trim()) query.append("tag", tag);
  }
  return query.toString();
}

export function useTagQuery() {
  const [query, setQuery] = useState(readTagQuery);
  useEffect(() => {
    const onPopState = () => setQuery(readTagQuery());
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  function select(axis: string, value: string) {
    const url = new URL(window.location.href);
    const previous = url.searchParams.getAll("tag");
    url.searchParams.delete("tag");
    for (const tag of previous) {
      if (tag.split(":")[0].trim().toLowerCase() !== axis) url.searchParams.append("tag", tag);
    }
    if (value) url.searchParams.append("tag", `${axis}:${value}`);
    window.history.pushState(null, "", url);
    setQuery(readTagQuery());
  }
  function clear(replace = false) {
    const url = new URL(window.location.href);
    url.searchParams.delete("tag");
    if (replace) window.history.replaceState(null, "", url);
    else window.history.pushState(null, "", url);
    setQuery("");
  }
  return { query, select, clear };
}

export function useTagAxes(active: boolean, revision: number) {
  const [axes, setAxes] = useState<TagAxes>({});
  const [error, setError] = useState(false);
  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    setError(false);
    async function load() {
      const response = await fetch("/api/v1/tags", { signal: controller.signal });
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (!controller.signal.aborted) setAxes(data.axes);
    }
    load().catch(() => { if (!controller.signal.aborted) setError(true); });
    return () => controller.abort();
  }, [active, revision]);
  return { axes, error };
}
