export interface AuthUser {
  id: string;
  username: string;
  role: string;
}

export interface AuthStatus {
  initialized: boolean;
  authenticated: boolean;
  user?: AuthUser;
  envPasswordActive?: boolean;
}

export class AuthApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "AuthApiError";
    this.status = status;
  }
}

async function requestJson<T>(
  url: string,
  init: RequestInit | undefined,
  fallbackError: string,
): Promise<T> {
  const res = await fetch(url, {
    ...init,
    credentials: "same-origin",
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  });

  if (!res.ok) {
    let message = fallbackError;
    try {
      const data = (await res.json()) as { error?: string; message?: string };
      if (data?.error || data?.message) {
        message = data.error || data.message || fallbackError;
      }
    } catch {
      // Non-JSON error response; retain fallback message.
    }
    throw new AuthApiError(message, res.status);
  }

  return (await res.json()) as T;
}

export function fetchAuthStatus(): Promise<AuthStatus> {
  return requestJson<AuthStatus>(
    "/api/v1/auth/status",
    { method: "GET" },
    "Failed to check authentication status",
  );
}

export function setupAdmin(password: string): Promise<AuthStatus> {
  return requestJson<AuthStatus>(
    "/api/v1/auth/setup",
    {
      method: "POST",
      body: JSON.stringify({ password }),
    },
    "Failed to set admin password",
  );
}

export function loginAdmin(password: string): Promise<AuthStatus> {
  return requestJson<AuthStatus>(
    "/api/v1/auth/login",
    {
      method: "POST",
      body: JSON.stringify({ password }),
    },
    "Failed to sign in",
  );
}

export async function logoutAdmin(): Promise<void> {
  await requestJson<{ ok: boolean }>(
    "/api/v1/auth/logout",
    { method: "POST" },
    "Failed to sign out",
  );
}
