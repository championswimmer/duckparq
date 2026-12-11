import { type FormEvent, useState } from "react";
import { AlertCircle, Check, Eye, EyeOff, Lock, ShieldCheck } from "lucide-react";
import { AuthApiError, type AuthStatus, setupAdmin } from "../lib/auth";
import { BrandMark } from "../components/BrandMark";
import { ThemeToggle } from "../components/ThemeToggle";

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
    <div className="relative flex min-h-screen items-center justify-center bg-dp-canvas px-4 py-12 text-dp-primary">
      <div className="absolute top-4 right-4">
        <ThemeToggle />
      </div>

      <div className="w-full max-w-md rounded-2xl border border-dp-subtle bg-dp-surface p-6 shadow-[0_1px_3px_rgba(17,24,36,0.08)] sm:p-8 dark:shadow-none">
        <div className="flex items-start justify-between gap-3">
          <div className="space-y-2">
            <BrandMark size="md" />
            <div>
              <h1 className="text-lg font-semibold tracking-tight text-dp-heading">
                Welcome to duckparq
              </h1>
              <p className="text-xs text-dp-secondary">Single-admin observability workspace</p>
            </div>
          </div>
          <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-dp-warn-border bg-dp-butter-soft px-2.5 py-0.5 font-mono text-[10px] font-medium uppercase tracking-[0.06em] text-dp-warn-ink">
            <ShieldCheck className="h-3 w-3" />
            Setup
          </span>
        </div>

        <p className="mt-4 rounded-xl border border-dp-subtle bg-dp-inset px-3.5 py-2.5 text-xs leading-relaxed text-dp-secondary">
          Trust-on-First-Use: set your admin password once to claim this instance. Your password is
          salted and hashed with Argon2id in the local database and is never stored in plaintext.
        </p>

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
            <label htmlFor="setup-password" className="block text-xs font-medium text-dp-secondary">
              New Admin Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-dp-muted" />
              <input
                id="setup-password"
                type={showPassword ? "text" : "password"}
                autoComplete="new-password"
                autoFocus
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="At least 8 characters"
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

          <div>
            <label
              htmlFor="setup-confirm-password"
              className="block text-xs font-medium text-dp-secondary"
            >
              Confirm Password
            </label>
            <div className="relative mt-1.5">
              <Lock className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-dp-muted" />
              <input
                id="setup-confirm-password"
                type={showConfirm ? "text" : "password"}
                autoComplete="new-password"
                required
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                placeholder="Re-enter password"
                className="w-full rounded-lg border border-dp-default bg-dp-inset py-2 pr-10 pl-9 text-sm text-dp-primary placeholder:text-dp-muted transition duration-150 focus:border-dp-focus focus:ring-2 focus:ring-dp-focus-ring focus:outline-none"
              />
              <button
                type="button"
                onClick={() => setShowConfirm((prev) => !prev)}
                aria-label={showConfirm ? "Hide confirm password" : "Show confirm password"}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-1 text-dp-muted transition duration-150 hover:text-dp-primary"
              >
                {showConfirm ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          <ul className="space-y-1.5 text-xs">
            <li
              className={`flex items-center gap-2 ${
                hasMinLength ? "text-dp-ok-ink" : "text-dp-muted"
              }`}
            >
              <Check className={`h-3.5 w-3.5 ${hasMinLength ? "text-dp-ok" : "text-dp-muted"}`} />
              <span>At least 8 characters</span>
            </li>
            <li
              className={`flex items-center gap-2 ${
                passwordsMatch ? "text-dp-ok-ink" : "text-dp-muted"
              }`}
            >
              <Check className={`h-3.5 w-3.5 ${passwordsMatch ? "text-dp-ok" : "text-dp-muted"}`} />
              <span>Passwords match</span>
            </li>
            {exceedsMaxLength && (
              <li className="flex items-center gap-2 text-dp-err-ink">
                <AlertCircle className="h-3.5 w-3.5 text-dp-err" />
                <span>Password must be 256 characters or fewer</span>
              </li>
            )}
          </ul>

          <button
            type="submit"
            disabled={!canSubmit}
            className="w-full rounded-lg bg-dp-cta px-4 py-2.5 text-sm font-semibold text-dp-cta-ink transition duration-150 hover:bg-dp-cta-hover disabled:cursor-not-allowed disabled:bg-dp-elevated disabled:text-dp-muted"
          >
            {submitting ? "Setting up..." : "Set Admin Password & Continue"}
          </button>
        </form>
      </div>
    </div>
  );
}
