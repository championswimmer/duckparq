#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT_DIR/design/tokens.css"

TARGETS=(
  "$ROOT_DIR/web/src/tokens.css"
  "$ROOT_DIR/site/tokens.css"
  "$ROOT_DIR/.agents/skills/design-guidelines/resources/tokens.css"
)

if [[ ! -f "$SRC" ]]; then
  echo "ERROR: Missing source of truth $SRC" >&2
  exit 1
fi

mode="${1:-sync}"

if [[ "$mode" != "--check" && "$mode" != "sync" ]]; then
  echo "Usage: $0 [--check]" >&2
  exit 2
fi

if [[ "$mode" == "sync" ]]; then
  for target in "${TARGETS[@]}"; do
    mkdir -p "$(dirname "$target")"
    cp "$SRC" "$target"
  done
  echo "Synced design/tokens.css -> ${#TARGETS[@]} targets."
  exit 0
fi

failed=0

for target in "${TARGETS[@]}"; do
  if [[ ! -f "$target" ]]; then
    echo "ERROR: Missing synced token file: ${target#"$ROOT_DIR/"}" >&2
    failed=1
  elif ! cmp -s "$SRC" "$target"; then
    echo "ERROR: Token file drifted from design/tokens.css: ${target#"$ROOT_DIR/"}" >&2
    diff -u "$SRC" "$target" || true
    failed=1
  fi
done

# Audit for hardcoded color literals outside design/tokens.css and brand SVGs.
COLOR_LITERAL_RE='(#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(|oklch\()'
TAILWIND_PALETTE_RE='\b(bg|text|border|ring|fill|stroke|from|to|via|divide|outline|shadow|accent|decoration)-(zinc|slate|gray|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|white|black)\b'

audit_files=(
  "$ROOT_DIR/web/index.html"
)

while IFS= read -r -d '' file; do
  audit_files+=("$file")
done < <(find "$ROOT_DIR/site" -type f \( -name '*.html' -o -name '*.css' -o -name '*.js' \) ! -path "$ROOT_DIR/site/tokens.css" -print0 | sort -z)

while IFS= read -r -d '' file; do
  audit_files+=("$file")
done < <(find "$ROOT_DIR/web/src" -type f ! -path "$ROOT_DIR/web/src/tokens.css" ! -name '*.test.*' -print0 | sort -z)

literal_hits=""
for file in "${audit_files[@]}"; do
  hits="$(grep -nHE "$COLOR_LITERAL_RE" "$file" || true)"
  if [[ -n "$hits" ]]; then
    literal_hits+="$hits"$'\n'
  fi
done

if [[ -n "$literal_hits" ]]; then
  echo "ERROR: Hardcoded color literals found outside design/tokens.css:" >&2
  printf '%s' "$literal_hits" >&2
  failed=1
fi

palette_hits=""
for file in "${audit_files[@]}"; do
  hits="$(grep -nHE "$TAILWIND_PALETTE_RE" "$file" || true)"
  if [[ -n "$hits" ]]; then
    palette_hits+="$hits"$'\n'
  fi
done

if [[ -n "$palette_hits" ]]; then
  echo "ERROR: Non-tokenized Tailwind palette utility classes found:" >&2
  printf '%s' "$palette_hits" >&2
  failed=1
fi

if [[ "$failed" -ne 0 ]]; then
  echo "Design token check failed. Run ./scripts/sync-design-tokens.sh to sync tokens." >&2
  exit 1
fi

echo "Design token sync & color audit passed (${#TARGETS[@]} targets synced, ${#audit_files[@]} files audited)."
