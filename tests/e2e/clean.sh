work="$(mktemp -d)"
trap clean_up EXIT
mkdir "$work/tmp"
export TMPDIR="$work/tmp"

descendants() {
  local pid
  for pid in $(pgrep -P "$1"); do
    echo "$pid"
    descendants "$pid"
  done
}

alive() {
  local pid
  for pid in "$@"; do kill -0 "$pid" 2>/dev/null && return 0; done
  return 1
}

stop_children() {
  local pids
  mapfile -t pids < <(descendants $$)
  [ "${#pids[@]}" -gt 0 ] || return 0
  kill -TERM "${pids[@]}" 2>/dev/null
  for _ in $(seq 1 100); do
    alive "${pids[@]}" || return 0
    sleep 0.1
  done
  kill -KILL "${pids[@]}" 2>/dev/null
}

remove_containers() {
  local out="" left=""
  [ -n "${E2E_SMALLEST_PORT:-}" ] || return 0
  for _ in 1 2 3; do
    if out="$("${compose[@]}" down -v --remove-orphans 2>&1)" && left="$("${compose[@]}" ps -aq 2>&1)" && [ -z "$left" ]; then return 0; fi
    sleep 1
  done
  echo "E2E FAIL: the clean-up left containers: $left $out" >&2
  return 1
}

clean_up() {
  local code=$? out
  trap '' TERM INT HUP
  set +e
  stop_children
  remove_containers || code=$((code ? code : 1))
  if ! out="$(rm -rf "$work" 2>&1)"; then
    echo "E2E FAIL: the clean-up left $work: $out" >&2
    code=$((code ? code : 1))
  fi
  exit "$code"
}
