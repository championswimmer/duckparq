import {
  forwardRef,
  useEffect,
  useId,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
} from "react";
import type { TagAxes } from "../lib/tags";

export const STARTER_AXES = {
  project: ["onepixel"],
  role: ["api", "worker"],
  lang: ["go", "python"],
} satisfies TagAxes;

function normalizedUnique(values: string[]) {
  return [...new Set(values.map((value) => value.trim().toLowerCase()).filter(Boolean))];
}

export function tagAxisChoices(axes: TagAxes) {
  return normalizedUnique([...Object.keys(STARTER_AXES), ...Object.keys(axes)]);
}

export function tagValueChoices(axes: TagAxes, axis: string) {
  const normalizedAxis = axis.trim().toLowerCase();
  return normalizedUnique(
    Object.entries(axes).flatMap(([name, values]) =>
      name.trim().toLowerCase() === normalizedAxis ? values : [],
    ),
  );
}

interface TagInputProps {
  value: string;
  onChange: (value: string) => void;
  axes: TagAxes;
  disabled?: boolean;
  lockedAxis?: string;
  autoFocus?: boolean;
  "aria-invalid"?: boolean;
  "aria-describedby"?: string;
}

export const TagInput = forwardRef<HTMLInputElement, TagInputProps>(function TagInput(
  {
    value,
    onChange,
    axes,
    disabled,
    lockedAxis,
    autoFocus,
    "aria-invalid": invalid,
    "aria-describedby": describedBy,
  },
  forwardedRef,
) {
  const generatedID = useId();
  const inputID = `tag-input-${generatedID}`;
  const listboxID = `${inputID}-listbox`;
  const inputRef = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const desiredCaret = useRef<number | null>(null);
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [activeByKeyboard, setActiveByKeyboard] = useState(false);
  useImperativeHandle(forwardedRef, () => inputRef.current as HTMLInputElement);

  const colon = value.indexOf(":");
  const mode = colon < 0 ? "axis" : "value";
  const axisText = colon < 0 ? value : value.slice(0, colon);
  const valueText = colon < 0 ? "" : value.slice(colon + 1);
  const normalizedAxis = axisText.trim().toLowerCase();
  const fragment = (mode === "axis" ? axisText : valueText).trim().toLowerCase();
  const sourceChoices = useMemo(
    () => mode === "axis" ? tagAxisChoices(axes) : tagValueChoices(axes, normalizedAxis),
    [axes, mode, normalizedAxis],
  );
  const choices = sourceChoices.filter((choice) => choice.startsWith(fragment));
  const preferredIndex = Math.max(0, choices.findIndex((choice) => choice === fragment));
  const choiceKey = choices.join("\u0000");
  const expanded = open && choices.length > 0;
  const activeOptionID = expanded && choices[activeIndex]
    ? `${inputID}-option-${activeIndex}`
    : undefined;

  useEffect(() => {
    setActiveIndex(preferredIndex);
    setActiveByKeyboard(false);
  }, [mode, normalizedAxis, fragment, choiceKey, preferredIndex]);

  useLayoutEffect(() => {
    if (desiredCaret.current === null) return;
    inputRef.current?.setSelectionRange(desiredCaret.current, desiredCaret.current);
    desiredCaret.current = null;
  }, [value]);

  useLayoutEffect(() => {
    if (!activeByKeyboard || !expanded || !activeOptionID) return;
    document.getElementById(activeOptionID)?.scrollIntoView?.({ block: "nearest" });
  }, [activeByKeyboard, activeOptionID, expanded]);

  function update(next: string, caret = next.length) {
    desiredCaret.current = caret;
    onChange(next);
    setOpen(true);
    setActiveByKeyboard(false);
  }

  function accept(index = activeIndex) {
    const completion = choices[index];
    if (!completion) return false;
    if (mode === "axis") {
      update(`${completion}:`);
    } else {
      const next = `${axisText}:${completion}`;
      update(next);
      setOpen(false);
    }
    return true;
  }

  function hasPendingCompletion() {
    if (!expanded || activeIndex < 0 || !choices[activeIndex]) return false;
    if (activeByKeyboard) return true;
    if (!fragment) return false;
    return mode === "axis" || choices[activeIndex] !== fragment;
  }

  function handleChange(event: ChangeEvent<HTMLInputElement>) {
    const next = event.target.value;
    if (lockedAxis) {
      const prefix = `${lockedAxis.trim().toLowerCase()}:`;
      if (!next.toLowerCase().startsWith(prefix)) {
        const axis = lockedAxis.trim().toLowerCase();
        const nextStartsWithAxis = next.toLowerCase().startsWith(axis);
        const restored = `${prefix}${nextStartsWithAxis ? next.slice(axis.length) : ""}`;
        const caret = event.target.selectionStart ?? next.length;
        const restoredCaret = nextStartsWithAxis
          ? prefix.length + Math.max(0, caret - axis.length)
          : prefix.length;
        if (restored === value) {
          event.target.value = restored;
          event.target.setSelectionRange(restoredCaret, restoredCaret);
        }
        update(restored, restoredCaret);
        return;
      }
    }
    update(next, event.target.selectionStart ?? next.length);
  }

  function keepLockedAxisSelected(input: HTMLInputElement) {
    if (!lockedAxis) return;
    const minimum = lockedAxis.trim().length + 1;
    if ((input.selectionStart ?? minimum) < minimum) {
      input.setSelectionRange(minimum, Math.max(minimum, input.selectionEnd ?? minimum));
    }
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (composing.current || event.nativeEvent.isComposing) return;
    if (event.key === "Escape") {
      if (open) {
        event.preventDefault();
        event.stopPropagation();
        setOpen(false);
        setActiveByKeyboard(false);
      }
      return;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      if (!choices.length) return;
      event.preventDefault();
      const wasOpen = open;
      setOpen(true);
      setActiveByKeyboard(true);
      setActiveIndex((current) => {
        if (!wasOpen) return preferredIndex;
        const step = event.key === "ArrowDown" ? 1 : -1;
        return (current + step + choices.length) % choices.length;
      });
      return;
    }
    if ((event.key === "Tab" || event.key === "Enter") && !event.shiftKey && hasPendingCompletion()) {
      event.preventDefault();
      accept();
    }
  }

  return (
    <div className="relative min-w-0 w-full">
      <input
        ref={inputRef}
        id={inputID}
        role="combobox"
        aria-label="Tag"
        aria-autocomplete="list"
        aria-expanded={expanded}
        aria-controls={listboxID}
        aria-activedescendant={activeOptionID}
        aria-invalid={invalid}
        aria-describedby={describedBy}
        autoFocus={autoFocus}
        disabled={disabled}
        value={value}
        onChange={handleChange}
        onSelect={(event) => keepLockedAxisSelected(event.currentTarget)}
        onFocus={() => {
          setOpen(true);
          setActiveIndex(preferredIndex);
        }}
        onBlur={() => {
          setOpen(false);
          setActiveByKeyboard(false);
        }}
        onKeyDown={handleKeyDown}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        placeholder="axis:value"
        className="dp-input font-mono"
        autoComplete="off"
        spellCheck={false}
      />
      {expanded && (
        <ul
          id={listboxID}
          role="listbox"
          aria-label="Tag suggestions"
          className="absolute z-30 mt-1 max-h-48 w-full overflow-y-auto rounded border border-dp-default bg-dp-surface py-1 shadow-dp-card"
        >
          {choices.map((choice, index) => (
            <li
              key={choice}
              id={`${inputID}-option-${index}`}
              role="option"
              aria-selected={index === activeIndex}
              onPointerDown={(event) => event.preventDefault()}
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => accept(index)}
              className={`cursor-pointer px-2.5 py-1.5 font-mono text-xs ${
                index === activeIndex
                  ? "bg-dp-mist-soft text-dp-mist-ink"
                  : "text-dp-primary hover:bg-dp-elevated"
              }`}
            >
              {choice}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
});

