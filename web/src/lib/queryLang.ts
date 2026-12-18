import type {
  Aggregation,
  QueryFilter,
  QuerySpec,
  Signal,
  WidgetForm,
  WidgetKind,
} from "./dashboards";
import {
  operationLabel,
  type MetricKind,
  type MetricMetadata,
  type MetricOperation,
} from "./metrics";

export const STANDARD_AGGS: Aggregation[] = [
  "avg",
  "sum",
  "min",
  "max",
  "count",
  "rate",
  "p50",
  "p95",
  "p99",
];

export const STRUCTURED_OPERATIONS: MetricOperation[] = [
  "gauge_level",
  "delta_total",
  "cumulative_increase",
  "throughput",
  "observation_count",
  "weighted_mean",
  "histogram_p50",
  "histogram_p95",
  "histogram_p99",
];

const METRIC_TYPES: MetricKind[] = [
  "gauge",
  "cumulative_counter",
  "delta_counter",
  "rate",
  "histogram",
  "exponential_histogram",
  "summary",
  "sum",
];

const RESERVED_FILTER_KEYS = new Set([
  "service",
  "service_name",
  "type",
  "metric_type",
  "unit",
  "metric_unit",
  "temporality",
  "aggregation_temporality",
  "monotonic",
]);

export interface ParsedWidgetQuery {
  signal: Signal;
  name: string;
  service: string;
  tags: Record<string, string>;
  metricType: MetricKind | "";
  unit: string | null;
  temporality: "" | "DELTA" | "CUMULATIVE";
  monotonic: "" | "true" | "false";
  filters: QueryFilter[];
  agg: Aggregation;
  operation: MetricOperation | "";
  groupBy: string;
}

export interface QueryParseError {
  message: string;
  start: number;
  end: number;
}

export type ParseQueryResult =
  | { ok: true; value: ParsedWidgetQuery }
  | { ok: false; error: QueryParseError };

type LexKind =
  | "eof"
  | "word"
  | "string"
  | "lbrace"
  | "rbrace"
  | "pipe"
  | "comma"
  | "eq"
  | "lparen"
  | "rparen";

interface LexToken {
  kind: LexKind;
  text: string;
  raw: string;
  start: number;
  end: number;
}

function isPunct(ch: string) {
  return (
    ch === "{" ||
    ch === "}" ||
    ch === "|" ||
    ch === "," ||
    ch === "=" ||
    ch === "(" ||
    ch === ")"
  );
}

function isSpace(ch: string) {
  return /\s/.test(ch);
}

