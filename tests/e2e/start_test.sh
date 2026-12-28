#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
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
in_use="Bind for 127.0.0.1:%s failed: port is already allocated"
engine() {
  local port
  echo "$1" >>"$work/calls"
  case "$1" in
    up)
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

health=""
stops "E2E FAIL: smallest does not answer http://the-server/healthz: no vault for smallest" wait_healthy smallest http://the-server

for script in run.sh sandbox.sh smallest.sh; do check bash -n "$here/$script"; done
check grep -qx 'start_containers' "$here/run.sh"
check grep -qxF 'wait_healthy server "$E2E_SERVER"' "$here/run.sh"
check grep -qxF 'wait_healthy smallest "$E2E_SMALLEST"' "$here/smallest.sh"

if [ "$fails" -ne 0 ]; then
  echo "start_test.sh: $fails failure(s)" >&2
  exit 1
fi
echo "start_test.sh: ok"
