import type { TagAxes } from "../lib/tags";

interface Props {
  axes: TagAxes;
  query: string;
  select: (axis: string, value: string) => void;
}

export function TagFilters({ axes, query, select }: Props) {
  const selected = new Map<string, string>();
  for (const tag of new URLSearchParams(query).getAll("tag")) {
    const [axis, ...rest] = tag.split(":");
    selected.set(axis.trim().toLowerCase(), rest.join(":").trim().toLowerCase());
  }
  // Keep a bookmarked filter visible and removable after its final service is retagged.
  const names = Array.from(new Set([...Object.keys(axes), ...selected.keys()])).sort();
  if (!names.length) return null;
  return (
    <div aria-label="Service tag filters" role="group" className="mx-auto flex max-w-7xl flex-wrap gap-3 px-4 pb-3 sm:px-6">
      {names.map((axis) => {
        const value = selected.get(axis) ?? "";
        const values = Object.hasOwn(axes, axis) ? axes[axis] : [];
        return (
          <label key={axis} className="flex items-center gap-2 text-xs text-dp-secondary">
            {axis}
            <select value={value} onChange={(e) => select(axis, e.target.value)}
              className="rounded-md border border-dp-default bg-dp-inset px-2 py-1 font-mono text-dp-primary">
              <option value="">All</option>
              {value && !values.includes(value) && <option>{value}</option>}
              {values.map((v) => <option key={v}>{v}</option>)}
            </select>
          </label>
        );
      })}
    </div>
  );
}
