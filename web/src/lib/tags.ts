import { useEffect, useState } from "react";

export type TagAxes = Record<string, string[]>;
export interface ServiceDetail {
  name: string;
  lastSeen: string | null;
  tags: Record<string, string>;
}

interface ServiceRequest {
  key: string;
  epoch: number;
  generation?: string | number;
  controller: AbortController;
  subscribers: Map<number, {
    resolve: (services: ServiceDetail[]) => void;
    reject: (error: Error) => void;
    signal?: AbortSignal;
    onAbort?: () => void;
  }>;
  promise: Promise<ServiceDetail[]>;
}

let serviceRequestEpoch = 0;
let nextSubscriber = 0;
const SERVICE_CACHE_TTL_MS = 30_000;
const serviceCache = new Map<string, {
  services: ServiceDetail[];
  settledAt: number;
  generation?: string | number;
}>();
const serviceRequests = new Map<string, ServiceRequest>();

function abortError() {
  return new DOMException("The operation was aborted.", "AbortError");
}

function serviceLookupKey(query: URLSearchParams) {
  return [...query].sort(([leftAxis, leftValue], [rightAxis, rightValue]) =>
    leftAxis === rightAxis
      ? leftValue.localeCompare(rightValue)
      : leftAxis.localeCompare(rightAxis),
  ).map(([axis, value]) => `${encodeURIComponent(axis)}=${encodeURIComponent(value)}`).join("&");
}

function startServiceRequest(key: string, generation?: string | number) {
  const controller = new AbortController();
  const request: ServiceRequest = {
    key,
    epoch: serviceRequestEpoch,
    generation,
    controller,
    subscribers: new Map(),
    promise: Promise.resolve([]),
  };
  request.promise = fetch(`/api/v1/services?${key}`, { signal: controller.signal })
    .then(async (response) => {
      if (!response.ok) throw new Error("Unable to load services.");
      return (await response.json()).serviceDetails as ServiceDetail[];
    });
  serviceRequests.set(key, request);
  request.promise.then(
    (services) => settleServiceRequest(request, services),
    (error) => settleServiceRequest(request, undefined, error),
  );
  return request;
}

function settleServiceRequest(request: ServiceRequest, services?: ServiceDetail[], error?: unknown) {
  const active = serviceRequests.get(request.key) === request;
  if (active) serviceRequests.delete(request.key);
  const current = active && request.epoch === serviceRequestEpoch;
  if (services && current) {
    serviceCache.set(request.key, {
      services,
      settledAt: Date.now(),
      generation: request.generation,
    });
    while (serviceCache.size > 32) {
      const oldest = serviceCache.keys().next().value;
      if (oldest === undefined) break;
      serviceCache.delete(oldest);
    }
  }
  for (const subscriber of request.subscribers.values()) {
    if (subscriber.signal && subscriber.onAbort) {
      subscriber.signal.removeEventListener("abort", subscriber.onAbort);
    }
    if (subscriber.signal?.aborted || !current) subscriber.reject(abortError());
    else if (services) subscriber.resolve(services);
    else subscriber.reject(error instanceof Error ? error : new Error("Unable to load services."));
  }
  request.subscribers.clear();
}

function subscribeToServiceRequest(request: ServiceRequest, signal?: AbortSignal) {
  return new Promise<ServiceDetail[]>((resolve, reject) => {
    if (signal?.aborted) {
      reject(abortError());
      return;
    }
    const id = ++nextSubscriber;
    const release = () => {
      if (!request.subscribers.delete(id)) return;
      signal?.removeEventListener("abort", release);
      if (request.subscribers.size === 0) {
        request.controller.abort();
        if (serviceRequests.get(request.key) === request) serviceRequests.delete(request.key);
      }
    };
    const onAbort = () => {
      release();
      reject(abortError());
    };
    request.subscribers.set(id, { resolve, reject, signal, onAbort });
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

export function fetchServices(
  query: URLSearchParams,
  signal?: AbortSignal,
  {
    force = false,
    generation,
  }: { force?: boolean; generation?: string | number } = {},
) {
  if (signal?.aborted) return Promise.reject(abortError());
  const key = serviceLookupKey(query);
  const activeRequest = serviceRequests.get(key);
  if (activeRequest) {
    if (force && generation !== undefined) activeRequest.generation = generation;
    return subscribeToServiceRequest(activeRequest, signal);
  }
  if (force) {
    const cached = serviceCache.get(key);
    if (
      generation === undefined ||
      !cached ||
      cached.generation !== generation
    ) {
      serviceCache.delete(key);
    }
  }
  if (!force && serviceCache.has(key)) {
    const cached = serviceCache.get(key)!;
    if (Date.now() - cached.settledAt >= SERVICE_CACHE_TTL_MS) {
      serviceCache.delete(key);
      return subscribeToServiceRequest(startServiceRequest(key, generation), signal);
    }
    const epoch = serviceRequestEpoch;
    return new Promise<ServiceDetail[]>((resolve, reject) => {
      queueMicrotask(() => {
        if (signal?.aborted || epoch !== serviceRequestEpoch) reject(abortError());
        else resolve(cached.services);
      });
    });
  }
  if (force && generation !== undefined) {
    const cached = serviceCache.get(key);
    if (
      cached?.generation === generation &&
      Date.now() - cached.settledAt < SERVICE_CACHE_TTL_MS
    ) {
      const epoch = serviceRequestEpoch;
      return new Promise<ServiceDetail[]>((resolve, reject) => {
        queueMicrotask(() => {
          if (signal?.aborted || epoch !== serviceRequestEpoch) reject(abortError());
          else resolve(cached.services);
        });
      });
    }
    serviceCache.delete(key);
  }
  return subscribeToServiceRequest(startServiceRequest(key, generation), signal);
}

export function invalidateServiceLookups() {
  serviceRequestEpoch += 1;
  serviceCache.clear();
  for (const request of serviceRequests.values()) {
    request.controller.abort();
    for (const subscriber of request.subscribers.values()) {
      if (subscriber.signal && subscriber.onAbort) {
        subscriber.signal.removeEventListener("abort", subscriber.onAbort);
      }
      subscriber.reject(abortError());
    }
    request.subscribers.clear();
  }
  serviceRequests.clear();
}

export async function updateTag(name: string, axis: string, value: string | null) {
  const response = await fetch("/api/v1/service-tags", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ service: name, axis, value }),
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
    if (!active) {
      setAxes({});
      setError(false);
      return;
    }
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
