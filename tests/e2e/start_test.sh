#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
. "$here/start.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
taken="$work/taken"
: >"$taken"

fails=0
check() { if ! "$@"; then echo "FAIL: $*" >&2; fails=$((fails + 1)); fi; }

fail() { echo "E2E FAIL: $*" >&2; exit 1; }
sleep() { :; }
curl() { printf '%s' "$health"; }
health='{"status":"ok"}'
broken=""
silent=""
in_use="Bind for 127.0.0.1:%s failed: port is already allocated"
engine() {
  local port
  echo "$1" >>"$work/calls"
  case "$1" in
    up)
      if [ -n "$silent" ]; then printf ' \n\n'; return 1; fi
      if [ -n "$broken" ]; then printf 'Container cache Starting\n%s\n\n' "$broken" >&2; return 1; fi
      for port in "$E2E_SERVER_PORT" "$E2E_FAKE_PORT" "$E2E_SMALLEST_PORT"; do
        if grep -qx "$port" "$taken"; then printf "Error response from daemon: $in_use\n" "$port" >&2; return 1; fi
      done
      printf '%s\n' "$E2E_SERVER_PORT" "$E2E_FAKE_PORT" "$E2E_SMALLEST_PORT" >>"$taken" ;;
    logs) printf 'starting\nno vault for %s\n' "${!#}" ;;
  esac
}
compose=(engine)
calls() { grep -cx "$1" "$work/calls"; }
run() {
  RANDOM=7
  : >"$work/calls"
  start_containers
  wait_healthy server "$E2E_SERVER"
  printf '%s %s %s %s\n' "$E2E_SERVER" "$E2E_FAKE" "$E2E_SMALLEST" "$(calls up)"
}

first="$(run)"
check [ "${first##* }" = 1 ]
for message in "$in_use" "failed to bind host port 127.0.0.1:%s/tcp: address already in use"; do
  in_use="$message"
  next="$(run)"
  check [ "${next##* }" -gt 1 ]
done
check [ "$(wc -l <"$taken")" = 9 ]
check [ "$(sort -u "$taken" | wc -l)" = 9 ]

for _ in $(seq 1 200); do
  pick_ports
  check [ "$E2E_SERVER_PORT" -ge 20000 ]
  check [ "$E2E_SMALLEST_PORT" -lt 32768 ]
done

stops() {
  local want="$1" out
  shift
  if out="$("$@" 2>&1)"; then echo "FAIL: ran to its end: $*" >&2; fails=$((fails + 1)); fi
  check [ "$(tail -n 1 <<<"$out")" = "$want" ]
}

broken="dependency failed to start: container cache is unhealthy"
stops "E2E FAIL: the containers did not start: $broken" run
check [ "$(calls up)" = 1 ]

broken="Error response from daemon: Bind for a port failed: port is already allocated"
stops "E2E FAIL: the containers did not start: $broken" run
check [ "$(calls up)" = 10 ]

silent=yes
stops "E2E FAIL: the containers did not start: docker compose up failed and said nothing" run
check [ "$(calls up)" = 1 ]

health=""
stops "E2E FAIL: smallest does not answer http://the-server/healthz: no vault for smallest" wait_healthy smallest http://the-server

checkout="$work/shared"
mkdir -p "$checkout/scripts" "$checkout/tests/e2e/browser/live" "$checkout/tests/e2e/browser/node_modules" "$checkout/tests/e2e/browser/test-results"
cp "$root/scripts/agent-browse.sh" "$checkout/scripts/"
echo '{}' >"$checkout/tests/e2e/browser/package.json"
echo live >"$checkout/tests/e2e/browser/live/agent.spec.ts"
echo old >"$checkout/tests/e2e/browser/node_modules/old"
echo old >"$checkout/tests/e2e/browser/test-results/old.png"
copy_for() (
  root="$checkout" work="$work/$1"
  copy_browser_tests
  mkdir "$browser/node_modules" "$browser/test-results"
  printf '%s %s\n' "$browser" "$agent_browse"
)
read -r browser_a browse_a <<<"$(copy_for a)"
read -r browser_b browse_b <<<"$(copy_for b)"
check [ "$browser_a" != "$browser_b" ]
check [ "$browse_a" != "$browse_b" ]
for copy in "$browser_a" "$browser_b"; do
  check [ -f "$copy/package.json" ]
  check [ -f "$copy/live/agent.spec.ts" ]
  check [ ! -e "$copy/node_modules/old" ]
  check [ ! -e "$copy/test-results/old.png" ]
done
check [ -f "$checkout/tests/e2e/browser/node_modules/old" ]
echo "Authorization: Bearer key" >"$work/agent.h"
npx() { :; }
export -f npx
browse_out="$(SHIPELLE_AGENT_HEADER_FILE="$work/agent.h" bash "$browse_a" http://the-server the-app 2>&1)" || true
check grep -qF "npm --prefix $browser_a ci" <<<"$browse_out"

for script in run.sh sandbox.sh smallest.sh; do check bash -n "$here/$script"; done
check grep -qx 'start_containers' "$here/run.sh"
check grep -qxF 'wait_healthy server "$E2E_SERVER"' "$here/run.sh"
check grep -qx 'copy_browser_tests' "$here/run.sh"
check grep -qxF '  cd "$browser"' "$here/run.sh"
check grep -qF 'bash "$agent_browse"' "$here/run.sh"
for shared in '$here/browser' '$root/scripts/agent-browse.sh'; do
  if grep -nF "$shared" "$here/run.sh"; then echo "FAIL: run.sh uses the shared $shared" >&2; fails=$((fails + 1)); fi
done
check grep -qxF 'wait_healthy smallest "$E2E_SMALLEST"' "$here/smallest.sh"

if [ "$fails" -ne 0 ]; then
  echo "start_test.sh: $fails failure(s)" >&2
  exit 1
fi
echo "start_test.sh: ok"
