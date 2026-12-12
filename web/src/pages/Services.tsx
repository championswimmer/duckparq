import { useEffect, useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { STARTER_AXES, TagInput } from "../components/TagInput";
import { fetchServices, updateTag, type ServiceDetail, type TagAxes } from "../lib/tags";

const control = "dp-input py-1.5";
const button = "dp-btn-secondary py-1.5";

interface Editor {
  id: number;
  service?: ServiceDetail;
  axis?: string;
}

export function Services({ axes, query, revision, refresh }: {
  axes: TagAxes;
  query: string;
  revision: number;
  refresh: () => void;
}) {
  const [rowState, setRowState] = useState<{ query: string; rows: ServiceDetail[] } | null>(null);
  const [error, setError] = useState("");
  const [updating, setUpdating] = useState(false);
  const [editor, setEditor] = useState<Editor | null>(null);
  const nextEditorID = useRef(0);
  const currentEditor = useRef<Editor | null>(editor);
  const saveOwner = useRef<number | null>(null);
  const [savePending, setSavePending] = useState(false);
  const requestSeq = useRef(0);
  const previousRequest = useRef<{ query: string; revision: number } | null>(null);
  const rows = rowState?.query === query ? rowState.rows : null;
  currentEditor.current = editor;
  useEffect(() => {
    const controller = new AbortController();
    const sequence = ++requestSeq.current;
    const sameFilter = previousRequest.current?.query === query;
    const force = sameFilter && previousRequest.current?.revision !== revision;
    previousRequest.current = { query, revision };
    if (!sameFilter) setRowState(null);
    setUpdating(Boolean(sameFilter && rows));
    setError("");
    fetchServices(new URLSearchParams(query), controller.signal, {
      force,
      generation: revision,
    })
      .then((data) => {
        if (!controller.signal.aborted && sequence === requestSeq.current) {
          setRowState({ query, rows: data });
        }
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted && sequence === requestSeq.current) setError(err.message);
      })
      .finally(() => {
        if (!controller.signal.aborted && sequence === requestSeq.current) setUpdating(false);
      });
    return () => controller.abort();
  }, [query, revision]);

  function saved(completedEditor: Editor) {
    if (currentEditor.current?.id === completedEditor.id) {
      setEditor(null);
    }
    refresh();
  }

  function openEditor(next: Omit<Editor, "id">) {
    nextEditorID.current += 1;
    setEditor({ id: nextEditorID.current, ...next });
  }

  function beginSave(editorID: number) {
    if (saveOwner.current !== null) return false;
    saveOwner.current = editorID;
    setSavePending(true);
    return true;
  }

  function finishSave(editorID: number) {
    if (saveOwner.current !== editorID) return;
    saveOwner.current = null;
    setSavePending(false);
  }

  return (
    <section className="space-y-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="dp-eyebrow">Config · Services</p>
          <h1 className="mt-1 text-xl font-semibold tracking-tight text-dp-heading">Services</h1>
        </div>
        <button className={button} onClick={() => openEditor({})}>Tag a service</button>
      </div>
      {editor && <TagEditor key={editor.id} editor={editor} axes={axes}
        externallyBusy={savePending && saveOwner.current !== editor.id}
        beginSave={() => beginSave(editor.id)} finishSave={() => finishSave(editor.id)}
        saved={() => saved(editor)} cancel={() => setEditor((current) => current === editor ? null : current)} />}
      <div className="overflow-x-auto border-y border-dp-subtle">
        {updating && <p role="status" className="px-4 pt-3 text-xs text-dp-secondary">Updating services…</p>}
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
                      onClick={() => openEditor({ service, axis })}>{axis}:{value}</button>
                  ))}
                  <button className={button} aria-label={`Add tag to ${service.name}`} onClick={() => openEditor({ service })}>+ Tag</button>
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

