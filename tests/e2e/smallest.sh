smallest() { env E2E_EMAIL=admin@example.com SHIPELLE_SERVER_URL="$E2E_SMALLEST" "$shipelle" "$@"; }
smallest_other() { env E2E_EMAIL=dev@example.com SHIPELLE_SERVER_URL="$E2E_SMALLEST" "$shipelle" "$@"; }
azure_writes() { curl -fsS "$E2E_FAKE/debug/writes"; }
refused_unchanged() {
  local runner=$1 want=$2 before after out
  shift 2
  before="$(azure_writes)" || fail "the fake Azure does not count its writes"
  if out="$("$runner" "$@" </dev/null 2>&1)"; then fail "the smallest install ran: shipelle $*: $out"; fi
  grep -qF -- "$want" <<<"$out" || fail "the smallest install's refusal of shipelle $*: $out"
  after="$(azure_writes)" || fail "the fake Azure does not count its writes"
  [ "$after" = "$before" ] || fail "the refused shipelle $* changed Azure: $before, then $after"
}

step "smallest install: the server starts, says each part that is off, and caches in memory"
wait_healthy smallest "$E2E_SMALLEST"
smallest_log="$("${compose[@]}" logs --no-log-prefix smallest 2>&1)"
parts_off="$(sed -n 's/.*"msg":"off","part":"\([^"]*\)".*/\1/p' <<<"$smallest_log")"
[ "$parts_off" = "private apps
buckets and volumes
Redis
services attached to other apps
data service
shipelle db connect
smoke test
isolation and control tests" ] || fail "the parts the smallest install says are off: $parts_off"
grep -q '"msg":"dashboard.cache","store":"memory","reason":"no Postgres server in env dev"' <<<"$smallest_log" || fail "the smallest install does not say why its cache is in memory: $smallest_log"
grep -q '"msg":"dashboard.cache","store":"memory"}' <<<"$smallest_log" || fail "the smallest install's dashboard cache is not in memory: $smallest_log"

step "smallest install: an admin deploys, reads, changes and destroys a public app"
small="$work/smallest"
mkdir -p "$small/public" "$small/private"
sed -e 's/^name = "hello"/name = "e2e-app"/' -e '/^secrets = /d' -e '/^GREETING_FILE = /d' "$root/examples/hello/deploy/app.toml" >"$small/public/app.toml"
sed -e 's/^name = "e2e-app"/name = "small-private"/' -e 's/^access = "public"/access = "private"/' "$small/public/app.toml" >"$small/private/app.toml"
small_app() { curl -fsS "$E2E_FAKE/debug/app/e2e-app"; }
expect_out "^deployed sharedregistry.azurecr.io/shipelle-hello:v0.0.1 to e2e-app in env dev: revision e2e-app--d[a-z0-9]* is healthy at https://e2e-app.apps.e2e.example.com$" "smallest install: deploy" smallest deploy --config "$small/public/app.toml" --tag v0.0.1
expect_out "shipelle-hello:v0.0.1" "smallest install: status" smallest status e2e-app
if grep -qi sandbox <<<"$(smallest apps)"; then fail "smallest install: shipelle apps shows sandboxes without the setting"; fi
expect_out "e2e-app listening on :8080" "smallest install: logs" smallest logs e2e-app
before="$(app_rev)"
printf 'small-value' | expect_out "set SMALL_KEY" "smallest install: secrets set" smallest secrets set e2e-app SMALL_KEY
[ "$(vault_value e2e-app--small-key)" = "small-value" ] || fail "smallest install: the secret is not in the vault"
[ "$(app_rev)" != "$before" ] || fail "smallest install: secrets set did not roll a revision"
expect_out "^hello from the smallest$" "smallest install: exec" smallest exec e2e-app -- echo "hello from the smallest"
expect_out "scaled to 1-2" "smallest install: scale" smallest scale e2e-app --min 1 --max 2
[ "$(app_field min)" = 1 ] && [ "$(app_field max)" = 2 ] || fail "smallest install: scale not applied: $(small_app)"
r="$(app_field restarts)"
expect_out "restarted e2e-app" "smallest install: restart" smallest restart e2e-app
[ "$(app_field restarts)" = "$((r + 1))" ] || fail "smallest install: restart not applied: $(small_app)"

step "smallest install: what is not set up is refused by name, and changes nothing"
refused_unchanged smallest "no Postgres server in env dev" db create small
refused_unchanged smallest "no Postgres server in env dev" db delete small --confirm small
refused_unchanged smallest "env dev has no storage account for buckets: SHIPELLE_SERVER_STORAGE_ACCOUNT is unset" storage create -a e2e-app
refused_unchanged smallest "env dev has no storage account for volumes: SHIPELLE_SERVER_STORAGE_ACCOUNT is unset" volumes create data -a e2e-app
refused_unchanged smallest "no Redis is configured in env dev: SHIPELLE_SERVER_REDIS_URL is unset" redis attach -a e2e-app
refused_unchanged smallest "SHIPELLE_SERVER_SMOKE_JOB is unset" test --only smoke
refused_unchanged smallest "SHIPELLE_SERVER_ISOLATION_JOB is unset" test --only isolation,control
refused_unchanged smallest "shipelle test: none is configured in env dev" test
refused_unchanged smallest "no shared Entra sign-in registration (SHIPELLE_SERVER_ENTRA_CLIENT_ID, SHIPELLE_SERVER_ENTRA_TENANT_ID)" deploy --config "$small/private/app.toml" --tag v0.0.1

step "smallest install: a verified person of the domain who is not named is refused"
refused_unchanged smallest_other "dev@example.com is not one of the people of env dev" apps
refused_unchanged smallest_other "dev@example.com is not one of the people of env dev" deploy --config "$small/public/app.toml" --tag v0.0.2

step "smallest install: destroy"
expect_out "destroyed e2e-app" "smallest install: destroy" smallest destroy e2e-app --confirm e2e-app
if small_app >/dev/null 2>&1; then fail "smallest install: the app is still there"; fi
