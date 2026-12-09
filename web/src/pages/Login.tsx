import { type FormEvent, useState } from "react";
import { AlertCircle, Eye, EyeOff, Lock } from "lucide-react";
import { AuthApiError, type AuthStatus, loginAdmin } from "../lib/auth";

interface LoginProps {
  onAuthenticated: (status: AuthStatus) => void;
}

export function Login({ onAuthenticated }: LoginProps) {
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!password || submitting) return;

    setSubmitting(true);
    setError(null);
    try {
      const status = await loginAdmin(password);
      onAuthenticated(status);
    } catch (err) {
      if (err instanceof AuthApiError) {
        if (err.status === 429) {
          setError(err.message || "Too many login attempts. Please wait a moment and try again.");
        } else if (err.status === 401) {
          setError(err.message || "Invalid admin password.");
        } else {
          setError(err.message);
        }
      } else {
        setError(err instanceof Error ? err.message : "Failed to sign in");
      }
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-zinc-950 px-4 py-12 text-zinc-100">
      <div className="w-full max-w-md rounded-2xl border border-zinc-800 bg-zinc-900/70 p-6 shadow-2xl sm:p-8">
        <div className="flex items-center gap-3">
          <img src="/favicon.svg" alt="duckparq logo" className="h-9 w-9" />
          <div>
            <h1 className="text-lg font-semibold tracking-tight text-zinc-100">
              Sign in to duckparq
            </h1>
            <p className="text-xs text-zinc-400">Single-admin access · enter your admin password</p>
          </div>
        </div>

        {error && (
          <div
            role="alert"
            className="mt-4 flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2.5 text-xs text-rose-200"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
            <span>{error}</span>
          </div>
        )}

        <form onSubmit={handleSubmit} className="mt-5 space-y-4">
          <div>
            <label htmlFor="login-password" className="block text-xs font-medium text-zinc-300">
              Admin Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-zinc-500" />
              <input
                id="login-password"
                type={showPassword ? "text" : "password"}
                autoComplete="current-password"
                autoFocus
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Enter admin password"
                className="w-full rounded-lg border border-zinc-800 bg-zinc-950 py-2 pr-10 pl-9 text-sm text-zinc-100 placeholder-zinc-600 focus:border-amber-400/70 focus:outline-none"
              />
              <button
                type="button"
                onClick={() => setShowPassword((prev) => !prev)}
                aria-label={showPassword ? "Hide password" : "Show password"}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-zinc-500 transition hover:text-zinc-300"
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <button
            type="submit"
            disabled={!password || submitting}
            className="w-full rounded-lg bg-amber-400 px-4 py-2.5 text-sm font-semibold text-zinc-950 transition hover:bg-amber-300 disabled:cursor-not-allowed disabled:bg-zinc-800 disabled:text-zinc-500"
          >
            {submitting ? "Signing in..." : "Sign in"}
          </button>
        </form>
      </div>
    </div>
  );
}
