import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchServices, invalidateServiceLookups } from "./tags";

function response(services: unknown[]) {
  return new Response(JSON.stringify({ serviceDetails: services }), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

afterEach(() => invalidateServiceLookups());

describe("service lookup coalescing", () => {
  it("shares and caches semantically identical lookups", async () => {
    let resolve!: (value: Response) => void;
    const fetchMock = vi.fn(() => new Promise<Response>((next) => { resolve = next; }));
    vi.stubGlobal("fetch", fetchMock);

    const first = fetchServices(new URLSearchParams("tag=role:api&tag=project:one"));
    const second = fetchServices(new URLSearchParams("tag=project:one&tag=role:api"));
    expect(fetchMock).toHaveBeenCalledTimes(1);
    resolve(response([]));
    await expect(Promise.all([first, second])).resolves.toEqual([[], []]);

    await expect(fetchServices(new URLSearchParams("tag=role:api&tag=project:one"))).resolves.toEqual([]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("expires settled entries so a repeat visit observes fresh telemetry", async () => {
    let now = 1_000;
    const nowSpy = vi.spyOn(Date, "now").mockImplementation(() => now);
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "first" }])))
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "fresh" }])));
    vi.stubGlobal("fetch", fetchMock);
    try {
      await expect(fetchServices(new URLSearchParams())).resolves.toEqual([{ name: "first" }]);
      now += 29_999;
      await expect(fetchServices(new URLSearchParams())).resolves.toEqual([{ name: "first" }]);
      expect(fetchMock).toHaveBeenCalledTimes(1);

      now += 1;
      await expect(fetchServices(new URLSearchParams())).resolves.toEqual([{ name: "fresh" }]);
      expect(fetchMock).toHaveBeenCalledTimes(2);
    } finally {
      nowSpy.mockRestore();
    }
  });

  it("does not abort a shared lookup until its final subscriber leaves", async () => {
    let resolve!: (value: Response) => void;
    const captured = { signal: null as AbortSignal | null };
    vi.stubGlobal("fetch", vi.fn((_input, init) => {
      captured.signal = init?.signal as AbortSignal;
      return new Promise<Response>((next) => { resolve = next; });
    }));
    const firstController = new AbortController();
    const secondController = new AbortController();
    const first = fetchServices(new URLSearchParams(), firstController.signal);
    const second = fetchServices(new URLSearchParams(), secondController.signal);

    firstController.abort();
    await expect(first).rejects.toMatchObject({ name: "AbortError" });
    expect(captured.signal?.aborted).toBe(false);

    resolve(response([]));
    await expect(second).resolves.toEqual([]);
  });

  it("aborts the network request when the last subscriber leaves", async () => {
    const captured = { signal: null as AbortSignal | null };
    vi.stubGlobal("fetch", vi.fn((_input, init) => {
      captured.signal = init?.signal as AbortSignal;
      return new Promise<Response>(() => {});
    }));
    const controller = new AbortController();
    const lookup = fetchServices(new URLSearchParams(), controller.signal);
    controller.abort();
    await expect(lookup).rejects.toMatchObject({ name: "AbortError" });
    expect(captured.signal?.aborted).toBe(true);
  });

  it("invalidates active and cached data when the session ends", async () => {
    let resolve!: (value: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((next) => { resolve = next; })));
    const active = fetchServices(new URLSearchParams({ service: "active" }));
    invalidateServiceLookups();
    await expect(active).rejects.toMatchObject({ name: "AbortError" });
    resolve(response([{ name: "active" }]));

    vi.mocked(fetch).mockImplementation(() => Promise.resolve(response([{ name: "cached" }])));
    await fetchServices(new URLSearchParams({ service: "cached" }));
    vi.mocked(fetch).mockClear();
    invalidateServiceLookups();
    const fresh = fetchServices(new URLSearchParams({ service: "cached" }));
    await expect(fresh).resolves.toEqual([{ name: "cached" }]);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("evicts forced refresh cache and does not resurrect it after navigation aborts", async () => {
    const resolvers: Array<(value: Response) => void> = [];
    const fetchMock = vi.fn(() => new Promise<Response>((resolve) => { resolvers.push(resolve); }));
    vi.stubGlobal("fetch", fetchMock);
    const firstController = new AbortController();
    const firstVisit = fetchServices(new URLSearchParams(), firstController.signal);
    resolvers.shift()!(response([{ name: "old" }]));
    await expect(firstVisit).resolves.toEqual([{ name: "old" }]);

    const refreshController = new AbortController();
    const forcedRefresh = fetchServices(new URLSearchParams(), refreshController.signal, { force: true });
    refreshController.abort();
    await expect(forcedRefresh).rejects.toMatchObject({ name: "AbortError" });
    resolvers.shift()!(response([{ name: "stale-refresh" }]));

    const returnController = new AbortController();
    const returnVisit = fetchServices(new URLSearchParams(), returnController.signal);
    expect(fetchMock).toHaveBeenCalledTimes(3);
    resolvers.shift()!(response([{ name: "fresh" }]));
    await expect(returnVisit).resolves.toEqual([{ name: "fresh" }]);
  });

  it("lets an active in-flight lookup take precedence over a forced refresh", async () => {
    let resolve!: (value: Response) => void;
    const fetchMock = vi.fn(() => new Promise<Response>((next) => { resolve = next; }));
    vi.stubGlobal("fetch", fetchMock);
    const active = fetchServices(new URLSearchParams());
    const forced = fetchServices(new URLSearchParams(), undefined, { force: true });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    resolve(response([{ name: "active" }]));
    await expect(Promise.all([active, forced])).resolves.toEqual([
      [{ name: "active" }],
      [{ name: "active" }],
    ]);
  });

  it("starts a forced newer generation instead of relabeling an older request", async () => {
    const resolvers: Array<(value: Response) => void> = [];
    const signals: AbortSignal[] = [];
    const fetchMock = vi.fn((_input, init) => {
      signals.push(init?.signal as AbortSignal);
      return new Promise<Response>((resolve) => { resolvers.push(resolve); });
    });
    vi.stubGlobal("fetch", fetchMock);

    const oldGeneration = fetchServices(new URLSearchParams(), undefined, {
      generation: 1,
    });
    const newGeneration = fetchServices(new URLSearchParams(), undefined, {
      force: true,
      generation: 2,
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(signals[0].aborted).toBe(true);
    await expect(oldGeneration).rejects.toMatchObject({ name: "AbortError" });

    resolvers[1](response([{ name: "fresh" }]));
    await expect(newGeneration).resolves.toEqual([{ name: "fresh" }]);
  });

  it("does not give a newer generation a non-matching settled cache", async () => {
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "old" }])))
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "fresh" }])));
    vi.stubGlobal("fetch", fetchMock);

    await fetchServices(new URLSearchParams(), undefined, { generation: 1 });
    await expect(fetchServices(new URLSearchParams(), undefined, {
      generation: 2,
    })).resolves.toEqual([{ name: "fresh" }]);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("shares a settled forced result within the same refresh generation", async () => {
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "old" }])))
      .mockImplementationOnce(() => Promise.resolve(response([{ name: "fresh" }])));
    vi.stubGlobal("fetch", fetchMock);

    await fetchServices(new URLSearchParams());
    await expect(fetchServices(new URLSearchParams(), undefined, {
      force: true,
      generation: 7,
    })).resolves.toEqual([{ name: "fresh" }]);
    await expect(fetchServices(new URLSearchParams(), undefined, {
      force: true,
      generation: 7,
    })).resolves.toEqual([{ name: "fresh" }]);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("keeps bounded lookups distinct from all-time and retries errors", async () => {
    const fetchMock = vi.fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockImplementation(() => Promise.resolve(response([])));
    vi.stubGlobal("fetch", fetchMock);

    await expect(fetchServices(new URLSearchParams())).rejects.toThrow("offline");
    await fetchServices(new URLSearchParams());
    await fetchServices(new URLSearchParams("start=2026-12-01T00%3A00%3A00Z"));
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });
});
