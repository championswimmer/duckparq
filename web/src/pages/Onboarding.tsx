import { type FormEvent, useState } from "react";
import { AlertCircle, Check, Eye, EyeOff, Lock, ShieldCheck } from "lucide-react";
import { AuthApiError, type AuthStatus, setupAdmin } from "../lib/auth";

interface OnboardingProps {
  onAuthenticated: (status: AuthStatus) => void;
  onAlreadyInitialized: () => void;
}

export function Onboarding({ onAuthenticated, onAlreadyInitialized }: OnboardingProps) {
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [showConfirm, setShowConfirm] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const hasMinLength = password.length >= 8;
  const exceedsMaxLength = password.length > 256;
  const passwordsMatch = password.length > 0 && password === confirmPassword;
  const canSubmit = hasMinLength && !exceedsMaxLength && passwordsMatch && !submitting;

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!canSubmit) return;

    setSubmitting(true);
    setError(null);
    try {
      const status = await setupAdmin(password);
      onAuthenticated(status);
    } catch (err) {
      if (err instanceof AuthApiError && err.status === 409) {
        onAlreadyInitialized();
        return;
      }
      setError(err instanceof Error ? err.message : "Failed to complete setup");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-zinc-950 px-4 py-12 text-zinc-100">
      <div className="w-full max-w-md rounded-2xl border border-zinc-800 bg-zinc-900/70 p-6 shadow-2xl sm:p-8">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <img src="/favicon.svg" alt="duckparq logo" className="h-9 w-9" />
            <div>
              <h1 className="text-lg font-semibold tracking-tight text-zinc-100">
                Welcome to duckparq
              </h1>
              <p className="text-xs text-zinc-400">Single-admin observability workspace</p>
            </div>
          </div>
          <span className="inline-flex items-center gap-1 rounded-full border border-amber-400/30 bg-amber-400/10 px-2.5 py-0.5 text-[11px] font-medium text-amber-300">
            <ShieldCheck className="h-3 w-3 text-amber-400" />
            First-Time Setup
          </span>
        </div>

        <p className="mt-4 rounded-xl border border-zinc-800 bg-zinc-950/60 px-3.5 py-2.5 text-xs leading-relaxed text-zinc-400">
          Trust-on-First-Use: set your admin password once to claim this instance. Your password is
          salted and hashed with Argon2id in the local database and is never stored in plaintext.
        </p>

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
            <label htmlFor="setup-password" className="block text-xs font-medium text-zinc-300">
              New Admin Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-zinc-500" />
              <input
                id="setup-password"
                type={showPassword ? "text" : "password"}
                autoComplete="new-password"
                autoFocus
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="At least 8 characters"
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

          <div>
            <label
              htmlFor="setup-confirm-password"
              className="block text-xs font-medium text-zinc-300"
            >
              Confirm Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-zinc-500" />
              <input
                id="setup-confirm-password"
                type={showConfirm ? "text" : "password"}
                autoComplete="new-password"
                required
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                placeholder="Re-enter password"
                className="w-full rounded-lg border border-zinc-800 bg-zinc-950 py-2 pr-10 pl-9 text-sm text-zinc-100 placeholder-zinc-600 focus:border-amber-400/70 focus:outline-none"
              />
              <button
                type="button"
                onClick={() => setShowConfirm((prev) => !prev)}
                aria-label={showConfirm ? "Hide confirm password" : "Show confirm password"}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-zinc-500 transition hover:text-zinc-300"
              >
                {showConfirm ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <ul className="space-y-1.5 text-xs">
            <li
              className={`flex items-center gap-2 ${
                hasMinLength ? "text-emerald-400" : "text-zinc-500"
              }`}
            >
              <Check
                className={`h-3.5 w-3.5 ${hasMinLength ? "text-emerald-400" : "text-zinc-600"}`}
              />
              <span>At least 8 characters</span>
            </li>
            <li
              className={`flex items-center gap-2 ${
                passwordsMatch ? "text-emerald-400" : "text-zinc-500"
              }`}
            >
              <Check
                className={`h-3.5 w-3.5 ${passwordsMatch ? "text-emerald-400" : "text-zinc-600"}`}
              />
              <span>Passwords match</span>
            </li>
            {exceedsMaxLength && (
              <li className="flex items-center gap-2 text-rose-400">
                <AlertCircle className="h-3.5 w-3.5 text-rose-400" />
                <span>Password must be 256 characters or fewer</span>
              </li>
            )}
          </ul>

          <button
            type="submit"
            disabled={!canSubmit}
            className="w-full rounded-lg bg-amber-400 px-4 py-2.5 text-sm font-semibold text-zinc-950 transition hover:bg-amber-300 disabled:cursor-not-allowed disabled:bg-zinc-800 disabled:text-zinc-500"
          >
            {submitting ? "Setting up..." : "Set Admin Password & Continue"}
          </button>
        </form>
      </div>
    </div>
  );
}
