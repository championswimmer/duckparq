import { Moon, Sun } from "lucide-react";
import { useTheme } from "../lib/theme";

interface ThemeToggleProps {
  showLabel?: boolean;
  className?: string;
}

export function ThemeToggle({ showLabel = false, className = "" }: ThemeToggleProps) {
  const { theme, toggleTheme } = useTheme();
  const isDark = theme === "dark";
  const nextLabel = isDark ? "Switch to light mode" : "Switch to dark mode";

  return (
    <button
      type="button"
      onClick={toggleTheme}
      aria-label={nextLabel}
      title={nextLabel}
      className={`inline-flex items-center justify-center gap-1.5 rounded-lg border border-dp-default bg-dp-surface text-xs font-medium text-dp-secondary transition duration-150 hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary focus-visible:border-dp-focus focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none ${
        showLabel ? "px-2.5 py-1.5" : "h-8 w-8"
      } ${className}`}
    >
      {isDark ? <Sun className="h-3.5 w-3.5 text-dp-accent" /> : <Moon className="h-3.5 w-3.5 text-dp-mist-ink" />}
      {showLabel && <span>{isDark ? "Light" : "Dark"}</span>}
    </button>
  );
}
