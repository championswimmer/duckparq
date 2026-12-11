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
      className={`dp-btn-secondary ${
        showLabel ? "px-2.5 py-1.5" : "h-8 w-8 px-0 py-0"
      } ${className}`}
    >
      {isDark ? <Sun className="h-3.5 w-3.5 text-dp-accent" /> : <Moon className="h-3.5 w-3.5 text-dp-mist-ink" />}
      {showLabel && <span>{isDark ? "Light" : "Dark"}</span>}
    </button>
  );
}
