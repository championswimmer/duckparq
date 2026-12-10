import { useEffect, useState, type FormEvent } from "react";
import { fetchServices, replaceTags, type ServiceDetail, type TagAxes } from "../lib/tags";

const control = "rounded-md border border-dp-default bg-dp-inset px-2.5 py-1.5 text-sm text-dp-primary";
const button = "rounded-md border border-dp-default bg-dp-surface px-2.5 py-1.5 text-xs hover:bg-dp-elevated";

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
      <div className="flex items-center justify-between gap-3">
        <h1 className="text-xl font-semibold text-dp-heading">Services</h1>
        <button className={button} onClick={() => setEditor({})}>Tag a service</button>
      </div>
      {editor && <TagEditor key={JSON.stringify([editor.service?.name, editor.axis])} editor={editor} axes={axes}
        saved={saved} cancel={() => setEditor(null)} />}
      <div className="overflow-x-auto rounded-xl border border-dp-subtle bg-dp-surface">
        <table className="w-full text-left text-sm">
          <thead className="border-b border-dp-subtle text-xs text-dp-secondary">
            <tr>{["Service name", "Last seen", "Tags"].map((title) => <th className="px-4 py-3" key={title}>{title}</th>)}</tr>
          </thead>
          <tbody>
            {rows?.map((service) => (
              <tr key={service.name} className="border-b border-dp-subtle last:border-0">
                <th scope="row" className="whitespace-pre-wrap px-4 py-3 font-mono text-xs">{service.name}</th>
                <td className="px-4 py-3 font-mono text-xs tabular-nums text-dp-secondary">
                  {service.lastSeen ? <time dateTime={service.lastSeen}>{new Date(service.lastSeen).toLocaleString()}</time> : "No data yet"}
                </td>
                <td className="px-4 py-3"><div className="flex flex-wrap items-center gap-2">
                  {Object.entries(service.tags).map(([axis, value]) => (
                    <button key={axis} aria-label={`Edit ${axis}:${value} for ${service.name}`}
                      className="rounded-full border border-dp-subtle bg-dp-mist-soft px-2.5 py-1 font-mono text-xs text-dp-mist-ink"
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

function TagEditor({ editor, axes, saved, cancel }: {
  editor: Editor; axes: TagAxes; saved: () => void; cancel: () => void;
}) {
  const [name, setName] = useState(editor.service?.name ?? "");
  const [axis, setAxis] = useState(editor.axis ?? "");
  const [value, setValue] = useState(editor.service?.tags[editor.axis ?? ""] ?? "");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const normalizedAxis = axis.trim().toLowerCase();
  const suggestions = Object.hasOwn(axes, normalizedAxis) ? axes[normalizedAxis] : [];
  async function save(remove: boolean) {
    setBusy(true);
    setError("");
    try {
      // The name field can target an existing service hidden by the header filter.
      const [service] = await fetchServices(new URLSearchParams({ service: name }));
      const tags = { ...service?.tags, [normalizedAxis]: value };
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
    <form onSubmit={submit} className="rounded-xl border border-dp-default bg-dp-surface p-4">
      <fieldset disabled={busy} className="flex flex-wrap items-end gap-3">
        <legend className="mb-3 text-sm font-semibold">{editor.axis ? "Edit tag" : "Add tag"}</legend>
        <label className="grid gap-1 text-xs">Service name
          <input required readOnly={!!editor.service} value={name} onChange={(e) => setName(e.target.value)} className={control} />
        </label>
        <label className="grid gap-1 text-xs">Axis
          <input required readOnly={!!editor.axis} value={axis} list="tag-axes" onChange={(e) => setAxis(e.target.value)} placeholder="project" className={control} />
          <datalist id="tag-axes">{Object.keys(axes).map((a) => <option key={a} value={a} />)}</datalist>
        </label>
        <label className="grid gap-1 text-xs">Value
          <input required value={value} list="tag-values" onChange={(e) => setValue(e.target.value)} placeholder="onepixel" className={control} />
          <datalist id="tag-values">{suggestions.map((v) => <option key={v} value={v} />)}</datalist>
        </label>
        <button className="rounded-md bg-dp-cta px-3 py-2 text-xs font-semibold text-dp-cta-ink">Save tag</button>
        {editor.axis && <button type="button" className={button} onClick={() => void save(true)}>Remove tag</button>}
        <button type="button" className={button} onClick={cancel}>Cancel</button>
      </fieldset>
      {error && <p role="alert" className="mt-3 text-sm text-dp-err-ink">{error}</p>}
    </form>
  );
}
