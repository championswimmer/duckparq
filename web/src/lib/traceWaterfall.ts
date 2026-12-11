import type { TraceSpan } from "./traces";

export interface WaterfallRow {
  key: string;
  span: TraceSpan;
  sourceIndex: number;
  parentIndex: number | null;
  depth: number;
  offsetMs: number;
  leftPercent: number;
  widthPercent: number;
  issues: string[];
}

export interface WaterfallModel {
  rows: WaterfallRow[];
  roots: number;
  spanMs: number;
  issues: string[];
}

function compareRows(a: TraceSpan, ai: number, b: TraceSpan, bi: number) {
  const startA = parseTime(a.start_time);
  const startB = parseTime(b.start_time);
  if (startA !== startB) return startA - startB;
  return (
    a.span_id.localeCompare(b.span_id) ||
    a.name.localeCompare(b.name) ||
    a.service_name.localeCompare(b.service_name) ||
    ai - bi
  );
}

function parseTime(value: string): number {
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

export function buildTraceWaterfall(spans: TraceSpan[]): WaterfallModel {
  const byID = new Map<string, number[]>();
  const rowIssues = spans.map(() => [] as string[]);

  spans.forEach((span, index) => {
    if (!span.span_id) {
      rowIssues[index].push("missing span ID");
      return;
    }
    const indexes = byID.get(span.span_id) ?? [];
    indexes.push(index);
    byID.set(span.span_id, indexes);
  });
  for (const [id, indexes] of byID) {
    if (indexes.length > 1) {
      indexes.forEach((index) => rowIssues[index].push(`duplicate span ID ${id}`));
    }
  }

  const parents = spans.map((span, index): number | null => {
    const parentID = span.parent_span_id?.trim();
    if (!parentID) return null;
    const candidates = byID.get(parentID) ?? [];
    if (candidates.length === 0) {
      rowIssues[index].push(`missing parent ${parentID}`);
      return null;
    }
    if (candidates.length > 1) {
      rowIssues[index].push(`ambiguous parent ${parentID}`);
      return null;
    }
    if (candidates[0] === index) {
      rowIssues[index].push(`self-referencing parent ${parentID}`);
      return null;
    }
    return candidates[0];
  });

  const state = Array<number>(spans.length).fill(0);
  const breakIndexes = new Set<number>();
  function visit(index: number, path: number[]) {
    if (state[index] === 2) return;
    if (state[index] === 1) {
      const cycleStart = path.indexOf(index);
      const cycle = path.slice(cycleStart);
      const breakIndex = [...cycle].sort((a, b) =>
        compareRows(spans[a], a, spans[b], b),
      )[0];
      if (parents[breakIndex] !== null) {
        parents[breakIndex] = null;
        breakIndexes.add(breakIndex);
      }
      return;
    }
    state[index] = 1;
    const parent = parents[index];
    if (parent !== null) visit(parent, [...path, index]);
    state[index] = 2;
  }
  spans.forEach((_, index) => visit(index, []));
  breakIndexes.forEach((index) => rowIssues[index].push("cycle broken here for display"));

  const children = spans.map(() => [] as number[]);
  const roots: number[] = [];
  parents.forEach((parent, index) => {
    if (parent === null) roots.push(index);
    else children[parent].push(index);
  });
  const sortIndexes = (indexes: number[]) =>
    indexes.sort((a, b) => compareRows(spans[a], a, spans[b], b));
  sortIndexes(roots);
  children.forEach(sortIndexes);

  const starts = spans.map((span) => parseTime(span.start_time));
  const validStarts = starts.filter((value) => value > 0);
  const axisStart = validStarts.length ? Math.min(...validStarts) : 0;
  const ends = spans.map((span, index) => {
    const duration = Number.isFinite(span.duration_ms) ? Math.max(0, span.duration_ms) : 0;
    if (!Number.isFinite(span.duration_ms) || span.duration_ms < 0) {
      rowIssues[index].push("invalid duration");
    }
    if (starts[index] <= 0) rowIssues[index].push("invalid start timestamp");
    return starts[index] + duration;
  });
  const spanMs = Math.max(0, ...ends.map((end) => end - axisStart), 0);
  const denominator = spanMs || 1;

  const ordered: Array<{ index: number; depth: number }> = [];
  function append(index: number, depth: number) {
    ordered.push({ index, depth });
    children[index].forEach((child) => append(child, depth + 1));
  }
  roots.forEach((index) => append(index, 0));

  const rows = ordered.map(({ index, depth }): WaterfallRow => {
    const duration = Number.isFinite(spans[index].duration_ms)
      ? Math.max(0, spans[index].duration_ms)
      : 0;
    const offset = Math.max(0, starts[index] - axisStart);
    return {
      key: `${spans[index].span_id || "span"}:${index}`,
      span: spans[index],
      sourceIndex: index,
      parentIndex: parents[index],
      depth,
      offsetMs: offset,
      leftPercent: Math.min(100, (offset / denominator) * 100),
      widthPercent: Math.min(100, (duration / denominator) * 100),
      issues: rowIssues[index],
    };
  });
  const hierarchyIssues: string[] = [];
  if (roots.length > 1) hierarchyIssues.push(`${roots.length} roots`);
  if (byID.size < spans.filter((span) => span.span_id).length) {
    hierarchyIssues.push("duplicate span IDs");
  }
  if (rowIssues.some((issues) => issues.some((issue) => issue.startsWith("cycle ")))) {
    hierarchyIssues.push("cycle");
  }
  if (rowIssues.some((issues) => issues.some((issue) => issue.startsWith("missing parent ")))) {
    hierarchyIssues.push("missing parent");
  }

  return { rows, roots: roots.length, spanMs, issues: hierarchyIssues };
}
