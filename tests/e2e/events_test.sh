#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/events.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
events="$work/events"

fails=0
check() { if ! "$@"; then echo "FAIL: $*" >&2; fails=$((fails + 1)); fi; }
refuse() { if "$@"; then echo "FAIL (want false): $*" >&2; fails=$((fails + 1)); fi; }

push() { printf 'event: %s\nid: 7\ndata: {"changed":%s,"collected":"09:22:02","removed":%s,"version":7}\n\n' "$1" "$2" "$3" >>"$events"; }
naps=0
arrives=0
sleep() {
  naps=$((naps + 1))
  if [ "$naps" -eq "$arrives" ]; then push change '["e2e-app"]' null; fi
}
start() {
  naps=0
  arrives="$1"
  printf 'retry: 3000\n\n' >"$events"
}

start 3
push change null null
check wait_change "$events" e2e-app 20
check [ "$naps" = 3 ]

start 20
push change null null
check wait_change "$events" e2e-app 20
check [ "$naps" = 20 ]

start 0
push change null null
push change '["other"]' '["e2e-app"]'
push change '["e2e-app-2"]' null
push collected '["e2e-app"]' null
refuse wait_change "$events" e2e-app 20
check [ "$naps" = 20 ]

start 0
push change '["another","e2e-app"]' null
check wait_change "$events" e2e-app 20
check [ "$naps" = 0 ]

check grep -qF 'wait_change "$work/events" e2e-app 20 || named=no' "$here/run.sh"
check grep -qF '[ "$named" = yes ] || fail ' "$here/run.sh"

if [ "$fails" -ne 0 ]; then
  echo "events_test.sh: $fails failure(s)" >&2
  exit 1
fi
echo "events_test.sh: ok"
