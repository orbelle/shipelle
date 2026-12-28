#!/usr/bin/env bash
set -euo pipefail

die() {
  echo "agent-check: $*" >&2
  exit 2
}

[[ $# -eq 2 ]] || die "usage: $0 <base-url> <app>   load the shipelle dashboard with the agent key and prove what it is refused"
BASE="${1%/}"
APP="$2"
[[ "$BASE" =~ ^https?://[A-Za-z0-9.:-]+$ ]] || die "$BASE is not a base URL"
[[ "$APP" =~ ^[a-z][a-z0-9-]{0,30}[a-z0-9]$ ]] || die "$APP is not an app name"
for tool in curl od; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed"
done
[[ -n "${SHIPELLE_AGENT_HEADER_FILE:-}" ]] || die "SHIPELLE_AGENT_HEADER_FILE names no file holding 'Authorization: Bearer <agent key>'"
[[ -f "$SHIPELLE_AGENT_HEADER_FILE" ]] || die "$SHIPELLE_AGENT_HEADER_FILE is missing"

WORK="$(mktemp -d "${XDG_RUNTIME_DIR:-${TMPDIR:-/tmp}}/agent-check.XXXXXX")"
chmod 700 "$WORK"
trap 'rm -rf "$WORK"' EXIT

(umask 077 && cp "$SHIPELLE_AGENT_HEADER_FILE" "$WORK/key.h")
(umask 077 && printf 'Authorization: Bearer %s' "$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')" >"$WORK/wrong.h")

failed=0
ok() { echo "ok $*"; }
bad() { echo "FAILED $*"; failed=1; }

call() {
  local method="$1" path="$2" header="$3"
  shift 3
  local args=(-sS -o "$WORK/body" -w '%{http_code}' -X "$method" -H "Origin: $BASE")
  [[ -z "$header" ]] || args+=(-H "@$header")
  curl "${args[@]}" "$@" "$BASE$path" 2>/dev/null || echo 000
}

rows() { grep -o 'data-testid="app-row"' "$WORK/body" | wc -l | tr -d ' '; }

code="$(call GET / "$WORK/key.h")"
if [[ "$code" == 200 ]] && [[ "$(rows)" -gt 0 ]] && grep -q 'agent (read-only key)' "$WORK/body"; then
  ok "GET / 200 with the key: the Apps list, $(rows) app rows, signed in as agent (read-only key)"
else
  bad "GET / with the key: $code, $(rows) app rows"
fi
code="$(call GET "/apps/$APP" "$WORK/key.h")"
if [[ "$code" == 200 ]] && grep -q 'data-testid="secrets"' "$WORK/body" && ! grep -q 'secrets-access' "$WORK/body"; then
  ok "GET /apps/$APP 200 with the key: the app page, its Secrets table read-only (no form)"
else
  bad "GET /apps/$APP with the key: $code"
fi
code="$(call GET /install "$WORK/key.h")"
if [[ "$code" == 200 ]]; then ok "GET /install 200 with the key"; else bad "GET /install with the key: $code"; fi

code="$(call GET / "")"
if [[ "$code" == 200 ]] && [[ "$(rows)" -eq 0 ]] && grep -qi 'sign in' "$WORK/body"; then
  ok "GET / 200 without the key: the sign-in page, no app rows"
else
  bad "GET / without the key: $code, $(rows) app rows"
fi
code="$(call GET / "$WORK/wrong.h")"
if [[ "$code" == 401 ]] && [[ "$(rows)" -eq 0 ]]; then
  ok "GET / 401 with a wrong key, no app rows"
else
  bad "GET / with a wrong key: $code, $(rows) app rows"
fi

code="$(call POST "/apps/$APP/restart" "$WORK/key.h" --data-urlencode "confirm=$APP")"
if [[ "$code" == 403 ]] && grep -q 'read-only' "$WORK/body"; then
  ok "POST /apps/$APP/restart 403 with the key: read-only"
else
  bad "POST /apps/$APP/restart with the key: $code"
fi
code="$(call POST /logout "$WORK/key.h")"
if [[ "$code" == 403 ]]; then ok "POST /logout 403 with the key"; else bad "POST /logout with the key: $code"; fi

for route in "GET /v1/apps" "GET /v1/apps/$APP/secrets" "POST /v1/apps/$APP/restart" "POST /v1/apps/$APP/deploy"; do
  code="$(call ${route%% *} "${route#* }" "$WORK/key.h" -H "X-Shipelle-Client: agent-check")"
  if [[ "$code" == 401 ]]; then ok "$route 401 with the key"; else bad "$route with the key: $code"; fi
done

if [[ "$failed" -ne 0 ]]; then
  echo "agent-check: $BASE did not hold the agent key to read-only page loads" >&2
  exit 1
fi
echo "agent-check: $BASE served its pages to the agent key and refused it every write and the API"