function lexQuery(
  input: string,
): { tokens: LexToken[]; error?: QueryParseError } {
  const tokens: LexToken[] = [];
  let i = 0;
  while (i < input.length) {
    const ch = input[i];
    if (isSpace(ch)) {
      i += 1;
      continue;
    }
    if (ch === "{") {
      tokens.push({ kind: "lbrace", text: "{", raw: "{", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === "}") {
      tokens.push({ kind: "rbrace", text: "}", raw: "}", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === "|") {
      tokens.push({ kind: "pipe", text: "|", raw: "|", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === ",") {
      tokens.push({ kind: "comma", text: ",", raw: ",", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === "=") {
      tokens.push({ kind: "eq", text: "=", raw: "=", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === "(") {
      tokens.push({ kind: "lparen", text: "(", raw: "(", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === ")") {
      tokens.push({ kind: "rparen", text: ")", raw: ")", start: i, end: i + 1 });
      i += 1;
      continue;
    }
    if (ch === '"' || ch === "'") {
      const start = i;
      const quote = ch;
      i += 1;
      let text = "";
      let closed = false;
      while (i < input.length) {
        const cur = input[i];
        if (cur === quote) {
          i += 1;
          closed = true;
          break;
        }
        if (cur === "\\") {
          i += 1;
          if (i >= input.length) {
            return {
              tokens,
              error: {
                message: `Unterminated escape sequence at column ${start + 1}.`,
                start,
                end: input.length,
              },
            };
          }
          const esc = input[i];
          if (esc === "\\" || esc === '"' || esc === "'") text += esc;
          else if (esc === "n") text += "\n";
          else if (esc === "t") text += "\t";
          else if (esc === "r") text += "\r";
          else {
            return {
              tokens,
              error: {
                message: `Invalid escape sequence \\${esc} at column ${i}.`,
                start: i - 1,
                end: i + 1,
              },
            };
          }
          i += 1;
          continue;
        }
        text += cur;
        i += 1;
      }
      if (!closed) {
        return {
          tokens,
          error: {
            message: `Unterminated string starting at column ${start + 1}.`,
            start,
            end: input.length,
          },
        };
      }
      tokens.push({
        kind: "string",
        text,
        raw: input.slice(start, i),
        start,
        end: i,
      });
      continue;
    }
    const start = i;
    while (
      i < input.length &&
      !isSpace(input[i]) &&
      !isPunct(input[i]) &&
      input[i] !== '"' &&
      input[i] !== "'"
    ) {
      i += 1;
    }
    const raw = input.slice(start, i);
    tokens.push({ kind: "word", text: raw, raw, start, end: i });
  }
  tokens.push({
    kind: "eof",
    text: "",
    raw: "",
    start: input.length,
    end: input.length,
  });
  return { tokens };
}

function parseSignalKeyword(word: string): Signal | null {
  switch (word.toLowerCase()) {
    case "metric":
    case "metrics":
      return "metrics";
    case "span":
    case "spans":
      return "spans";
    case "log":
    case "logs":
      return "logs";
    default:
      return null;
  }
}

function isReservedFilterKey(key: string): boolean {
  const lower = key.toLowerCase();
  return (
    lower.startsWith("tag:") ||
    lower.startsWith("attr:") ||
    RESERVED_FILTER_KEYS.has(lower)
  );
}

export function parseWidgetQuery(input: string): ParseQueryResult {
  const lexed = lexQuery(input);
  if (lexed.error) return { ok: false, error: lexed.error };
  const tokens = lexed.tokens;
  let pos = 0;
  const peek = () => tokens[pos];
  const next = () => {
    const tok = tokens[pos];
    if (pos < tokens.length - 1) pos += 1;
    return tok;
  };
  const fail = (message: string, tok: LexToken = peek()): ParseQueryResult => ({
    ok: false,
    error: { message, start: tok.start, end: Math.max(tok.end, tok.start + 1) },
  });

  if (peek().kind === "eof") {
    return fail("Enter a metric or telemetry query.");
  }

  let signal: Signal = "metrics";
  const first = peek();
  if (first.kind === "word") {
    const maybeSignal = parseSignalKeyword(first.text);
    const second = tokens[pos + 1];
    if (
      maybeSignal &&
      (second.kind === "word" || second.kind === "string")
    ) {
      signal = maybeSignal;
      next();
    }
  }

  const nameTok = next();
  if (nameTok.kind !== "word" && nameTok.kind !== "string") {
    return fail(
      `Expected metric or telemetry name at column ${nameTok.start + 1}.`,
      nameTok,
    );
  }
  if (!nameTok.text) {
    return fail("Telemetry name cannot be empty.", nameTok);
  }

  const parsed: ParsedWidgetQuery = {
    signal,
    name: nameTok.text,
    service: "",
    tags: {},
    metricType: "",
    unit: null,
    temporality: "",
    monotonic: "",
    filters: [],
    agg: signal === "logs" ? "count" : "avg",
    operation: "",
    groupBy: "",
  };

  if (peek().kind === "lbrace") {
    next();
    let seenService = false;
    let seenType = false;
    let seenUnit = false;
    let seenTemporality = false;
    let seenMonotonic = false;

    while (true) {
      const tok = peek();
      if (tok.kind === "eof") {
        return fail("Unterminated '{' in filter block.", tok);
      }
      if (tok.kind === "rbrace") {
        next();
        break;
      }
      if (tok.kind !== "word" && tok.kind !== "string") {
        return fail(`Expected filter key at column ${tok.start + 1}.`, tok);
      }
      next();

      const eqTok = peek();
      if (eqTok.kind !== "eq") {
        return fail(
          `Expected '=' after filter key "${tok.text}" at column ${eqTok.start + 1}.`,
          eqTok,
        );
      }
      next();

      const valTok = peek();
      if (valTok.kind !== "word" && valTok.kind !== "string") {
        return fail(
          `Expected filter value for "${tok.text}" at column ${valTok.start + 1}.`,
          valTok,
        );
      }
      next();

      const key = tok.text;
      const val = valTok.text;
      const lower = key.toLowerCase();

      if (tok.kind === "word" && lower.startsWith("tag:")) {
        const axis = key.slice(4).trim().toLowerCase();
        if (!axis) {
          return fail(
            `Tag filter requires an axis after "tag:" at column ${tok.start + 1}.`,
            tok,
          );
        }
        if (Object.hasOwn(parsed.tags, axis)) {
          return fail(`Duplicate tag axis "${axis}" in query.`, tok);
        }
        parsed.tags[axis] = val;
      } else if (tok.kind === "word" && lower.startsWith("attr:")) {
        const attrKey = key.slice(5);
        if (!attrKey) {
          return fail(
            `Attribute filter requires a key after "attr:" at column ${tok.start + 1}.`,
            tok,
          );
        }
        parsed.filters.push({ key: attrKey, eq: val });
      } else if (
        tok.kind === "word" &&
        (lower === "service" || lower === "service_name")
      ) {
        if (seenService) return fail("Duplicate service filter in query.", tok);
        seenService = true;
        parsed.service = val;
      } else if (
        tok.kind === "word" &&
        (lower === "type" || lower === "metric_type")
      ) {
        if (seenType) return fail("Duplicate metric type filter in query.", tok);
        seenType = true;
        const normType = val.toLowerCase() as MetricKind;
        if (!METRIC_TYPES.includes(normType)) {
          return fail(`Invalid metric type "${val}".`, valTok);
        }
        parsed.metricType = normType;
      } else if (
        tok.kind === "word" &&
        (lower === "unit" || lower === "metric_unit")
      ) {
        if (seenUnit) return fail("Duplicate unit filter in query.", tok);
        seenUnit = true;
        parsed.unit = val;
      } else if (
        tok.kind === "word" &&
        (lower === "temporality" || lower === "aggregation_temporality")
      ) {
        if (seenTemporality) {
          return fail("Duplicate temporality filter in query.", tok);
        }
        seenTemporality = true;
        const upper = val.toUpperCase();
        if (upper !== "DELTA" && upper !== "CUMULATIVE") {
          return fail(`Temporality must be DELTA or CUMULATIVE, got "${val}".`, valTok);
        }
        parsed.temporality = upper;
      } else if (tok.kind === "word" && lower === "monotonic") {
        if (seenMonotonic) {
          return fail("Duplicate monotonic filter in query.", tok);
        }
        seenMonotonic = true;
        const boolVal = val.toLowerCase();
        if (boolVal !== "true" && boolVal !== "false") {
          return fail(`monotonic must be true or false, got "${val}".`, valTok);
        }
        parsed.monotonic = boolVal;
      } else {
        parsed.filters.push({ key, eq: val });
      }

      if (peek().kind === "comma") {
        next();
        if (peek().kind === "comma") {
          return fail(
            `Unexpected ',' at column ${peek().start + 1}.`,
            peek(),
          );
        }
      }
    }
  }

  if (peek().kind === "pipe") {
    next();
    const verbTok = peek();
    if (verbTok.kind !== "word") {
      return fail(
        `Expected aggregation or metric operation after '|' at column ${verbTok.start + 1}.`,
        verbTok,
      );
    }
    next();
    const verb = verbTok.text.toLowerCase();
    if (
      verb === "avg" ||
      verb === "sum" ||
      verb === "min" ||
      verb === "max" ||
      verb === "count" ||
      verb === "rate"
    ) {
      parsed.agg = verb;
      parsed.operation = "";
    } else if (verb === "p50" || verb === "p95" || verb === "p99") {
      if (parsed.signal === "metrics") {
        parsed.operation = `histogram_${verb}` as MetricOperation;
      } else {
        parsed.agg = verb;
      }
    } else if ((STRUCTURED_OPERATIONS as string[]).includes(verb)) {
      parsed.operation = verb as MetricOperation;
    } else {
      return fail(`Unknown aggregation or operation "${verbTok.text}".`, verbTok);
    }

    if (peek().kind === "word" && peek().text.toLowerCase() === "by") {
      next();
      let paren = false;
      if (peek().kind === "lparen") {
        paren = true;
        next();
      }
      const grpTok = peek();
      if (grpTok.kind !== "word" && grpTok.kind !== "string") {
        return fail(
          `Expected grouping field after "by" at column ${grpTok.start + 1}.`,
          grpTok,
        );
      }
      next();
      const raw = grpTok.text;
      const lower = raw.toLowerCase();
      if (grpTok.kind === "word" && (lower === "service" || lower === "service_name")) {
        parsed.groupBy = "service_name";
      } else if (grpTok.kind === "word" && lower.startsWith("tag:")) {
        const axis = raw.slice(4).trim();
        if (!axis) {
          return fail(
            `Grouping tag requires an axis after "tag:" at column ${grpTok.start + 1}.`,
            grpTok,
          );
        }
        parsed.groupBy = `tag:${axis}`;
      } else if (grpTok.kind === "word" && lower.startsWith("attr:")) {
        const attrKey = raw.slice(5);
        if (!attrKey) {
          return fail(
            `Grouping attribute requires a key after "attr:" at column ${grpTok.start + 1}.`,
            grpTok,
          );
        }
        parsed.groupBy = attrKey;
      } else {
        parsed.groupBy = raw;
      }
      if (paren) {
        if (peek().kind !== "rparen") {
          return fail(
            `Expected ')' after grouping field at column ${peek().start + 1}.`,
            peek(),
          );
        }
        next();
      }
    }
  }

  if (peek().kind !== "eof") {
    const extra = peek();
    return fail(
      `Unexpected token "${extra.text}" at column ${extra.start + 1}.`,
      extra,
    );
  }

  return { ok: true, value: parsed };
}

function formatQLValue(value: string): string {
  if (!value) return '""';
  let needsQuote = false;
  for (const ch of value) {
    if (isSpace(ch) || isPunct(ch) || ch === '"' || ch === "'" || ch === "\\") {
      needsQuote = true;
      break;
    }
  }
  if (!needsQuote) return value;
  let out = '"';
  for (const ch of value) {
    if (ch === "\\" || ch === '"') out += `\\${ch}`;
    else if (ch === "\n") out += "\\n";
    else if (ch === "\t") out += "\\t";
    else if (ch === "\r") out += "\\r";
    else out += ch;
  }
  return `${out}"`;
}

export function formatWidgetQuery(
  source: WidgetForm | QuerySpec | ParsedWidgetQuery,
): string {
  const signal: Signal = source.signal || "metrics";
  const name = source.name.trim();
  if (!name) return "";

  let out = "";
  if (signal === "spans") out += "spans ";
  else if (signal === "logs") out += "logs ";
  else if (parseSignalKeyword(name)) out += "metric ";

  out += formatQLValue(name);

  const service = source.service ?? "";
  const tags = source.tags ?? {};
  const isSpec = !("groupBy" in source);
  const spec = isSpec ? (source as QuerySpec) : null;
  const form = isSpec ? null : (source as WidgetForm | ParsedWidgetQuery);
  const metricType = form ? (form.metricType ?? "") : (spec!.metric_type ?? spec!.type ?? "");
  const temporality = form
    ? (form.temporality ?? "")
    : (spec!.aggregation_temporality ?? spec!.temporality ?? "");
  const unit = form
    ? (form.unit ?? null)
    : spec!.unit !== undefined
      ? spec!.unit
      : (spec!.metric_unit ?? null);
  const monotonic = form
    ? (form.monotonic ?? "")
    : spec!.monotonic !== undefined
      ? String(spec!.monotonic)
      : "";
  const filters = (source.filters ?? []).filter((f) => f.key.trim() !== "");

  const parts: string[] = [];
  if (service) parts.push(`service=${formatQLValue(service)}`);
  for (const axis of Object.keys(tags).sort()) {
    if (tags[axis]) parts.push(`tag:${axis}=${formatQLValue(tags[axis])}`);
  }
  if (metricType) parts.push(`type=${formatQLValue(metricType)}`);
  if (temporality) parts.push(`temporality=${formatQLValue(temporality)}`);
  if (unit !== null) parts.push(`unit=${formatQLValue(unit)}`);
  if (monotonic) parts.push(`monotonic=${monotonic}`);
  for (const f of filters) {
    const key = isReservedFilterKey(f.key)
      ? `attr:${f.key}`
      : formatQLValue(f.key);
    parts.push(`${key}=${formatQLValue(f.eq)}`);
  }
  if (parts.length > 0) {
    out += `{${parts.join(", ")}}`;
  }

  const operation = source.operation ?? "";
  const agg = source.agg ?? "";
  const verb = operation || agg;
  const groupBy =
    "groupBy" in source ? source.groupBy : (source.group_by ?? "");

  if (verb) {
    out += ` | ${verb}`;
    if (groupBy) {
      out += " by ";
      if (groupBy === "service_name") out += "service";
      else if (groupBy.startsWith("tag:")) out += groupBy;
      else if (
        groupBy.toLowerCase() === "service" ||
        groupBy.toLowerCase().startsWith("attr:")
      ) {
        out += `attr:${formatQLValue(groupBy)}`;
      } else {
        out += formatQLValue(groupBy);
      }
    }
  }

  return out;
}

export function applyParsedQueryToForm(
  form: WidgetForm,
  parsed: ParsedWidgetQuery,
): WidgetForm {
  return {
    ...form,
    signal: parsed.signal,
    name: parsed.name,
    service: parsed.service,
    tags: parsed.tags,
    metricType: parsed.metricType,
    unit: parsed.unit,
    temporality: parsed.temporality,
    monotonic: parsed.monotonic,
    filters: parsed.filters.length > 0 ? parsed.filters : [{ key: "", eq: "" }],
    agg: parsed.agg,
    operation: parsed.operation,
    groupBy: parsed.groupBy,
  };
}

export type MetricResolution =
  | { status: "complete"; metric: MetricMetadata | null }
  | { status: "resolved"; metric: MetricMetadata }
  | { status: "ambiguous"; candidates: MetricMetadata[] }
  | { status: "unresolved" };

function matchesMetricQualifiers(
  parsed: ParsedWidgetQuery,
  metric: MetricMetadata,
): boolean {
  if (metric.name !== parsed.name) return false;
  if (parsed.metricType) {
    const matchesKind = metric.kind === parsed.metricType;
    const matchesRaw = metric.type === parsed.metricType;
    if (!matchesKind && !matchesRaw) return false;
  }
  if (parsed.unit !== null && metric.unit !== parsed.unit) return false;
  if (parsed.temporality && (metric.temporality ?? "") !== parsed.temporality) {
    return false;
  }
  if (
    parsed.service &&
    metric.services.length > 0 &&
    !metric.services.includes(parsed.service)
  ) {
    return false;
  }
  return true;
}

export function needsMetricQualifiers(parsed: ParsedWidgetQuery): boolean {
  if (parsed.signal !== "metrics" || !parsed.operation) return false;
  if (!parsed.metricType || parsed.unit === null) return true;
  if (
    (parsed.metricType === "histogram" ||
      parsed.metricType === "exponential_histogram") &&
    !parsed.temporality
  ) {
    return true;
  }
  return false;
}

export function resolveStructuredMetric(
  parsed: ParsedWidgetQuery,
  discovered: MetricMetadata[],
): MetricResolution {
  if (parsed.signal !== "metrics" || !parsed.operation) {
    return { status: "complete", metric: null };
  }
  const candidates = discovered.filter(
    (m) =>
      matchesMetricQualifiers(parsed, m) &&
      m.valid_operations.includes(parsed.operation as MetricOperation),
  );
  if (!needsMetricQualifiers(parsed)) {
    return { status: "complete", metric: candidates[0] ?? null };
  }
  if (candidates.length === 1) {
    return { status: "resolved", metric: candidates[0] };
  }
  if (candidates.length > 1) {
    return { status: "ambiguous", candidates };
  }
  return { status: "unresolved" };
}

export function applyResolvedMetricToParsed(
  parsed: ParsedWidgetQuery,
  metric: MetricMetadata,
): ParsedWidgetQuery {
  return {
    ...parsed,
    metricType: parsed.metricType || metric.kind,
    unit: parsed.unit !== null ? parsed.unit : metric.unit,
    temporality:
      parsed.temporality ||
      ((metric.temporality === "DELTA" || metric.temporality === "CUMULATIVE"
        ? metric.temporality
        : "") as "" | "DELTA" | "CUMULATIVE"),
  };
}

export type QueryTokenKind =
  | "signal"
  | "metric"
  | "brace"
  | "pipe"
  | "operator"
  | "tagAxis"
  | "qualifier"
  | "attribute"
  | "value"
  | "verb"
  | "keyword"
  | "error";

export interface QueryHighlightToken {
  start: number;
  end: number;
  kind: QueryTokenKind;
}

export function tokenizeWidgetQuery(input: string): QueryHighlightToken[] {
  const out: QueryHighlightToken[] = [];
  const lexed = lexQuery(input);
  const tokens = lexed.tokens;
  let pos = 0;

  if (tokens.length > 1) {
    const first = tokens[0];
    const second = tokens[1];
    let signal: Signal = "metrics";
    if (
      first.kind === "word" &&
      parseSignalKeyword(first.text) &&
      (second.kind === "word" || second.kind === "string")
    ) {
      signal = parseSignalKeyword(first.text)!;
      out.push({ start: first.start, end: first.end, kind: "signal" });
      pos = 1;
    }

    const nameTok = tokens[pos];
    if (nameTok && (nameTok.kind === "word" || nameTok.kind === "string")) {
      out.push({ start: nameTok.start, end: nameTok.end, kind: "metric" });
      pos += 1;
    }

    if (tokens[pos]?.kind === "lbrace") {
      out.push({
        start: tokens[pos].start,
        end: tokens[pos].end,
        kind: "brace",
      });
      pos += 1;
      while (tokens[pos] && tokens[pos].kind !== "eof") {
        const tok = tokens[pos];
        if (tok.kind === "rbrace") {
          out.push({ start: tok.start, end: tok.end, kind: "brace" });
          pos += 1;
          break;
        }
        if (tok.kind === "comma") {
          out.push({ start: tok.start, end: tok.end, kind: "operator" });
          pos += 1;
          continue;
        }
        if (tok.kind === "word" || tok.kind === "string") {
          const lower = tok.text.toLowerCase();
          const kind: QueryTokenKind =
            tok.kind === "word" && lower.startsWith("tag:")
              ? "tagAxis"
              : tok.kind === "word" && RESERVED_FILTER_KEYS.has(lower)
                ? "qualifier"
                : "attribute";
          out.push({ start: tok.start, end: tok.end, kind });
          pos += 1;
          if (tokens[pos]?.kind === "eq") {
            out.push({
              start: tokens[pos].start,
              end: tokens[pos].end,
              kind: "operator",
            });
            pos += 1;
            const valTok = tokens[pos];
            if (valTok && (valTok.kind === "word" || valTok.kind === "string")) {
              out.push({
                start: valTok.start,
                end: valTok.end,
                kind: "value",
              });
              pos += 1;
            }
          }
          continue;
        }
        out.push({ start: tok.start, end: tok.end, kind: "error" });
        pos += 1;
      }
    }

    if (tokens[pos]?.kind === "pipe") {
      out.push({
        start: tokens[pos].start,
        end: tokens[pos].end,
        kind: "pipe",
      });
      pos += 1;
      const verbTok = tokens[pos];
      if (verbTok && verbTok.kind === "word") {
        const lower = verbTok.text.toLowerCase();
        const validVerb =
          (STANDARD_AGGS as string[]).includes(lower) ||
          (STRUCTURED_OPERATIONS as string[]).includes(lower);
        out.push({
          start: verbTok.start,
          end: verbTok.end,
          kind: validVerb ? "verb" : "error",
        });
        pos += 1;
        if (
          tokens[pos]?.kind === "word" &&
          tokens[pos].text.toLowerCase() === "by"
        ) {
          out.push({
            start: tokens[pos].start,
            end: tokens[pos].end,
            kind: "keyword",
          });
          pos += 1;
          if (tokens[pos]?.kind === "lparen") {
            out.push({
              start: tokens[pos].start,
              end: tokens[pos].end,
              kind: "brace",
            });
            pos += 1;
          }
          const grpTok = tokens[pos];
          if (grpTok && (grpTok.kind === "word" || grpTok.kind === "string")) {
            const grpLower = grpTok.text.toLowerCase();
            const grpKind: QueryTokenKind =
              grpTok.kind === "word" && grpLower.startsWith("tag:")
                ? "tagAxis"
                : grpTok.kind === "word" &&
                    (grpLower === "service" || grpLower === "service_name")
                  ? "qualifier"
                  : "attribute";
            out.push({ start: grpTok.start, end: grpTok.end, kind: grpKind });
            pos += 1;
          }
          if (tokens[pos]?.kind === "rparen") {
            out.push({
              start: tokens[pos].start,
              end: tokens[pos].end,
              kind: "brace",
            });
            pos += 1;
          }
        }
      }
      void signal;
    }

    while (tokens[pos] && tokens[pos].kind !== "eof") {
      out.push({
        start: tokens[pos].start,
        end: tokens[pos].end,
        kind: "error",
      });
      pos += 1;
    }
  }

  if (lexed.error) {
    out.push({
      start: lexed.error.start,
      end: lexed.error.end,
      kind: "error",
    });
  }
  return out;
}

export interface CompletionItem {
  label: string;
  insertText: string;
  detail?: string;
  kind:
    | "signal"
    | "metric"
    | "tag"
    | "qualifier"
    | "attribute"
    | "value"
    | "agg"
    | "operation"
    | "keyword"
    | "group";
}

export interface QueryCompletionContext {
  discoveredMetrics: MetricMetadata[];
  names: string[];
  attributes: string[];
  axes: Record<string, string[]>;
  widgetKind: WidgetKind;
}

export interface CompletionResult {
  replaceStart: number;
  replaceEnd: number;
  items: CompletionItem[];
  matchedMetric?: MetricMetadata;
}

function fuzzyWordsMatch(name: string, query: string): boolean {
  const words = query
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean);
  if (words.length === 0) return true;
  const target = name.toLowerCase();
  return words.every((w) => target.includes(w));
}

function rankNameMatch(name: string, needle: string): number {
  const q = needle.trim().toLowerCase();
  if (!q) return 3;
  const target = name.toLowerCase();
  if (target === q) return 0;
  if (target.startsWith(q)) return 1;
  const firstWord = q.split(/\s+/)[0] ?? q;
  if (
    target.startsWith(firstWord) ||
    target.includes(`.${firstWord}`) ||
    target.includes(`_${firstWord}`) ||
    target.includes(`-${firstWord}`) ||
    target.includes(`/${firstWord}`)
  ) {
    return 2;
  }
  return 3;
}

export function detectQuerySignal(input: string): Signal {
  const lexed = lexQuery(input);
  const tokens = lexed.tokens;
  const first = tokens[0];
  if (!first || first.kind !== "word") return "metrics";
  const sig = parseSignalKeyword(first.text);
  if (!sig) return "metrics";
  const second = tokens[1];
  if (second && (second.kind === "word" || second.kind === "string")) {
    return sig;
  }
  if (
    (!second || second.kind === "eof") &&
    first.end < input.length &&
    isSpace(input[first.end])
  ) {
    return sig;
  }
  return "metrics";
}

export function detectQueryContextForFetch(
  input: string,
  cursor: number,
): { signal: Signal; nameSearch: string; activeName: string } {
  const signal = detectQuerySignal(input);
  const fullTokens = lexQuery(input).tokens.slice(0, -1);
  let fullIdx = 0;
  if (
    fullTokens[0]?.kind === "word" &&
    parseSignalKeyword(fullTokens[0].text) &&
    (fullTokens.length > 1 ||
      (fullTokens[0].end < input.length && isSpace(input[fullTokens[0].end])))
  ) {
    fullIdx = 1;
  }
  const nameTok = fullTokens[fullIdx];
  const nextTok = fullTokens[fullIdx + 1];
  const activeName =
    nameTok &&
    (nameTok.kind === "word" || nameTok.kind === "string") &&
    (nextTok?.kind === "lbrace" || nextTok?.kind === "pipe")
      ? nameTok.text
      : "";

  const before = input.slice(0, cursor);
  const beforeTokens = lexQuery(before).tokens.slice(0, -1);
  let beforeIdx = 0;
  if (
    beforeTokens[0]?.kind === "word" &&
    parseSignalKeyword(beforeTokens[0].text) &&
    (beforeTokens.length > 1 ||
      (beforeTokens[0].end < before.length && isSpace(before[beforeTokens[0].end])))
  ) {
    beforeIdx = 1;
  }
  const hasBraceOrPipe = beforeTokens
    .slice(beforeIdx)
    .some((t) => t.kind === "lbrace" || t.kind === "pipe");
  if (hasBraceOrPipe) {
    return { signal, nameSearch: "", activeName };
  }
  const nameStart =
    beforeTokens[beforeIdx]?.start ?? cursor;
  const rawSlice = before.slice(nameStart, cursor).replace(/^['"]/, "").trim();
  return { signal, nameSearch: rawSlice, activeName };
}

function findTokenPrefix(
  input: string,
  cursor: number,
  stopAt: (ch: string) => boolean,
): { start: number; text: string } {
  let start = cursor;
  while (start > 0 && !stopAt(input[start - 1])) {
    start -= 1;
  }
  return { start, text: input.slice(start, cursor) };
}

export function getQueryCompletions(
  input: string,
  cursor: number,
  ctx: QueryCompletionContext,
): CompletionResult {
  const before = input.slice(0, cursor);
  const lexed = lexQuery(before);
  const tokens = lexed.tokens.slice(0, -1); // exclude eof

  // Inspect structural position from tokens before cursor.
  let signal: Signal = "metrics";
  let idx = 0;
  if (
    tokens[0]?.kind === "word" &&
    parseSignalKeyword(tokens[0].text) &&
    (tokens.length > 1 || isSpace(before[before.length - 1] ?? ""))
  ) {
    signal = parseSignalKeyword(tokens[0].text)!;
    idx = 1;
  }

  const nameTok = tokens[idx];
  const metricCandidates = nameTok
    ? ctx.discoveredMetrics.filter((m) => m.name === nameTok.text)
    : [];
  const uniqueMetric =
    metricCandidates.length === 1 ? metricCandidates[0] : undefined;

  // Check if cursor is inside an unclosed `{ ... }` block.
  let lbraceIdx = -1;
  let rbraceAfter = -1;
  for (let i = idx; i < tokens.length; i += 1) {
    if (tokens[i].kind === "lbrace") lbraceIdx = i;
    if (tokens[i].kind === "rbrace") rbraceAfter = i;
  }
  const inBraces = lbraceIdx !== -1 && rbraceAfter < lbraceIdx;

  // Check if cursor is after `|`.
  let pipeIdx = -1;
  for (let i = idx; i < tokens.length; i += 1) {
    if (tokens[i].kind === "pipe") pipeIdx = i;
  }
  const inPipe = pipeIdx !== -1 && !inBraces;

  // 1. Inside `{ ... }`
  if (inBraces) {
    const insideTokens = tokens.slice(lbraceIdx + 1);
    const endsWithSpaceOrDelim =
      before.length > 0 &&
      (isSpace(before[before.length - 1]) ||
        before[before.length - 1] === "{" ||
        before[before.length - 1] === "," ||
        before[before.length - 1] === "=");

    // Determine whether we are editing a value (after `=`) or a key.
    let eqPos = -1;
    for (let i = insideTokens.length - 1; i >= 0; i -= 1) {
      if (insideTokens[i].kind === "eq") {
        eqPos = i;
        break;
      }
    }
    const lastTok = insideTokens[insideTokens.length - 1];
    const inValue =
      eqPos !== -1 &&
      (eqPos === insideTokens.length - 1 ||
        (eqPos === insideTokens.length - 2 && !endsWithSpaceOrDelim));

    if (inValue && eqPos >= 1) {
      const keyTok = insideTokens[eqPos - 1];
      const keyText = keyTok.text;
      const lowerKey = keyText.toLowerCase();
      const prefixInfo = findTokenPrefix(
        input,
        cursor,
        (ch) => ch === "=" || ch === "," || ch === "{" || isSpace(ch),
      );
      const rawPrefix = prefixInfo.text.replace(/^['"]/, "").toLowerCase();
      let values: string[] = [];
      if (lowerKey.startsWith("tag:")) {
        const axis = keyText.slice(4).toLowerCase();
        values = ctx.axes[axis] ?? [];
      } else if (lowerKey === "service" || lowerKey === "service_name") {
        values = Array.from(
          new Set(metricCandidates.flatMap((m) => m.services)),
        ).sort();
      } else if (lowerKey === "type" || lowerKey === "metric_type") {
        values = METRIC_TYPES;
      } else if (
        lowerKey === "temporality" ||
        lowerKey === "aggregation_temporality"
      ) {
        values = ["DELTA", "CUMULATIVE"];
      } else if (lowerKey === "monotonic") {
        values = ["true", "false"];
      } else if (lowerKey === "unit" || lowerKey === "metric_unit") {
        values = Array.from(new Set(metricCandidates.map((m) => m.unit)));
      } else {
        values = Array.from(
          new Set(
            metricCandidates.flatMap(
              (m) => m.dimension_values?.[keyText] ?? [],
            ),
          ),
        ).sort();
      }
      const items: CompletionItem[] = values
        .filter((v) => v.toLowerCase().includes(rawPrefix))
        .map((v) => ({
          label: v === "" ? '"" (unitless)' : v,
          insertText: formatQLValue(v),
          kind: "value" as const,
        }));
      return {
        replaceStart: prefixInfo.start,
        replaceEnd: cursor,
        items,
        matchedMetric: uniqueMetric,
      };
    }

    // Filter key completion
    const prefixInfo =
      lastTok && !endsWithSpaceOrDelim && lastTok.kind === "word"
        ? { start: lastTok.start, text: lastTok.text }
        : { start: cursor, text: "" };
    const needle = prefixInfo.text.toLowerCase();
    const keyItems: CompletionItem[] = [];
    for (const axis of Object.keys(ctx.axes).sort()) {
      keyItems.push({
        label: `tag:${axis}`,
        insertText: `tag:${axis}=`,
        detail: "service tag",
        kind: "tag",
      });
    }
    if (signal === "metrics") {
      keyItems.push(
        { label: "service", insertText: "service=", detail: "service name", kind: "qualifier" },
        { label: "type", insertText: "type=", detail: "metric kind", kind: "qualifier" },
        { label: "unit", insertText: "unit=", detail: "metric unit", kind: "qualifier" },
        { label: "temporality", insertText: "temporality=", detail: "DELTA / CUMULATIVE", kind: "qualifier" },
        { label: "monotonic", insertText: "monotonic=", detail: "true / false", kind: "qualifier" },
      );
    }
    const attrKeys = Array.from(
      new Set([
        ...metricCandidates.flatMap((m) => m.dimension_keys ?? []),
        ...ctx.attributes,
      ]),
    ).sort();
    for (const attr of attrKeys) {
      keyItems.push({
        label: attr,
        insertText: `${isReservedFilterKey(attr) ? `attr:${attr}` : attr}=`,
        detail: "attribute",
        kind: "attribute",
      });
    }
    return {
      replaceStart: prefixInfo.start,
      replaceEnd: cursor,
      items: keyItems
        .filter((item) => item.label.toLowerCase().includes(needle))
        .slice(0, 20),
      matchedMetric: uniqueMetric,
    };
  }

  // 2. After `|`
  if (inPipe) {
    const afterPipe = tokens.slice(pipeIdx + 1);
    const trailingSpace = before.length > 0 && isSpace(before[before.length - 1]);

    // After `by ...`
    const byPos = afterPipe.findIndex(
      (t) => t.kind === "word" && t.text.toLowerCase() === "by",
    );
    if (byPos !== -1) {
      if (ctx.widgetKind === "stat") {
        return { replaceStart: cursor, replaceEnd: cursor, items: [] };
      }
      const last = afterPipe[afterPipe.length - 1];
      const prefixInfo =
        !trailingSpace && last && last.kind === "word" && last !== afterPipe[byPos]
          ? { start: last.start, text: last.text }
          : { start: cursor, text: "" };
      const needle = prefixInfo.text.toLowerCase();
      const groupItems: CompletionItem[] = [
        { label: "service", insertText: "service", detail: "service_name", kind: "group" },
      ];
      for (const axis of Object.keys(ctx.axes).sort()) {
        groupItems.push({
          label: `tag:${axis}`,
          insertText: `tag:${axis}`,
          detail: "service tag",
          kind: "tag",
        });
      }
      const attrKeys = Array.from(
        new Set([
          ...metricCandidates.flatMap((m) => m.dimension_keys ?? []),
          ...ctx.attributes,
        ]),
      ).sort();
      for (const attr of attrKeys) {
        groupItems.push({
          label: attr,
          insertText:
            attr.toLowerCase() === "service" || attr.toLowerCase().startsWith("attr:")
              ? `attr:${attr}`
              : formatQLValue(attr),
          detail: "attribute",
          kind: "attribute",
        });
      }
      return {
        replaceStart: prefixInfo.start,
        replaceEnd: cursor,
        items: groupItems
          .filter((item) => item.label.toLowerCase().includes(needle))
          .slice(0, 20),
        matchedMetric: uniqueMetric,
      };
    }

    // After `| <verb> ` -> suggest `by`
    if (
      afterPipe.length === 1 &&
      trailingSpace &&
      ctx.widgetKind !== "stat"
    ) {
      return {
        replaceStart: cursor,
        replaceEnd: cursor,
        items: [
          {
            label: "by",
            insertText: "by ",
            detail: "group by tag, service, or attribute",
            kind: "keyword",
          },
        ],
        matchedMetric: uniqueMetric,
      };
    }

    // Verb completion right after `|`
    if (afterPipe.length === 0 || (afterPipe.length === 1 && !trailingSpace)) {
      const verbTok = afterPipe[0];
      const prefixInfo = verbTok
        ? { start: verbTok.start, text: verbTok.text }
        : { start: cursor, text: "" };
      const needle = prefixInfo.text.toLowerCase();
      const verbItems: CompletionItem[] = [];

      if (signal === "metrics") {
        const validSet = new Set(
          metricCandidates.flatMap((m) => m.valid_operations),
        );
        const orderedOps = [
          ...STRUCTURED_OPERATIONS.filter((op) => validSet.has(op)),
          ...STRUCTURED_OPERATIONS.filter((op) => !validSet.has(op)),
        ];
        for (const op of orderedOps) {
          verbItems.push({
            label: op,
            insertText: op,
            detail: validSet.has(op)
              ? `${operationLabel(op)} (recommended)`
              : operationLabel(op),
            kind: "operation",
          });
        }
        for (const agg of ["avg", "sum", "min", "max", "count", "rate"] as Aggregation[]) {
          verbItems.push({
            label: agg,
            insertText: agg,
            detail: "standard",
            kind: "agg",
          });
        }
      } else if (signal === "spans") {
        for (const agg of STANDARD_AGGS) {
          verbItems.push({ label: agg, insertText: agg, detail: "span", kind: "agg" });
        }
      } else {
        for (const agg of ["count", "rate"] as Aggregation[]) {
          verbItems.push({ label: agg, insertText: agg, detail: "log", kind: "agg" });
        }
      }
      return {
        replaceStart: prefixInfo.start,
        replaceEnd: cursor,
        items: verbItems.filter((v) => v.label.toLowerCase().includes(needle)),
        matchedMetric: uniqueMetric,
      };
    }

    return { replaceStart: cursor, replaceEnd: cursor, items: [] };
  }

  // 3. Name / signal position (before `{` or `|`)
  const trailingSpace = before.length > 0 && isSpace(before[before.length - 1]);
  const nameTokens = tokens.slice(idx);
  const knownNames = new Set<string>([
    ...ctx.discoveredMetrics.map((m) => m.name),
    ...ctx.names,
  ]);

  if (
    nameTokens.length === 1 &&
    (nameTokens[0].kind === "word" || nameTokens[0].kind === "string") &&
    trailingSpace &&
    knownNames.has(nameTokens[0].text)
  ) {
    return {
      replaceStart: cursor,
      replaceEnd: cursor,
      items: [
        {
          label: "{",
          insertText: "{",
          detail: "filter by tag, service, or attribute",
          kind: "keyword",
        },
        {
          label: "|",
          insertText: "| ",
          detail: "aggregate or apply operation",
          kind: "keyword",
        },
      ],
      matchedMetric: uniqueMetric,
    };
  }

  const nameStart = nameTokens[0] ? nameTokens[0].start : cursor;
  const rawNameSlice = before.slice(nameStart, cursor);
  const needle = rawNameSlice.replace(/^['"]/, "");
  const nameItems: CompletionItem[] = [];

  if (signal === "metrics") {
    const seenNames = new Set<string>();
    for (const m of ctx.discoveredMetrics) {
      if (!fuzzyWordsMatch(m.name, needle)) continue;
      if (seenNames.has(m.name)) continue;
      seenNames.add(m.name);
      nameItems.push({
        label: m.name,
        insertText: formatQLValue(m.name),
        detail: `${m.kind}${m.unit ? ` · ${m.unit}` : ""}`,
        kind: "metric",
      });
    }
    for (const n of ctx.names) {
      if (seenNames.has(n) || !fuzzyWordsMatch(n, needle)) continue;
      seenNames.add(n);
      nameItems.push({
        label: n,
        insertText: formatQLValue(n),
        kind: "metric",
      });
    }
  } else {
    for (const n of ctx.names) {
      if (!fuzzyWordsMatch(n, needle)) continue;
      nameItems.push({
        label: n,
        insertText: formatQLValue(n),
        detail: signal,
        kind: "metric",
      });
    }
  }

  nameItems.sort((a, b) => {
    const rankDiff = rankNameMatch(a.label, needle) - rankNameMatch(b.label, needle);
    return rankDiff !== 0 ? rankDiff : a.label.localeCompare(b.label);
  });

  const signalItems: CompletionItem[] = [];
  if (idx === 0) {
    const trimmedNeedle = needle.trim().toLowerCase();
    for (const sig of ["metric ", "spans ", "logs "]) {
      const kw = sig.trim();
      if (!trimmedNeedle || (!/\s/.test(trimmedNeedle) && kw.startsWith(trimmedNeedle))) {
        signalItems.push({
          label: kw,
          insertText: sig,
          detail: "signal",
          kind: "signal",
        });
      }
    }
  }

  return {
    replaceStart: nameStart,
    replaceEnd: cursor,
    items: [...nameItems, ...signalItems].slice(0, 25),
  };
}

export function applyQueryCompletion(
  input: string,
  replaceStart: number,
  replaceEnd: number,
  item: CompletionItem,
  matchedMetric?: MetricMetadata,
): { text: string; cursor: number } {
  let nextText =
    input.slice(0, replaceStart) + item.insertText + input.slice(replaceEnd);
  let nextCursor = replaceStart + item.insertText.length;

  if (item.kind === "operation" && matchedMetric) {
    const parsed = parseWidgetQuery(nextText);
    if (parsed.ok && needsMetricQualifiers(parsed.value)) {
      const enriched = applyResolvedMetricToParsed(parsed.value, matchedMetric);
      const formatted = formatWidgetQuery(enriched);
      nextText = formatted;
      nextCursor = formatted.length;
    }
  }

  return { text: nextText, cursor: nextCursor };
}
