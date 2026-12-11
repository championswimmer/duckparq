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

export interface IngestKey {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  revokedAt?: string;
}

/** A key supplied via environment variable; only a non-secret SHA-256 fingerprint is exposed. */
export interface EnvKey {
  fingerprint: string;
}

export interface IngestKeysStatus {
  keys: IngestKey[];
  envKeyCount: number;
  envKeys: EnvKey[];
}

export interface CreateIngestKeyResponse {
  key: IngestKey;
  token: string;
}

export interface RevokeIngestKeyResponse {
  key: IngestKey;
}

export async function logoutAdmin(): Promise<void> {
  await requestJson<{ ok: boolean }>(
    "/api/v1/auth/logout",
    { method: "POST" },
    "Failed to sign out",
  );
}

export async function fetchIngestKeys(): Promise<IngestKeysStatus> {
  const data = await requestJson<Partial<IngestKeysStatus>>(
    "/api/v1/auth/ingest-keys",
    { method: "GET" },
    "Failed to load ingest keys",
  );
  return {
    keys: Array.isArray(data.keys) ? data.keys : [],
    envKeyCount: typeof data.envKeyCount === "number" ? data.envKeyCount : 0,
    envKeys: Array.isArray(data.envKeys) ? data.envKeys : [],
  };
}

export function createIngestKey(name: string): Promise<CreateIngestKeyResponse> {
  return requestJson<CreateIngestKeyResponse>(
    "/api/v1/auth/ingest-keys",
    {
      method: "POST",
      body: JSON.stringify({ name }),
    },
    "Failed to create ingest key",
  );
}

export function revokeIngestKey(id: string): Promise<RevokeIngestKeyResponse> {
  return requestJson<RevokeIngestKeyResponse>(
    `/api/v1/auth/ingest-keys/${encodeURIComponent(id)}`,
    { method: "DELETE" },
    "Failed to revoke ingest key",
  );
}

export type AgentKey = IngestKey;
export type AgentKeysStatus = IngestKeysStatus;
export type CreateAgentKeyResponse = CreateIngestKeyResponse;
export type RevokeAgentKeyResponse = RevokeIngestKeyResponse;

export async function fetchAgentKeys(): Promise<AgentKeysStatus> {
  const data = await requestJson<Partial<AgentKeysStatus>>(
    "/api/v1/auth/agent-keys",
    { method: "GET" },
    "Failed to load agent keys",
  );
  return {
    keys: Array.isArray(data.keys) ? data.keys : [],
    envKeyCount: typeof data.envKeyCount === "number" ? data.envKeyCount : 0,
    envKeys: Array.isArray(data.envKeys) ? data.envKeys : [],
  };
}

export function createAgentKey(name: string): Promise<CreateAgentKeyResponse> {
  return requestJson<CreateAgentKeyResponse>(
    "/api/v1/auth/agent-keys",
    {
      method: "POST",
      body: JSON.stringify({ name }),
    },
    "Failed to create agent key",
  );
}

export function revokeAgentKey(id: string): Promise<RevokeAgentKeyResponse> {
  return requestJson<RevokeAgentKeyResponse>(
    `/api/v1/auth/agent-keys/${encodeURIComponent(id)}`,
    { method: "DELETE" },
    "Failed to revoke agent key",
  );
}
