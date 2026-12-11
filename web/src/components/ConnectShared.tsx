import { useState } from "react";
import { Check, Copy } from "lucide-react";

export const MAX_KEY_NAME_LENGTH = 128;

export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall back to execCommand below when clipboard permissions fail.
    }
  }

  if (typeof document === "undefined") return false;
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.opacity = "0";
  document.body.appendChild(textarea);
  textarea.select();
  let copied = false;
  try {
    copied = document.execCommand("copy");
  } catch {
    copied = false;
  } finally {
    document.body.removeChild(textarea);
  }
  return copied;
}

export function formatTimestamp(iso: string | undefined): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function CopyButton({
  value,
  label = "Copy",
  variant = "default",
}: {
  value: string;
  label?: string;
  variant?: "default" | "primary";
}) {
  const [copied, setCopied] = useState(false);

  async function handleCopy() {
    const ok = await copyTextToClipboard(value);
    if (!ok) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1800);
  }

  return (
    <button
      type="button"
      onClick={() => void handleCopy()}
      className={
        variant === "primary"
          ? "dp-btn-primary px-3 py-1.5 text-xs"
          : "dp-btn-secondary shrink-0 bg-dp-elevated/60 py-1"
      }
    >
      {copied ? (
        <>
          <Check className={variant === "primary" ? "h-3.5 w-3.5" : "h-3.5 w-3.5 text-dp-ok"} />
          <span className={variant === "primary" ? undefined : "text-dp-ok-ink"}>Copied</span>
        </>
      ) : (
        <>
          <Copy className="h-3.5 w-3.5" />
          <span>{label}</span>
        </>
      )}
    </button>
  );
}

export function SnippetCard({
  title,
  subtitle,
  code,
}: {
  title: string;
  subtitle: string;
  code: string;
}) {
  return (
    <div className="dp-card flex flex-col overflow-hidden">
      <div className="flex items-start justify-between gap-3 border-b border-dp-subtle px-4 py-3">
        <div>
          <h3 className="text-sm font-semibold tracking-tight text-dp-heading">{title}</h3>
          <p className="mt-0.5 text-xs text-dp-secondary">{subtitle}</p>
        </div>
        <CopyButton value={code} />
      </div>
      <pre className="flex-1 overflow-x-auto bg-dp-inset p-4 font-mono text-xs leading-relaxed text-dp-primary">
        <code>{code}</code>
      </pre>
    </div>
  );
}
