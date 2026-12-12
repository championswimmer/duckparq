import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from "react";
import { fetchServices, replaceTags, type ServiceDetail, type TagAxes } from "../lib/tags";

const control = "dp-input py-1.5";
const button = "dp-btn-secondary py-1.5";

// Guidance only: these never reach the registry until a tag using them is saved.
const STARTER_VALUES: Record<string, string[]> = {
  project: ["onepixel"],
  role: ["api", "worker"],
  lang: ["go", "python"],
};
const STARTER_AXES = Object.keys(STARTER_VALUES);
const tagPart = /^[a-z0-9-]+$/;

interface Editor {
  service?: ServiceDetail;
  axis?: string;
}

export function Services({ axes, query, revision, refresh }: {
  axes: TagAxes;
  query: string;
  revision: number;
  refresh: () => void;
}) {
  const [rows, setRows] = useState<ServiceDetail[] | null>(null);
  const [error, setError] = useState("");
  const [editor, setEditor] = useState<Editor | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    setRows(null);
    setError("");
    fetchServices(new URLSearchParams(query), controller.signal)
      .then((data) => { if (!controller.signal.aborted) setRows(data); })
      .catch((err: Error) => { if (!controller.signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, [query, revision]);

  function saved() {
    setEditor(null);
    refresh();
  }

  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">Config · Services</p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Services</h1>
        </div>
        <button className={button} onClick={() => setEditor({})}>Tag a service</button>
      </div>
      {editor && <TagEditor key={JSON.stringify([editor.service?.name, editor.axis])} editor={editor} axes={axes}
        saved={saved} cancel={() => setEditor(null)} />}
      <div className="overflow-x-auto border-y border-dp-subtle">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-dp-subtle bg-dp-inset/40 font-mono text-[10px] uppercase tracking-wide text-dp-muted">
            <tr>{["Service name", "Last seen", "Tags"].map((title) => <th className="px-4 py-2.5 font-medium" key={title}>{title}</th>)}</tr>
          </thead>
          <tbody>
            {rows?.map((service) => (
              <tr key={service.name} className="border-b border-dp-subtle last:border-0 hover:bg-dp-elevated/40">
                <th scope="row" className="whitespace-pre-wrap px-4 py-3 font-mono text-xs">{service.name}</th>
                <td className="px-4 py-3 font-mono text-xs tabular-nums text-dp-secondary">
                  {service.lastSeen ? <time dateTime={service.lastSeen}>{new Date(service.lastSeen).toLocaleString()}</time> : "No data yet"}
                </td>
                <td className="px-4 py-3"><div className="flex flex-wrap items-center gap-2">
                  {Object.entries(service.tags).map(([axis, value]) => (
                    <button key={axis} aria-label={`Edit ${axis}:${value} for ${service.name}`}
                      className="rounded border border-dp-subtle bg-dp-mist-soft px-2.5 py-1 font-mono text-xs text-dp-mist-ink transition duration-150 hover:border-dp-default"
                      onClick={() => setEditor({ service, axis })}>{axis}:{value}</button>
                  ))}
                  <button className={button} aria-label={`Add tag to ${service.name}`} onClick={() => setEditor({ service })}>+ Tag</button>
                </div></td>
              </tr>
            ))}
          </tbody>
        </table>
        {error ? <p role="alert" className="p-4 text-sm text-dp-err-ink">{error} <button className={button} onClick={refresh}>Retry</button></p>
          : !rows ? <p role="status" className="p-4 text-sm">Loading services…</p>
          : !rows.length && <p className="p-4 text-sm text-dp-secondary">{query ? "No services match these tags." : "No services yet."}</p>}
      </div>
    </section>
  );
}

function normalizeChoices(axes: TagAxes) {
  const values = new Map<string, string[]>();
  for (const [rawAxis, rawValues] of Object.entries(axes)) {
    const axis = rawAxis.trim().toLowerCase();
    if (!axis) continue;
    const merged = values.get(axis) ?? [];
    for (const rawValue of rawValues) {
      const value = rawValue.trim().toLowerCase();
      if (value && !merged.includes(value)) merged.push(value);
    }
    values.set(axis, merged);
  }
  return values;
}

function validateTag(draft: string) {
  const parts = draft.split(":");
  if (parts.length !== 2) {
    return { error: "Enter a tag as axis:value with exactly one colon." };
  }
  const axis = parts[0].trim().toLowerCase();
  const value = parts[1].trim().toLowerCase();
  if (!axis || axis.length > 24 || !tagPart.test(axis)) {
    return { error: "Axis must be 1–24 letters, digits, or hyphens." };
  }
  if (!value || value.length > 32 || !tagPart.test(value)) {
    return { error: "Value must be 1–32 letters, digits, or hyphens." };
  }
  return { axis, value, error: "" };
}

function TagInput({ draft, setDraft, axes, lockedAxis, autoFocus, invalid, describedBy }: {
  draft: string;
  setDraft: (draft: string) => void;
  axes: TagAxes;
  lockedAxis?: string;
  autoFocus?: boolean;
  invalid?: boolean;
  describedBy?: string;
}) {
  const input = useRef<HTMLInputElement>(null);
  const composing = useRef(false);
  const nextCaret = useRef<number | null>(null);
  const listboxId = useId();
  const [focused, setFocused] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [active, setActive] = useState<number | null>(null);
  const choices = useMemo(() => normalizeChoices(axes), [axes]);
  const colon = draft.indexOf(":");
  const axisMode = colon < 0;
  const axis = (axisMode ? draft : draft.slice(0, colon)).trim().toLowerCase();
  const valuePrefix = axisMode ? "" : draft.slice(colon + 1).trim().toLowerCase();
  const allOptions = axisMode
    ? [...new Set([...STARTER_AXES, ...choices.keys()])]
    : choices.get(axis) ?? [];
  const prefix = axisMode ? axis : valuePrefix;
  const options = allOptions
    .filter((option) => option.startsWith(prefix))
    .sort((a, b) => Number(b === prefix) - Number(a === prefix));
  const hasCompletion = prefix.length > 0
    && !dismissed
    && active !== null
    && options[active] !== undefined
    && (axisMode || options[active] !== prefix);
  const completeValue = !axisMode && !!prefix && options[0] === prefix;
  const expanded = focused && !dismissed && options.length > 0 && !completeValue;
  const activeOption = expanded && active !== null ? options[active] : undefined;

  useLayoutEffect(() => {
    if (nextCaret.current === null || !input.current) return;
    input.current.setSelectionRange(nextCaret.current, nextCaret.current);
    nextCaret.current = null;
  }, [draft]);

  useEffect(() => {
    setActive(prefix && options.length ? 0 : null);
  }, [axis, prefix, options.join("\u0000")]);

  function accept(option: string) {
    const next = axisMode ? `${option}:` : `${axis}:${option}`;
    nextCaret.current = next.length;
    setDraft(next);
    setDismissed(!axisMode);
    setActive(null);
    input.current?.focus();
  }

  function update(next: string) {
    if (!lockedAxis) {
      setDraft(next);
      return;
    }
    const prefixAxis = lockedAxis.toLowerCase().trim();
    const prefixLength = `${prefixAxis}:`.length;
    const nextColon = next.indexOf(":");
    const value = nextColon >= 0 ? next.slice(nextColon + 1) : next;
    const lockedDraft = `${prefixAxis}:${value}`;
    nextCaret.current = Math.max(prefixLength, nextCaret.current ?? lockedDraft.length);
    setDraft(lockedDraft);
  }

  function handleKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (composing.current || event.nativeEvent.isComposing) {
      if (event.key === "Enter") event.preventDefault();
      return;
    }
    if (event.key === "Escape") {
      if (expanded) event.preventDefault();
      setDismissed(true);
      setActive(null);
      return;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      if (!options.length) return;
      event.preventDefault();
      setDismissed(false);
      setActive((current) => {
        if (current === null) return event.key === "ArrowDown" ? 0 : options.length - 1;
        return (current + (event.key === "ArrowDown" ? 1 : -1) + options.length) % options.length;
      });
      return;
    }
    if ((event.key === "Tab" && !event.shiftKey || event.key === "Enter") && hasCompletion) {
      event.preventDefault();
      accept(activeOption!);
    }
  }

  return (
    <div className="relative min-w-0">
      <input
        ref={input}
        autoFocus={autoFocus}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={expanded}
        aria-controls={expanded ? listboxId : undefined}
        aria-activedescendant={activeOption ? `${listboxId}-${active}` : undefined}
        aria-invalid={invalid || undefined}
        aria-describedby={describedBy}
        autoComplete="off"
        spellCheck={false}
        value={draft}
        onChange={(event) => {
          setDismissed(false);
          update(event.target.value);
        }}
        onFocus={() => {
          setFocused(true);
          setDismissed(false);
          if (lockedAxis) {
            const start = lockedAxis.length + 1;
            input.current?.setSelectionRange(start, draft.length);
          }
        }}
        onBlur={() => {
          setFocused(false);
          setActive(null);
        }}
        onKeyDown={handleKeyDown}
        onCompositionStart={() => { composing.current = true; }}
        onCompositionEnd={() => { composing.current = false; }}
        placeholder="axis:value"
        className={`${control} font-mono`}
      />
      {expanded && (
        <ul id={listboxId} role="listbox" aria-label="Tag suggestions"
          className="absolute z-30 mt-1 max-h-48 w-full min-w-40 overflow-y-auto rounded border border-dp-default bg-dp-surface p-1 shadow-dp-card">
          {options.map((option, index) => (
            <li
              id={`${listboxId}-${index}`}
              key={option}
              role="option"
              aria-selected={index === active}
              onMouseDown={(event) => {
                event.preventDefault();
                accept(option);
              }}
              className={`cursor-default rounded px-2.5 py-1.5 font-mono text-xs ${
                index === active ? "bg-dp-mist-soft text-dp-heading" : "text-dp-primary"
              }`}
            >
              {option}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function TagEditor({ editor, axes, saved, cancel }: {
  editor: Editor; axes: TagAxes; saved: () => void; cancel: () => void;
}) {
  const [name, setName] = useState(editor.service?.name ?? "");
  const [draft, setDraft] = useState(
    editor.axis ? `${editor.axis}:${editor.service?.tags[editor.axis] ?? ""}` : "",
  );
  const [error, setError] = useState("");
  const [validation, setValidation] = useState("");
  const [busy, setBusy] = useState(false);
  const errorId = useId();
  const draftAxis = draft.split(":", 1)[0].trim().toLowerCase();
  const examples = STARTER_VALUES[draftAxis] ?? [];

  async function save(remove: boolean) {
    const parsed = validateTag(draft);
    if (!remove && parsed.error) {
      setValidation(parsed.error);
      setError("");
      return;
    }
    setValidation("");
    setBusy(true);
    setError("");
    try {
      // The name field can target an existing service hidden by the header filter.
      const [service] = await fetchServices(new URLSearchParams({ service: name }));
      const tags = { ...service?.tags };
      if (!remove) tags[parsed.axis!] = parsed.value!;
      if (remove && editor.axis) delete tags[editor.axis];
      await replaceTags(name, tags);
      saved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to save tag.");
    } finally {
      setBusy(false);
    }
  }
  function submit(event: FormEvent) {
    event.preventDefault();
    void save(false);
  }
  return (
    <form onSubmit={submit} className="dp-inspector overflow-visible p-4">
      <fieldset disabled={busy} className="flex flex-wrap items-end gap-3">
        <legend className="mb-3 text-sm font-semibold">{editor.axis ? "Edit tag" : "Add tag"}</legend>
        <label className="grid gap-1 text-xs">Service name
          <input autoFocus={!editor.service} required readOnly={!!editor.service} value={name}
            onChange={(e) => setName(e.target.value)} className={control} />
        </label>
        <label className="grid min-w-48 flex-1 gap-1 text-xs sm:max-w-sm">Tag
          <TagInput draft={draft} axes={axes} lockedAxis={editor.axis} autoFocus={!!editor.service}
            invalid={!!validation} describedBy={validation || error ? errorId : undefined}
            setDraft={(next) => {
              setDraft(next);
              setValidation("");
              setError("");
            }} />
        </label>
        {!editor.axis && <p className="basis-full text-xs text-dp-secondary">
          {examples.length
            ? `Examples: ${examples.map((value) => `${draftAxis}:${value}`).join(", ")}. Hints only; type any value.`
            : "Choose or type an axis, then a value separated by one colon."}
        </p>}
        <button className="dp-btn-primary px-3 text-xs">Save tag</button>
        {editor.axis && <button type="button" className={button} onClick={() => void save(true)}>Remove tag</button>}
        <button type="button" className={button} onClick={cancel}>Cancel</button>
      </fieldset>
      {(validation || error) && <p id={errorId} role="alert" className="mt-3 text-sm text-dp-err-ink">
        {validation || error}
      </p>}
    </form>
  );
}
