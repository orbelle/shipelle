#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BROWSER="${ROOT}/tests/e2e/browser"

die() {
  echo "agent-browse: $*" >&2
  exit 2
}

[[ $# -eq 2 ]] || die "usage: $0 <base-url> <app>   read the shipelle dashboard's app Secrets table and Settings in a browser with the agent key"
BASE="${1%/}"
APP="$2"
[[ "$BASE" =~ ^https?://[A-Za-z0-9.:-]+$ ]] || die "$BASE is not a base URL"
[[ "$APP" =~ ^[a-z][a-z0-9-]{0,30}[a-z0-9]$ ]] || die "$APP is not an app name"
command -v npx >/dev/null 2>&1 || die "npx is not installed"
[[ -n "${SHIPELLE_AGENT_HEADER_FILE:-}" ]] || die "SHIPELLE_AGENT_HEADER_FILE names no file holding 'Authorization: Bearer <agent key>'"
[[ -f "$SHIPELLE_AGENT_HEADER_FILE" ]] || die "$SHIPELLE_AGENT_HEADER_FILE is missing"
[[ -d "$BROWSER/node_modules/@playwright/test" ]] || die "Playwright is not installed: npm --prefix $BROWSER ci && npx --prefix $BROWSER playwright install chromium"

WORK="$(mktemp -d "${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/agent-browse.XXXXXX")"
chmod 700 "$WORK"
trap 'rm -rf "$WORK"' EXIT

(umask 077 && cp "$SHIPELLE_AGENT_HEADER_FILE" "$WORK/key.h")

OUT="${SHIPELLE_AGENT_OUTPUT_DIR:-$PWD/agent-browse-results}"
mkdir -p "$OUT"
if (cd "$BROWSER" && SHIPELLE_AGENT_HEADER_FILE="$WORK/key.h" SHIPELLE_AGENT_BASE_URL="$BASE" SHIPELLE_AGENT_APP="$APP" SHIPELLE_AGENT_OUTPUT_DIR="$OUT" npx playwright test -c live.config.ts); then
  echo "ok $BASE/apps/$APP and $BASE/settings read with the agent key: Secrets table and Settings read-only; a write 403 and the API 401"
  echo "agent-browse: screenshots in $OUT"
else
  echo "FAILED $BASE: the agent key's browser check (see above)"
  exit 1
fi