function TagEditor({ editor, axes, externallyBusy, beginSave, finishSave, saved, cancel }: {
  editor: Editor;
  axes: TagAxes;
  externallyBusy: boolean;
  beginSave: () => boolean;
  finishSave: () => void;
  saved: () => void;
  cancel: () => void;
}) {
  const [name, setName] = useState(editor.service?.name ?? "");
  const [draft, setDraft] = useState(
    editor.axis ? `${editor.axis}:${editor.service?.tags[editor.axis] ?? ""}` : "",
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [failedAttempt, setFailedAttempt] = useState(0);
  const tagInput = useRef<HTMLInputElement>(null);
  const saveInFlight = useRef(false);
  const failedSelection = useRef<{ start: number; end: number } | null>(null);
  useLayoutEffect(() => {
    if (busy || failedAttempt === 0 || !failedSelection.current) return;
    const input = tagInput.current;
    const selection = failedSelection.current;
    input?.focus();
    input?.setSelectionRange(selection.start, selection.end);
  }, [busy, failedAttempt]);

  function parseDraft() {
    const colon = draft.indexOf(":");
    if (colon < 0) throw new Error("Enter a tag as axis:value.");
    if (draft.indexOf(":", colon + 1) >= 0) throw new Error("A tag can contain only one colon.");
    const axis = draft.slice(0, colon).trim().toLowerCase();
    const value = draft.slice(colon + 1).trim().toLowerCase();
    if (!/^[a-z0-9-]{1,24}$/.test(axis)) {
      throw new Error("Axis must be 1–24 letters, digits or hyphens.");
    }
    if (!/^[a-z0-9-]{1,32}$/.test(value)) {
      throw new Error("Value must be 1–32 letters, digits or hyphens.");
    }
    return { axis, value };
  }

  async function save(remove: boolean) {
    if (saveInFlight.current) return;
    if (!beginSave()) {
      setError("Wait for the current tag save to finish.");
      return;
    }
    saveInFlight.current = true;
    const input = tagInput.current;
    failedSelection.current = input
      ? { start: input.selectionStart ?? 0, end: input.selectionEnd ?? 0 }
      : null;
    setBusy(true);
    setError("");
    try {
      const parsed = remove ? null : parseDraft();
      // Atomic registry updates support names hidden by the current filter and
      // cannot overwrite unrelated axes after a stale read.
      await updateTag(name, parsed?.axis ?? editor.axis!, parsed?.value ?? null);
      saved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to save tag.");
      setFailedAttempt((attempt) => attempt + 1);
    } finally {
      saveInFlight.current = false;
      setBusy(false);
      finishSave();
    }
  }
  function submit(event: FormEvent) {
    event.preventDefault();
    void save(false);
  }
  const errorID = error ? "tag-editor-error" : undefined;
  const draftAxis = draft.split(":", 1)[0].trim().toLowerCase();
  const examples = STARTER_AXES[draftAxis as keyof typeof STARTER_AXES] ?? [];
  return (
    <form onSubmit={submit} className="dp-inspector overflow-visible p-4">
      <fieldset disabled={busy} className="flex flex-wrap items-end gap-3">
        <legend className="mb-3 text-sm font-semibold">{editor.axis ? "Edit tag" : "Add tag"}</legend>
        <label className="grid min-w-40 flex-1 gap-1 text-xs">Service name
          <input required autoFocus={!editor.service} readOnly={!!editor.service} value={name}
            onChange={(e) => { setName(e.target.value); setError(""); }} className={control} />
        </label>
        <label className="grid min-w-0 flex-[2] basis-56 gap-1 text-xs">Tag
          <TagInput
            ref={tagInput}
            value={draft}
            onChange={(next) => { setDraft(next); setError(""); }}
            axes={axes}
            lockedAxis={editor.axis}
            autoFocus={!!editor.service}
            aria-invalid={!!error}
            aria-describedby={errorID}
          />
        </label>
        {!editor.axis && (
          <p className="basis-full text-xs text-dp-secondary">
            {examples.length
              ? `Examples: ${examples.map((value) => `${draftAxis}:${value}`).join(", ")}. Hints only; type any value.`
              : "Suggested axes: project, role, lang. Type any axis and value."}
          </p>
        )}
        <button disabled={externallyBusy} className="dp-btn-primary px-3 text-xs">Save tag</button>
        {editor.axis && <button disabled={externallyBusy} type="button" className={button} onClick={() => void save(true)}>Remove tag</button>}
        <button type="button" className={button} onClick={cancel}>Cancel</button>
      </fieldset>
      {error && <p id={errorID} role="alert" className="mt-3 text-sm text-dp-err-ink">{error}</p>}
    </form>
  );
}
