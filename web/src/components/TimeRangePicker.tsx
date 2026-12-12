import { useEffect, useId, useRef, useState, type KeyboardEvent, type Ref } from "react";
import { CalendarRange, ChevronDown } from "lucide-react";
import {
  MAX_CUSTOM_RANGE_MS,
  TIME_RANGE_PRESETS,
  formatUTCTimestamp,
  resolvePresetWindow,
  toUTCInputValue,
  validateCustomRange,
  type CustomRangeErrors,
  type TimeRangeValue,
} from "../lib/timeRange";

interface Props {
  value: TimeRangeValue;
  /** Bounds the current results cover, used to prefill Custom. */
  effectiveStart?: string;
  effectiveEnd?: string;
  maxDurationMs?: number;
  onChange: (value: TimeRangeValue) => void;
}

const pillBase =
  "inline-flex min-w-11 items-center justify-center gap-1.5 rounded border px-2.5 py-1.5 font-mono text-xs tabular-nums transition duration-150 focus-visible:border-dp-focus focus-visible:ring-2 focus-visible:ring-dp-focus-ring focus-visible:outline-none";
const pillIdle = "border-dp-default bg-dp-surface text-dp-secondary hover:border-dp-strong hover:bg-dp-elevated hover:text-dp-primary";
const pillActive = "border-dp-focus bg-dp-mist-soft font-semibold text-dp-heading";

/**
 * Controlled time range picker: relative preset pills plus a Custom panel for
 * fixed UTC bounds. Custom edits stay local until Apply; fetching belongs to
 * the page.
 */
export function TimeRangePicker({
  value,
  effectiveStart,
  effectiveEnd,
  maxDurationMs = MAX_CUSTOM_RANGE_MS,
  onChange,
}: Props) {
  const [open, setOpen] = useState(false);
  const [fromInput, setFromInput] = useState("");
  const [toInput, setToInput] = useState("");
  const [errors, setErrors] = useState<CustomRangeErrors>({});
  const [original, setOriginal] = useState<{ start?: string; end?: string }>({});
  const customButton = useRef<HTMLButtonElement>(null);
  const fromRef = useRef<HTMLInputElement>(null);
  const id = useId();
  const panelID = `${id}-panel`;
  const fromID = `${id}-from`;
  const toID = `${id}-to`;
  const fixed = value.kind === "fixed";

  useEffect(() => {
    if (open) fromRef.current?.focus();
  }, [open]);

  function openPanel() {
    const bounds =
      value.kind === "fixed"
        ? { start: value.start, end: value.end }
        : effectiveStart && effectiveEnd
          ? { start: effectiveStart, end: effectiveEnd }
          : resolvePresetWindow(value.preset);
    setOriginal(bounds);
    setFromInput(toUTCInputValue(bounds.start));
    setToInput(toUTCInputValue(bounds.end));
    setErrors({});
    setOpen(true);
  }

  function cancel() {
    setOpen(false);
    setErrors({});
    customButton.current?.focus();
  }

  function apply() {
    const result = validateCustomRange(fromInput, toInput, original, maxDurationMs);
    if (!result.start || !result.end) {
      setErrors(result.errors);
      return;
    }
    setOpen(false);
    setErrors({});
    customButton.current?.focus();
    onChange({ kind: "fixed", start: result.start, end: result.end });
  }

  function onPanelKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      cancel();
    } else if (event.key === "Enter" && event.target instanceof HTMLInputElement) {
      event.preventDefault();
      apply();
    }
  }

  return (
    // Wraps naturally: the Custom panel sits beside the pills when there is
    // room and drops to its own row on narrower screens.
    <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span id={`${id}-label`} className="text-xs text-dp-secondary">
          Time range
        </span>
        <div role="group" aria-labelledby={`${id}-label`} className="flex flex-wrap items-center gap-1.5">
          {TIME_RANGE_PRESETS.map((preset) => {
            const active = value.kind === "relative" && value.preset === preset.key;
            return (
              <button
                key={preset.key}
                type="button"
                aria-pressed={active}
                aria-label={`${preset.label} (${preset.title})`}
                title={preset.title}
                className={`${pillBase} ${active ? pillActive : pillIdle}`}
                onClick={() => {
                  setOpen(false);
                  onChange({ kind: "relative", preset: preset.key });
                }}
              >
                {preset.label}
              </button>
            );
          })}
          <button
            ref={customButton}
            type="button"
            aria-pressed={fixed}
            aria-expanded={open}
            aria-controls={panelID}
            title="Choose fixed start and end times (UTC)"
            className={`${pillBase} ${fixed ? pillActive : pillIdle} sm:ml-2`}
            onClick={() => (open ? cancel() : openPanel())}
          >
            <CalendarRange className="h-3.5 w-3.5" aria-hidden="true" />
            Custom
            <ChevronDown
              className={`h-3 w-3 transition ${open ? "rotate-180" : ""}`}
              aria-hidden="true"
            />
          </button>
        </div>
        {value.kind === "fixed" && !open && (
          <p aria-label="Applied fixed window" className="font-mono text-[11px] tabular-nums text-dp-secondary">
            <time dateTime={value.start}>{formatUTCTimestamp(value.start)}</time>
            {" → "}
            <time dateTime={value.end}>{formatUTCTimestamp(value.end)}</time>
            <span className="text-dp-muted"> UTC</span>
          </p>
        )}
      </div>

      {open && (
        <div
          id={panelID}
          role="group"
          aria-label="Custom time range"
          onKeyDown={onPanelKeyDown}
          className="dp-inspector max-w-full p-2.5"
        >
          <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1.5">
            <DateTimeField
              id={fromID}
              inputRef={fromRef}
              label="From"
              value={fromInput}
              error={errors.from}
              onChange={setFromInput}
            />
            <DateTimeField id={toID} label="To" value={toInput} error={errors.to} onChange={setToInput} />
            <div className="col-start-3 row-span-2 row-start-1 flex flex-col gap-1.5 pl-1">
              <button type="button" className="dp-btn-primary py-1 text-xs" onClick={apply}>
                Apply
              </button>
              <button type="button" className="dp-btn-secondary py-1" onClick={cancel}>
                Cancel
              </button>
            </div>
            <div className="col-span-3 grid gap-1">
              {errors.from && <FieldError id={`${fromID}-error`} message={errors.from} />}
              {errors.to && <FieldError id={`${toID}-error`} message={errors.to} />}
              <p className="text-[11px] text-dp-muted">
                Times are UTC. Up to {Math.round(maxDurationMs / 86_400_000)} days.
              </p>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

/** Label and input as two cells of the panel's grid; errors render below it. */
function DateTimeField({
  id,
  label,
  value,
  error,
  onChange,
  inputRef,
}: {
  id: string;
  label: string;
  value: string;
  error?: string;
  onChange: (value: string) => void;
  inputRef?: Ref<HTMLInputElement>;
}) {
  return (
    <>
      <label htmlFor={id} className="text-xs text-dp-secondary">
        {label}
      </label>
      <input
        ref={inputRef}
        id={id}
        type="datetime-local"
        step={1}
        className="dp-input py-1 font-mono text-xs tabular-nums"
        value={value}
        aria-invalid={Boolean(error)}
        aria-describedby={error ? `${id}-error` : undefined}
        onChange={(event) => onChange(event.target.value)}
      />
    </>
  );
}

function FieldError({ id, message }: { id: string; message: string }) {
  return (
    <p id={id} role="alert" className="text-xs text-dp-err-ink">
      {message}
    </p>
  );
}
