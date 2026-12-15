#!/usr/bin/env bash
# Scrape the Google Antigravity docs from https://antigravity.google/docs/llms.txt
# into ./docs, mirroring URL paths.
set -euo pipefail

INDEX_URL="https://antigravity.google/docs/llms.txt"
BASE_URL="https://antigravity.google/docs/"
OUT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/docs"
CONCURRENCY="${CONCURRENCY:-8}"

# Start clean so pages dropped from the index don't linger.
rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

# Only the CLI, configuration/customization, and migration guides are kept;
# App UI, IDE, SDK, tutorials, and billing pages are skipped. Paths are
# relative to BASE_URL, without the .md suffix.
KEEP_PATHS=(
  'cli/.*'
  'migration/.*'
  'firebase-studio-migration'
  'getting-started'
  'install'
  'models'
  'cheatsheet'
  'features'
  'settings'
  'agent-settings'
  'permissions'
  'sandbox'
  'customization-discovery'
  'rules'
  'skills'
  'subagents'
  'plugins'
  'build-plugins'
  'marketplace'
  'hooks'
  'sidecars'
  'mcp'
  'slash-commands'
  'commands/(agy-customizations|antigravity-guide|browser|btw|compact|goal|grill-me|learn|schedule)'
  'learn/(extending-antigravity|permissions-and-unattended-runs)'
)
keep_regex="^${BASE_URL//./\\.}($(IFS='|'; echo "${KEEP_PATHS[*]}"))\.md$"

# llms.txt links already point at markdown variants (<path>.md); the JSON API
# and site-wide index links live outside /docs/ and are skipped.
mapfile -t urls < <(
  curl -fsSL "$INDEX_URL" \
    | grep -oE "${BASE_URL//./\\.}[^) ]*\.md" \
    | grep -E "$keep_regex" \
    | sort -u
)

echo "Found ${#urls[@]} pages. Writing to $OUT_DIR (concurrency=$CONCURRENCY)"

fetch_one() {
  local url="$1"
  local rel="${url#"$BASE_URL"}"
  local out="$OUT_DIR/${rel}"
  mkdir -p "$(dirname "$out")"
  if curl -fsSL --retry 3 --retry-delay 1 "$url" -o "$out"; then
    echo "  ok   $rel"
  else
    echo "  FAIL $rel" >&2
    rm -f "$out"
  fi
}
export -f fetch_one
export OUT_DIR BASE_URL

printf '%s\n' "${urls[@]}" | xargs -P "$CONCURRENCY" -I{} bash -c 'fetch_one "$@"' _ {}

echo "Done. $(find "$OUT_DIR" -name '*.md' | wc -l) markdown files in $OUT_DIR"
