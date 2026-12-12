import type { MetricMetadata } from "./metrics";

/**
 * Client side of the fuzzy metric-name search contract (see docs/metrics-api.md).
 * The server filters; these helpers only rank and highlight what it returned.
 */

const SEGMENT_BOUNDARIES = new Set([".", "_", "-", "/", ":"]);

/** Trim, lowercase, split on whitespace runs, and drop empty and duplicate tokens. */
export function searchTokens(raw: string): string[] {
  const tokens: string[] = [];
  const seen = new Set<string>();
  for (const token of raw.trim().toLowerCase().split(/\s+/)) {
    if (!token || seen.has(token)) continue;
    seen.add(token);
    tokens.push(token);
  }
  return tokens;
}

function occurrenceScore(name: string, index: number): number {
  if (index === 0) return 3;
  return SEGMENT_BOUNDARIES.has(name[index - 1]) ? 2 : 1;
}

/** Best (highest-scoring) occurrence of `token` in the lowercased `name`, or 0. */
function bestTokenScore(name: string, token: string): number {
  let best = 0;
  for (let at = name.indexOf(token); at !== -1; at = name.indexOf(token, at + 1)) {
    best = Math.max(best, occurrenceScore(name, at));
    if (best === 3) break;
  }
  return best;
}

/** True when the tokens can be found one after another, in query order. */
function occursInQueryOrder(name: string, tokens: string[]): boolean {
  let from = 0;
  for (const token of tokens) {
    const at = name.indexOf(token, from);
    if (at === -1) return false;
    from = at + token.length;
  }
  return true;
}

export function metricSearchScore(name: string, tokens: string[]): number {
  const lowered = name.toLowerCase();
  let score = 0;
  for (const token of tokens) score += bestTokenScore(lowered, token);
  if (tokens.length > 0 && occursInQueryOrder(lowered, tokens)) score += 1;
  return score;
}

/**
 * Stable relevance sort. Higher score first, then shorter name, then name.
 * With no tokens the input order (the server's lexicographic order) is kept.
 */
export function rankMetrics(metrics: MetricMetadata[], tokens: string[]): MetricMetadata[] {
  if (tokens.length === 0) return metrics;
  return metrics
    .map((metric, index) => ({ metric, index, score: metricSearchScore(metric.name, tokens) }))
    .sort((a, b) => {
      if (a.score !== b.score) return b.score - a.score;
      if (a.metric.name.length !== b.metric.name.length) {
        return a.metric.name.length - b.metric.name.length;
      }
      if (a.metric.name !== b.metric.name) return a.metric.name < b.metric.name ? -1 : 1;
      return a.index - b.index;
    })
    .map((entry) => entry.metric);
}

/** Merged, non-overlapping, case-insensitive `[start, end)` ranges matched by any token. */
export function highlightRanges(name: string, tokens: string[]): Array<[number, number]> {
  const lowered = name.toLowerCase();
  const found: Array<[number, number]> = [];
  for (const token of tokens) {
    if (!token) continue;
    for (let at = lowered.indexOf(token); at !== -1; at = lowered.indexOf(token, at + 1)) {
      found.push([at, at + token.length]);
    }
  }
  found.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  const merged: Array<[number, number]> = [];
  for (const [start, end] of found) {
    const last = merged[merged.length - 1];
    if (last && start <= last[1]) last[1] = Math.max(last[1], end);
    else merged.push([start, end]);
  }
  return merged;
}
