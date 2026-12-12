import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { ThemeProvider } from "./lib/theme";

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

beforeEach(() => {
  window.history.replaceState(null, "", "/config/services");
});

describe("service lookup session lifecycle", () => {
  it("aborts session data and discards service rows on logout", async () => {
    const captured = { signal: null as AbortSignal | null };
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/v1/auth/status") {
        return Promise.resolve(jsonResponse({
          initialized: true,
          authenticated: true,
          user: { id: "admin", username: "admin", role: "admin" },
        }));
      }
      if (url === "/api/v1/auth/logout") return Promise.resolve(jsonResponse({ ok: true }));
      if (url === "/api/v1/health") {
        return Promise.resolve(jsonResponse({ status: "ok", s3Enabled: false }));
      }
      if (url === "/api/v1/tags") return Promise.resolve(jsonResponse({ axes: {} }));
      if (url.startsWith("/api/v1/services")) {
        captured.signal = init?.signal as AbortSignal;
        return new Promise<Response>(() => {});
      }
      return Promise.reject(new Error(`unexpected fetch ${url}`));
    }));

    render(<ThemeProvider><App /></ThemeProvider>);
    await waitFor(() => expect(captured.signal).not.toBeNull());
    await userEvent.click(screen.getByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("heading", { name: "Sign in to workspace" })).toBeTruthy();
    expect(captured.signal?.aborted).toBe(true);
    expect(screen.queryByRole("table")).toBeNull();
  });
});
