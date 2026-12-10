import { type FormEvent, useState } from "react";
import { AlertCircle, Eye, EyeOff, Lock } from "lucide-react";
import { AuthApiError, type AuthStatus, loginAdmin } from "../lib/auth";
import { BrandMark } from "../components/BrandMark";
import { ThemeToggle } from "../components/ThemeToggle";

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
    <div className="relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 py-12 text-dp-primary">
      <div className="absolute top-4 right-4">
        <ThemeToggle />
      </div>

      <div className="w-full max-w-md rounded-2xl border border-dp-subtle bg-dp-surface p-6 shadow-[0_1px_3px_rgba(38,45,58,0.06)] sm:p-8 dark:shadow-none">
        <div className="space-y-2.5">
          <BrandMark size="md" />
          <div>
            <h1 className="text-lg font-semibold tracking-tight text-dp-heading">
              Sign in to workspace
            </h1>
            <p className="text-xs text-dp-secondary">
              Single-admin access · enter your admin password
            </p>
          </div>
        </div>

        {error && (
          <div
            role="alert"
            className="mt-4 flex items-start gap-2 rounded-lg border border-dp-err-border bg-dp-err-bg px-3 py-2.5 text-xs text-dp-err-ink"
          >
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-dp-err" />
            <span>{error}</span>
          </div>
        )}

        <form onSubmit={handleSubmit} className="mt-5 space-y-4">
          <div>
            <label htmlFor="login-password" className="block text-xs font-medium text-dp-secondary">
              Admin Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-dp-muted" />
              <input
                id="login-password"
                type={showPassword ? "text" : "password"}
                autoComplete="current-password"
                autoFocus
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Enter admin password"
                className="w-full rounded-lg border border-dp-default bg-dp-inset py-2 pr-10 pl-9 text-sm text-dp-primary placeholder:text-dp-muted transition duration-150 focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring focus:outline-none"
              />
              <button
                type="button"
                onClick={() => setShowPassword((prev) => !prev)}
                aria-label={showPassword ? "Hide password" : "Show password"}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-dp-muted transition duration-150 hover:text-dp-primary"
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <button
            type="submit"
            disabled={!password || submitting}
            className="w-full rounded-lg bg-dp-cta px-4 py-2.5 text-sm font-semibold text-dp-cta-ink transition duration-150 hover:bg-dp-cta-hover disabled:cursor-not-allowed disabled:bg-dp-elevated disabled:text-dp-muted"
          >
            {submitting ? "Signing in..." : "Sign in"}
          </button>
        </form>
      </div>
    </div>
  );
}
