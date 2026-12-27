#!/usr/bin/env bash
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: release-section.sh <tag> <releases.md>" >&2; exit 2; }
tag=$1
file=$2

section=$(awk -v heading="## $tag" '/^## /{on = $0 == heading; if (on) found = 1} on; END {exit !found}' "$file") ||
  { echo "docs/releases.md has no section \"## $tag\"; add it to the commit that is released" >&2; exit 1; }
printf '%s\n' "$section"
