pick_ports() {
  local first=$((20000 + RANDOM % 4000 * 3))
  export E2E_SERVER_PORT=$first E2E_FAKE_PORT=$((first + 1)) E2E_SMALLEST_PORT=$((first + 2))
  export E2E_SERVER="http://127.0.0.1:$E2E_SERVER_PORT"
  export E2E_FAKE="http://127.0.0.1:$E2E_FAKE_PORT"
  export E2E_SMALLEST="http://127.0.0.1:$E2E_SMALLEST_PORT"
}

start_containers() {
  local log="$work/up.log" reason
  for _ in $(seq 1 10); do
    pick_ports
    "${compose[@]}" up -d --build >"$log" 2>&1 && return 0
    grep -qE 'port is already allocated|address already in use' "$log" || break
  done
  tail -n 20 "$log" >&2
  reason="$(grep '[^[:space:]]' "$log" | tail -n 1)" || reason="docker compose up failed and said nothing"
  fail "the containers did not start: $reason"
}

copy_browser_tests() {
  browser="$work/checkout/tests/e2e/browser"
  agent_browse="$work/checkout/scripts/agent-browse.sh"
  mkdir -p "$browser" "${agent_browse%/*}"
  cp "$root/scripts/agent-browse.sh" "$agent_browse"
  tar -C "$root/tests/e2e/browser" --exclude=./node_modules --exclude=./test-results --exclude=./playwright-report -cf - . | tar -C "$browser" -xf -
}

wait_healthy() {
  local service="$1" url="$2" log
  for _ in $(seq 1 60); do
    grep -q '"ok"' <<<"$(curl -fsS "$url/healthz" 2>/dev/null)" && return 0
    sleep 1
  done
  log="$("${compose[@]}" logs --no-log-prefix --tail 20 "$service" 2>&1)" || true
  printf '%s\n' "$log" >&2
  fail "$service does not answer $url/healthz: $(tail -n 1 <<<"$log")"
}
