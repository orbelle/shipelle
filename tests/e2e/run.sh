#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
compose=(docker compose -f "$here/compose.yaml")
. "$here/clean.sh"

fail() { echo "E2E FAIL: $*" >&2; exit 1; }
step() { echo "== $*"; }
. "$here/token.sh"
. "$here/events.sh"
. "$here/start.sh"

step "build and start fakeazure and the real shipelle image"
start_containers
wait_healthy server "$E2E_SERVER"

step "the image holds shipelle and shipelle-server"
for entry in /shipelle /shipelle-server; do
  rc=0
  out="$("${compose[@]}" run --rm --no-deps -e SHIPELLE_SERVER_VAULT_URL= --entrypoint "$entry" server --version 2>&1)" || rc=$?
  case "$entry" in
    /shipelle) [ "$rc" -eq 0 ] && grep -qx "shipelle v9.9.9" <<<"$out" || fail "$entry --version (exit $rc): $out" ;;
    *) [ "$rc" -eq 2 ] && grep -q SHIPELLE_SERVER_VAULT_URL <<<"$out" || fail "$entry does not run the shipelle server (exit $rc): $out" ;;
  esac
done
"${compose[@]}" run --rm --no-deps --entrypoint /shipelle server version >/dev/null 2>&1 || fail "/shipelle version"

step "examples/hello: its own module's vet and tests"
(cd "$root/examples/hello" && go vet ./... && go test ./...) || fail "examples/hello tests"
step "examples/grpc: its own module's vet and tests (gRPC over h2c, server and client)"
(cd "$root/examples/grpc" && go vet ./... && go test ./...) || fail "examples/grpc tests"
step "examples/storage: its own module's vet and tests (a bucket read back across starts)"
(cd "$root/examples/storage" && go vet ./... && go test ./...) || fail "examples/storage tests"

step "build the real shipelle CLI"
(cd "$root" && go build -o "$work/shipelle-bin" ./cmd/shipelle)
chmod +x "$here/bin/clerk-token"
export E2E_ISSUER="$here/bin/clerk-token" E2E_SHIPELLE_BIN="$work/shipelle-bin"
cat >"$work/shipelle" <<'EOF'
#!/bin/sh
SHIPELLE_TOKEN="$("$E2E_ISSUER")"
export SHIPELLE_TOKEN
exec "$E2E_SHIPELLE_BIN" "$@"
EOF
chmod +x "$work/shipelle"
export SHIPELLE_SERVER_URL="$E2E_SERVER"
shipelle="$work/shipelle"
vault_value() { curl -fsS "$E2E_FAKE/debug/vault/$1"; }
app_field() { curl -fsS "$E2E_FAKE/debug/app/e2e-app" | sed -n "s/.*\"$1\":\([a-z0-9]*\).*/\1/p"; }
app_rev() { curl -fsS "$E2E_FAKE/debug/app/e2e-app" | sed -n 's/.*"rev":"\([a-z0-9]*\)".*/\1/p'; }
expect_out() {
  local pattern=$1 msg=$2 out rc=0
  shift 2
  out="$("$@")" || rc=$?
  [ "$rc" -eq 0 ] || fail "$msg (exit $rc): $out"
  grep -q -- "$pattern" <<<"$out" || fail "$msg: $out"
}

step "environments: env add records the server under its own name, --env picks it, a wrong name is refused"
named() { env -u SHIPELLE_SERVER_URL XDG_CONFIG_HOME="$work/named" "$shipelle" "$@"; }
expect_out "added environment dev ($E2E_SERVER), the default" "env add" named env add "$E2E_SERVER"
expect_out "no secrets for e2e-app" "a command in the default environment" named secrets list e2e-app
expect_out "no secrets for e2e-app" "a command with --env" named secrets list e2e-app --env dev
if out="$(named secrets list e2e-app --env other 2>&1)"; then fail "an unknown environment was accepted: $out"; fi
case "$out" in *"the known ones are dev"*"shipelle env add"*) ;; *) fail "unknown environment: $out" ;; esac
if out="$("$shipelle" secrets list e2e-app --env other 2>&1)"; then fail "a server with another name was accepted: $out"; fi
case "$out" in *'"dev"'* | *" dev"*) ;; *) fail "another name: $out" ;; esac

step "sandboxes: shipelle apps shows a running and a stopped sandbox beside the apps"
expect_out "^Sandboxes that shipelle did not deploy:$" "shipelle apps: the heading of the sandboxes of others" "$shipelle" apps
expect_out "^e2e-app *container " "shipelle apps with sandboxes: the app" "$shipelle" apps
expect_out "^0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e01 .* Running " "shipelle apps: the running sandbox" "$shipelle" apps
expect_out "^0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e02 .* Stopped " "shipelle apps: the stopped sandbox" "$shipelle" apps

step "list: no secrets yet"
expect_out "no secrets for e2e-app" "empty list" "$shipelle" secrets list e2e-app

step "set: value on stdin reaches the vault, never the output"
value="v1-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
out="$(printf '%s' "$value" | "$shipelle" secrets set e2e-app db-password)"
grep -q "set db-password" <<<"$out" || fail "set output: $out"
case "$out" in *"$value"*) fail "set echoed the value" ;; esac
[ "$(vault_value e2e-app--db-password)" = "$value" ] || fail "vault value after set"

step "import: name=value lines"
printf '%s\n' "# e2e" "" "api-key=k=1" "region=region-one" | "$shipelle" secrets import e2e-app >/dev/null
[ "$(vault_value e2e-app--api-key)" = "k=1" ] || fail "import value"

step "list --json: names and digests, never values"
json="$("$shipelle" secrets list e2e-app --json)"
grep -q '"names": \[' <<<"$json" || fail "list json: $json"
grep -q '"env": "DB_PASSWORD"' <<<"$json" || fail "list json env name: $json"
grep -q "\"digest\": \"$(printf '%s' "$value" | sha256sum | cut -c1-12)\"" <<<"$json" || fail "list json digest: $json"
for n in api-key db-password region; do grep -q "\"$n\"" <<<"$json" || fail "list misses $n"; done
case "$json" in *"$value"*|*"k=1"*) fail "list returned a value" ;; esac

step "unset, then set again: soft-deleted name recovered"
expect_out "unset region" "unset" "$shipelle" secrets unset e2e-app region
if "$shipelle" secrets unset e2e-app region >/dev/null 2>&1; then fail "unset of an absent name succeeded"; fi
printf 'region-two' | "$shipelle" secrets set e2e-app region >/dev/null
[ "$(vault_value e2e-app--region)" = "region-two" ] || fail "set after unset"

step "get: masked to a pipe, revealed with --reveal, locked by SHIPELLE_NO_REVEAL"
digest="$(printf '%s' "$value" | sha256sum | cut -c1-12)"
out="$("$shipelle" secrets get e2e-app db-password)"
[ "$out" = "masked (${#value} bytes, sha256:$digest); --reveal prints it" ] || fail "masked get: $out"
[ "$("$shipelle" secrets get e2e-app db-password --reveal)" = "$value" ] || fail "revealed get"
out="$(SHIPELLE_NO_REVEAL=1 "$shipelle" secrets get e2e-app db-password --reveal 2>/dev/null)"
case "$out" in masked*) ;; *) fail "SHIPELLE_NO_REVEAL did not mask" ;; esac

step "secrets are env vars: set NAME rolls a new revision; --stage does not"
case "$(app_rev)" in d*) ;; *) fail "set did not roll a new revision: $(app_rev)" ;; esac
before="$(app_rev)"
out="$(printf 'postgres://e2e' | "$shipelle" secrets set e2e-app DATABASE_URL)"
[ "$(vault_value e2e-app--database-url)" = "postgres://e2e" ] || fail "DATABASE_URL vault value"
grep -q "e2e-app rolls out revision e2e-app--d[a-z0-9]* with its secrets as environment variables: .*DATABASE_URL" <<<"$out" || fail "set NAME output: $out"
case "$out" in *postgres://e2e*) fail "set echoed the value" ;; esac
[ "$(app_rev)" != "$before" ] || fail "set NAME did not roll a revision"
before="$(app_rev)"
printf 'x' | expect_out "staged: shipelle secrets deploy e2e-app" "stage output" "$shipelle" secrets set e2e-app staged-one --stage
[ "$(app_rev)" = "$before" ] || fail "--stage rolled a revision"
expect_out "rolls out revision" "secrets deploy" "$shipelle" secrets deploy e2e-app
[ "$(app_rev)" != "$before" ] || fail "secrets deploy did not roll a revision"
printf 'x' | expect_out "ready for its first deploy" "not-deployed note" "$shipelle" secrets set not-deployed-app k

step "storage: create sets the bucket's access on the app as secrets, list, destroy removes them"
before="$(app_rev)"
out="$("$shipelle" storage create -a e2e-app)"
grep -q "created bucket e2e-app for app e2e-app in env dev (storage account e2estorage)" <<<"$out" || fail "storage create output: $out"
[ "$(app_rev)" != "$before" ] || fail "storage create did not roll a revision"
[ "$(vault_value e2e-app--bucket-name)" = "e2e-app" ] || fail "BUCKET_NAME vault value"
[ "$(vault_value e2e-app--azure-storage-blob-endpoint)" = "http://fakeazure:8090/blob/" ] || fail "AZURE_STORAGE_BLOB_ENDPOINT vault value"
sas="$(vault_value e2e-app--azure-storage-sas-token)"
grep -q "si=shipelle-" <<<"$sas" && grep -q "sr=c" <<<"$sas" && grep -q "sig=" <<<"$sas" || fail "SAS: $sas"
grep -qF "$sas" <<<"$out" && fail "storage create printed the SAS"
curl -fsS "$E2E_FAKE/debug/storage/e2e-app" | grep -q '"policies":\["shipelle-' || fail "no access policy on the bucket"
out="$("$shipelle" secrets list e2e-app)"
for n in BUCKET_NAME AZURE_STORAGE_ACCOUNT AZURE_STORAGE_BLOB_ENDPOINT AZURE_STORAGE_SAS_TOKEN; do
  grep -q "$n" <<<"$out" || fail "secrets list lacks $n: $out"
done
grep -qF "$sas" <<<"$out" && fail "secrets list printed the SAS"
expect_out "e2e-app *e2e-app" "storage list" "$shipelle" storage list
"$shipelle" storage list --json | jq -e '.[0].keysValidUntil | length == 1' >/dev/null || fail "storage list does not show until when the key is valid"
out="$("$shipelle" storage create other -a e2e-app 2>&1)" && fail "a second bucket for the app was made: $out"
grep -q "already has bucket e2e-app" <<<"$out" || fail "second bucket refusal: $out"
before="$(app_rev)"
expect_out "destroyed bucket e2e-app in env dev; its access key is revoked" "storage destroy" "$shipelle" storage destroy e2e-app --confirm e2e-app
curl -fsS "$E2E_FAKE/debug/storage/e2e-app" | grep -q '"exists":false' || fail "the bucket is still there"
vault_value e2e-app--bucket-name >/dev/null 2>&1 && fail "BUCKET_NAME left in the vault"
[ "$(app_rev)" != "$before" ] || fail "storage destroy did not roll a revision"
expect_out "no buckets in env dev" "storage list after destroy" "$shipelle" storage list

step "scale, restart, stop, start through the shipelle server"
before="$(app_rev)"
expect_out "scaled to 0-3" "scale output" "$shipelle" scale e2e-app --min 0 --max 3
[ "$(app_field min)" = "0" ] && [ "$(app_field max)" = "3" ] || fail "scale not applied"
[ "$(app_rev)" != "$before" ] || fail "scale re-sent the revision suffix Azure already has"
expect_out "scaled to 1-3" "raising min" "$shipelle" scale e2e-app --min 1 --max 3
[ "$(app_field min)" = "1" ] || fail "raising min not applied"
grep -q "^provisioning Succeeded" <<<"$("$shipelle" status e2e-app)" || fail "raising min left the provisioning failed"
expect_out "scaled to 0-3" "back to 0" "$shipelle" scale e2e-app --min 0 --max 3
r="$(app_field restarts)"
expect_out "restarted e2e-app" "restart output" "$shipelle" restart e2e-app
[ "$(app_field restarts)" = "$((r + 1))" ] || fail "restart not applied"

step "provisioning: Azure's failure of a scale is reported, shipelle status flags it, shipelle restart recovers it"
curl -fsS -X POST "$E2E_FAKE/debug/app/e2e-app/fail-next?code=ContainerAppInvalidScale&message=min%201%20refused%20by%20the%20fake" >/dev/null || fail "the fake ARM did not take fail-next"
if out="$("$shipelle" scale e2e-app --min 1 --max 3 2>&1)"; then fail "a scale Azure failed exited 0: $out"; fi
grep -q "Azure failed to scale e2e-app: ContainerAppInvalidScale: min 1 refused by the fake" <<<"$out" || fail "failed scale message: $out"
out="$("$shipelle" status e2e-app)"
grep -q "^provisioning Failed" <<<"$out" || fail "status lacks the failed provisioning: $out"
grep -q "^warning      Azure's last change to e2e-app failed: shipelle restart e2e-app re-applies its scale" <<<"$out" || fail "status lacks the remedy: $out"
expect_out "its failed provisioning was cleared first" "restart recovers" "$shipelle" restart e2e-app
grep -q "^provisioning Succeeded" <<<"$("$shipelle" status e2e-app)" || fail "restart did not recover the provisioning"
[ "$(app_field min)" = "0" ] && [ "$(app_field max)" = "3" ] || fail "recovery changed the scale"
curl -fsS -X POST "$E2E_FAKE/debug/app/e2e-app/busy?n=1" >/dev/null || fail "the fake ARM did not take busy"
if out="$("$shipelle" scale e2e-app --min 0 --max 3 2>&1)"; then fail "a scale during an operation exited 0: $out"; fi
grep -q "Azure is still applying an earlier change to e2e-app; try again in 30s" <<<"$out" || fail "busy message: $out"
"$shipelle" stop e2e-app >/dev/null && [ "$(app_field running)" = "false" ] || fail "stop"
"$shipelle" start e2e-app >/dev/null && [ "$(app_field running)" = "true" ] || fail "start"

step "exec: one command, its output and exit code, through the shipelle server"
out="$("$shipelle" exec e2e-app -- echo "hello from exec")"
[ "$out" = "hello from exec" ] || fail "exec output: $out"
set +e
"$shipelle" exec e2e-app -- sh -c 'echo to-stderr >&2; exit 3' >"$work/exec.out" 2>"$work/exec.err"
code=$?
set -e
[ "$code" = "3" ] || fail "exec exit code: $code"
grep -q to-stderr "$work/exec.out" || fail "exec stderr: $(cat "$work/exec.out" "$work/exec.err")"
json="$("$shipelle" exec e2e-app --json -- echo json-mode)"
grep -q '"exit_code": 0' <<<"$json" || fail "exec json: $json"
grep -q '"replica": "e2e-app--d[a-z0-9]*-abc"' <<<"$json" || fail "exec json replica: $json"

step "exec: Azure's transient 409 ErrorGeneratingAuthToken is retried by the shipelle server"
curl -fsS -X POST "$E2E_FAKE/debug/exec-token-fail?n=2" >/dev/null || fail "the fake ARM did not take the token failures"
out="$("$shipelle" exec e2e-app -- echo "after token retry" 2>"$work/exec-token.err")" || fail "exec after token failures: $(cat "$work/exec-token.err")"
[ "$out" = "after token retry" ] || fail "exec after token failures output: $out"

step "exec: a script piped into the interactive shell"
out="$(printf 'echo piped-one\necho piped-two\n' | "$shipelle" exec e2e-app 2>"$work/exec-i.err")"
grep -q piped-one <<<"$out" || fail "interactive output lacks piped-one: $out"
grep -q piped-two <<<"$out" || fail "interactive output lacks piped-two: $out"
grep -q "Successfully connected to container" "$work/exec-i.err" || fail "interactive info frame: $(cat "$work/exec-i.err")"

step "exec: refused for an outsider, and for a stopped app"
if out="$(E2E_EMAIL=someone@customer.example "$shipelle" exec e2e-app -- id 2>&1)"; then fail "outsider exec allowed"; fi
grep -q "shipelle is only for @example.com" <<<"$out" || fail "outsider exec message: $out"
"$shipelle" stop e2e-app >/dev/null
if out="$("$shipelle" exec e2e-app -- id 2>&1)"; then fail "exec into a stopped app"; fi
grep -q "no running replica" <<<"$out" || fail "stopped exec message: $out"
"$shipelle" start e2e-app >/dev/null

step "shipelle update: an older shipelle sees the notice, updates from the server's /download/, then reports the server's version"
mkdir -p "$work/old"
(cd "$root" && go build -ldflags "-X github.com/orbelle/shipelle/internal/cli.Version=v0.0.1" -o "$work/old/shipelle" ./cmd/shipelle)
old() { SHIPELLE_TOKEN="$("$E2E_ISSUER")" "$work/old/shipelle" "$@"; }
out="$(old apps 2>"$work/old.err")" || fail "old shipelle apps: $(cat "$work/old.err")"
grep -q e2e-app <<<"$out" || fail "old shipelle apps output: $out"
grep -qx "shipelle: this shipelle is v0.0.1, the shipelle server runs v9.9.9: run shipelle update" "$work/old.err" || fail "no update notice: $(cat "$work/old.err")"
[ "$(SHIPELLE_NO_UPDATE_NOTICE=1 old apps 2>&1 >/dev/null)" = "" ] || fail "SHIPELLE_NO_UPDATE_NOTICE did not silence the notice"
json="$(old update --check --json)" || fail "update --check: $json"
grep -q '"update_available": true' <<<"$json" || fail "update --check --json: $json"
[ "$("$work/old/shipelle" --version)" = "shipelle v0.0.1" ] || fail "update --check changed the binary"
expect_out "updated shipelle v0.0.1 -> v9.9.9" "shipelle update" "$work/old/shipelle" update
[ "$("$work/old/shipelle" --version)" = "shipelle v9.9.9" ] || fail "shipelle update did not install the server's version: $("$work/old/shipelle" --version)"
expect_out "shipelle v9.9.9 is current with the shipelle server" "second shipelle update" "$work/old/shipelle" update
[ "$(old apps 2>&1 >/dev/null)" = "" ] || fail "the updated shipelle still prints a notice"

step "dashboard: the Clerk dashboard client secret is the shipelle server's own app secret"
expect_out '^CLERK_CLIENT_SECRET  *sha256:' "shipelle secrets list" env E2E_EMAIL=admin@example.com "$shipelle" secrets list shipelle
if out="$("$shipelle" secrets list shipelle 2>&1)"; then fail "the server's own secrets listed for a person who is not an admin"; fi
grep -q "for its admins only" <<<"$out" || fail "own secrets refusal: $out"

step "shipelle check login: the headless Clerk check through the shipelle server"
out="$("$shipelle" check login 2>&1)" || fail "shipelle check login: $out"
grep -q "Clerk sign-in at http://fakeazure:8090/clerk is ready" <<<"$out" || fail "shipelle check login: $out"
grep -q "dashboard client shipelle_dashboard_e2e accepted" <<<"$out" || fail "shipelle check login dashboard: $out"

step "shipelle login: Clerk device sign-in learned from the shipelle server, refresh, logout revokes"
cfg="$work/login-config"
mkdir -p "$cfg"
fake=$E2E_FAKE/clerk
login_bin() { env -u SHIPELLE_TOKEN XDG_CONFIG_HOME="$cfg" HOME="$cfg" SHIPELLE_CLERK_ISSUER="$fake" "$E2E_SHIPELLE_BIN" "$@"; }
[ "$(curl -fsS -H "X-Shipelle-Client: e2e" "$SHIPELLE_SERVER_URL/v1/auth/config")" = '{"clientId":"shipelle_cli_e2e","issuer":"http://fakeazure:8090/clerk"}' ] || fail "auth config"
curl -fsS -X POST "$fake/debug/device?access_ttl=30" >/dev/null
login_bin login --json >"$work/login.out" 2>&1 &
login_pid=$!
for _ in $(seq 1 50); do grep -q user_code "$work/login.out" && break; sleep 0.2; done
code="$(sed -n 's/.*"user_code":"\([^"]*\)".*/\1/p' "$work/login.out" | head -1)"
[ -n "$code" ] || fail "no user code: $(cat "$work/login.out")"
curl -fsS -X POST "$fake/debug/device?user_code=$code&decision=approved&user=dev" >/dev/null
wait "$login_pid" || fail "shipelle login: $(cat "$work/login.out")"
grep -q '"email":"dev@example.com"' "$work/login.out" || grep -q '"credentials"' "$work/login.out" || fail "shipelle login result: $(cat "$work/login.out")"
grep -q "\"issuer\": \"$E2E_FAKE/clerk\"" "$cfg/shipelle/credentials.json" || fail "stored issuer: $(cat "$cfg/shipelle/credentials.json")"
before="$(sed -n 's/.*"refresh_token": "\([^"]*\)".*/\1/p' "$cfg/shipelle/credentials.json")"
out="$(login_bin apps 2>&1)" || fail "shipelle apps after shipelle login: $out"
grep -q e2e-app <<<"$out" || fail "shipelle apps after shipelle login: $out"
after="$(sed -n 's/.*"refresh_token": "\([^"]*\)".*/\1/p' "$cfg/shipelle/credentials.json")"
[ -n "$after" ] && [ "$after" != "$before" ] || fail "a 30 s access token was not refreshed"
out="$(login_bin logout 2>&1)" || fail "shipelle logout: $out"
[ ! -e "$cfg/shipelle/credentials.json" ] || fail "shipelle logout kept the credentials"
grep -q "$after" <<<"$(curl -fsS "$fake/debug/revoked")" || fail "shipelle logout did not revoke the refresh token"
curl -fsS -X POST "$fake/debug/device?access_ttl=300" >/dev/null

step "shipelle login: a denied and an expired device code store nothing"
for decision in denied expired; do
  : >"$work/login.out"
  login_bin login --json >"$work/login.out" 2>&1 &
  login_pid=$!
  for _ in $(seq 1 50); do grep -q user_code "$work/login.out" && break; sleep 0.2; done
  code="$(sed -n 's/.*"user_code":"\([^"]*\)".*/\1/p' "$work/login.out" | head -1)"
  [ -n "$code" ] || fail "no user code to be $decision: $(cat "$work/login.out")"
  if [ "$decision" = denied ]; then q="decision=denied"; else q="expire=true"; fi
  curl -fsS -X POST "$fake/debug/device?user_code=$code&$q" >/dev/null
  if wait "$login_pid"; then fail "shipelle login succeeded after $decision"; fi
  grep -qE "denied|expired" "$work/login.out" || fail "$decision message: $(cat "$work/login.out")"
  [ ! -e "$cfg/shipelle/credentials.json" ] || fail "$decision stored credentials"
done

step "dashboard: server-rendered sign-in page, security headers and footer"
server="$E2E_SERVER"
jar="$work/jar"
page="$(curl -fsS -D "$work/headers" "$server/")"
grep -q 'href="/login"' <<<"$page" || fail "dashboard sign-in page"
grep -q 'shipelle v9.9.9 · 20' <<<"$page" || fail "dashboard footer: $page"
grep -qF '<link rel="icon" href="/favicon.svg" type="image/svg+xml">' <<<"$page" || fail "dashboard favicon svg link"
grep -qF '<link rel="icon" href="/favicon.ico" sizes="any">' <<<"$page" || fail "dashboard favicon ico link"
for s in 'Install the CLI' '/download/' 'curl -fsSL' 'SHA-256'; do
  if grep -qF "$s" <<<"$page"; then fail "the anonymous front page shows $s"; fi
done
for p in /landing /install; do
  [ "$(curl -sS -o /dev/null -w '%{http_code} %{redirect_url}' "$server$p")" = "303 $server/" ] || fail "anonymous $p is not sent to sign-in"
done
[ "$(grep -o '<script[^>]*>' <<<"$page")" = '<script src="/static/theme.js">' ] || fail "the sign-in page has a script other than /static/theme.js"
grep -qi "^content-security-policy: default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'" "$work/headers" || fail "dashboard CSP: $(cat "$work/headers")"
grep -qi '^x-frame-options: DENY' "$work/headers" || fail "dashboard frame option"
[ "$(curl -fsS "$server/favicon.svg" | sha256sum | cut -d' ' -f1)" = 2e80ede44929e6e21e31ba0f7bea4d07db61e04f628baf915a11d26ee7b5fbd2 ] || fail "favicon.svg"
[ "$(curl -fsS "$server/favicon.ico" | sha256sum | cut -d' ' -f1)" = 40b7f82debfadc88a95f23494fad06c9237a052d44a97c79c61b14902ef24c8a ] || fail "favicon.ico"
for p in /app.js /config.json; do
  [ "$(curl -sS -o /dev/null -w '%{http_code}' "$server$p")" = 404 ] || fail "$p still served"
done

step "dashboard: Clerk sign-in (faked) with the state and PKCE checked"
clerk_code() { curl -fsS "$(sed "s#http://fakeazure:8090#$E2E_FAKE#" <<<"$1")" | grep -o "code=$2_[0-9]*" | head -1 | cut -d= -f2; }
loc="$(curl -sS -c "$jar" -o /dev/null -w '%{redirect_url}' "$server/login")"
case "$loc" in http://fakeazure:8090/clerk/oauth/authorize\?*code_challenge_method=S256*) ;; *) fail "login redirect: $loc" ;; esac
state="$(printf '%s' "$loc" | sed -n 's/.*[?&]state=\([^&]*\).*/\1/p')"
[ -n "$state" ] || fail "no state in $loc"
dev_code="$(clerk_code "$loc" dev)"
[ -n "$dev_code" ] || fail "no code from the fake Clerk"
[ "$(curl -sS -b "$jar" -o /dev/null -w '%{http_code}' "$server/?code=$dev_code&state=forged")" = 400 ] || fail "forged state accepted"
[ "$(curl -sS -b "$jar" -c "$jar" -o /dev/null -w '%{http_code} %{redirect_url}' "$server/?code=$dev_code&state=$state")" = "303 $server/" ] || fail "callback does not land on the apps page"
grep -q shipelle_session "$jar" || fail "no session cookie"
[ "$(curl -sS -b "$jar" -o /dev/null -w '%{http_code} %{redirect_url}' "$server/landing")" = "303 $server/" ] || fail "signed-in /landing does not go to the apps page"
install="$(curl -fsS -b "$jar" "$server/install")"
grep -q 'Install the CLI' <<<"$install" || fail "install page panel"
grep -qF "curl -fsSL $server/download/install.sh | bash -s -- --from $server" <<<"$install" || fail "install page command"
grep -qF 'data-testid="apps-link"' <<<"$install" || fail "install page link to the apps"
page="$(curl -fsS -b "$jar" "$server/")"
grep -q 'href="/apps/e2e-app"' <<<"$page" || fail "dashboard apps: $page"
grep -Eq '<td class="detail" data-testid="detail">url:<br>replicas: [0-9]+<br>image: [^<]+</td>' <<<"$page" || fail "the Apps list row is not one url:, replicas:, image: cell: $page"
if grep -Eq 'revision: |<th>Replicas</th>' <<<"$page"; then fail "the Apps list still shows a revision or a Replicas column: $page"; fi
grep -q 'dev@example.com' <<<"$page" || fail "dashboard signed-in user"
grep -qF '<a href="/install" data-testid="install-link">Install the CLI</a>' <<<"$page" || fail "apps page header has no install link"
csrfs="$(sed -n 's/.*name="csrf" value="\([^"]*\)".*/\1/p' <<<"$page")"
csrf="${csrfs%%$'\n'*}"
[ -n "$csrf" ] || fail "no csrf token"

step "dashboard: the app page, and a form action needs its CSRF token"
app_page="$(curl -fsS -b "$jar" "$server/apps/e2e-app?since=15m")"
grep -qF 'data-src="/apps/e2e-app/logs?since=15m&amp;part=1"' <<<"$app_page" || fail "the app page does not load its logs after the page: $app_page"
grep -q 'e2e-app listening on :8080' <<<"$(curl -fsS -b "$jar" "$server/apps/e2e-app/logs?since=15m&part=1")" || fail "dashboard app logs"
min_before="$(app_field min)"
[ "$(curl -sS -b "$jar" -o /dev/null -w '%{http_code}' -d min=2 -d max=3 "$server/apps/e2e-app/scale")" = 403 ] || fail "scale without csrf"
[ "$(app_field min)" = "$min_before" ] || fail "a refused scale changed the app"
[ "$(curl -sS -b "$jar" -o /dev/null -w '%{http_code}' --data-urlencode "csrf=$csrf" -d min=2 -d max=3 "$server/apps/e2e-app/scale")" = 303 ] || fail "scale with csrf"
[ "$(app_field min)" = 2 ] && [ "$(app_field max)" = 3 ] || fail "dashboard scale did not reach the app"

step "dashboard: the backend caches in Postgres, and pages carry only the frontend script"
server_log="$("${compose[@]}" logs server 2>&1)"
grep -q '"msg":"dashboard.cache","store":"postgres"' <<<"$server_log" || fail "the dashboard cache is not Postgres"
[ "$("${compose[@]}" exec -T cache psql -U postgres -tAc "SELECT count(*) FROM app_state WHERE name = 'e2e-app'")" = 1 ] || fail "e2e-app is not in the Postgres cache"
scripts="$(grep -o '<script[^>]*>' <<<"$page")"
[ "$scripts" = $'<script src="/static/theme.js">\n<script src="/static/live.js" defer>' ] || fail "the apps page scripts: $scripts"
grep -q 'new EventSource("/events?since=" + lastVersion)' <<<"$(curl -fsS "$server/static/live.js")" || fail "live.js"

step "dashboard: SSE pushes a health change to an open stream"
curl -sS -N -b "$jar" --max-time 30 "$server/events" >"$work/events" 2>/dev/null &
events_pid=$!
sleep 1
curl -fsS -X POST "$E2E_FAKE/debug/app/e2e-app/health?health=Unhealthy" >/dev/null
curl -fsS -b "$jar" -H 'Accept: application/json' --data-urlencode "csrf=$csrf" "$server/refresh" >/dev/null || fail "refresh"
named=yes
wait_change "$work/events" e2e-app 20 || named=no
kill "$events_pid" 2>/dev/null || true
wait "$events_pid" 2>/dev/null || true
[ "$named" = yes ] || fail "no change event names e2e-app: $(cat "$work/events")"
state_fragment=""
for _ in $(seq 1 20); do
  state_fragment="$(curl -fsS -b "$jar" "$server/apps/e2e-app?part=state")"
  grep -q 'Unhealthy' <<<"$state_fragment" && break
  sleep 1
done
grep -q 'Unhealthy' <<<"$state_fragment" || fail "the state fragment is not Unhealthy"
curl -fsS -X POST "$E2E_FAKE/debug/app/e2e-app/health?health=" >/dev/null

step "dashboard: 20 concurrent Refresh requests start one collect"
sleep 3
for i in $(seq 1 20); do
  curl -fsS -o "$work/refresh.$i" -b "$jar" -H 'Accept: application/json' --data-urlencode "csrf=$csrf" "$server/refresh" &
done
wait
ids="$(cat "$work"/refresh.* | grep -o '"collect_id":[0-9]*' | sort -u)"
[ "$(wc -l <<<"$ids")" -eq 1 ] && [ "$(cat "$work"/refresh.* | grep -c collect_id)" -eq 20 ] || fail "20 refreshes were served by more than one collect: $ids"
id="${ids#*:}"
sleep 2
server_log="$("${compose[@]}" logs server 2>&1)"
[ "$(grep -c "\"msg\":\"dashboard.collect\",\"id\":$id," <<<"$server_log")" -eq 1 ] || fail "collect $id is not logged once"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" -H 'Accept: application/json' -d csrf=wrong "$server/refresh")" = 403 ] || fail "refresh without its csrf token"

step "dashboard: with Azure down the pages still load from the cache, and say the last collect failed"
curl -fsS -X POST "$E2E_FAKE/debug/arm-down?on=true" >/dev/null
sleep 3
curl -fsS -o /dev/null -b "$jar" -H 'Accept: application/json' --data-urlencode "csrf=$csrf" "$server/refresh" || fail "refresh with Azure down"
for _ in $(seq 1 10); do
  down_page="$(curl -fsS -b "$jar" "$server/")" || fail "the Apps list with Azure down"
  grep -q 'data-testid="stale"' <<<"$down_page" && break
  sleep 1
done
curl -fsS -X POST "$E2E_FAKE/debug/arm-down?on=false" >/dev/null
grep -q 'data-testid="stale"' <<<"$down_page" || fail "the Apps list does not say the last collect failed: $down_page"
grep -q 'href="/apps/e2e-app"' <<<"$down_page" || fail "the Apps list with Azure down lost e2e-app: $down_page"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" "$server/apps/e2e-app")" = 200 ] || fail "the app page with Azure down"
for _ in $(seq 1 10); do
  server_log="$("${compose[@]}" logs server 2>&1)"
  grep -q '"level":"ERROR","msg":"dashboard.collect".*the e2e fake ARM is down' <<<"$server_log" && break
  sleep 1
done
grep -q '"level":"ERROR","msg":"dashboard.collect".*the e2e fake ARM is down' <<<"$server_log" || fail "the failed collect is not logged"
curl -fsS -b "$jar" -H 'Accept: application/json' --data-urlencode "csrf=$csrf" "$server/refresh" >/dev/null
for _ in $(seq 1 15); do
  grep -q 'data-testid="stale"' <<<"$(curl -fsS -b "$jar" "$server/")" || break
  sleep 1
done
if grep -q 'data-testid="stale"' <<<"$(curl -fsS -b "$jar" "$server/")"; then fail "the stale note stayed after Azure came back"; fi

step "dashboard: an outsider is refused, and sign-out revokes the Clerk refresh token"
loc="$(curl -sS -c "$work/jar2" -o /dev/null -w '%{redirect_url}' "$server/login")"
state2="$(printf '%s' "$loc" | sed -n 's/.*[?&]state=\([^&]*\).*/\1/p')"
[ "$(curl -sS -b "$work/jar2" -o /dev/null -w '%{http_code}' "$server/?code=$(clerk_code "$loc" outsider)&state=$state2")" = 403 ] || fail "outsider signed in"
revoked_before="$(curl -fsS "$E2E_FAKE/clerk/debug/revoked")"
loc="$(curl -sS -b "$jar" -c "$jar" -o /dev/null -w '%{redirect_url}' --data-urlencode "csrf=$csrf" "$server/logout")"
[ "$loc" = "$server/signed-out" ] || fail "logout redirect: $loc"
[ "$(curl -fsS "$E2E_FAKE/clerk/debug/revoked")" != "$revoked_before" ] || fail "sign-out revoked nothing"
grep -q 'href="/login"' <<<"$(curl -fsS -b "$jar" "$server/")" || fail "still signed in after logout"

step "dashboard: sign-in, an app action, sign-out and a server restart in a real browser (Playwright, Chromium)"
copy_browser_tests
(
  cd "$browser"
  npm ci --no-audit --no-fund >/dev/null
  npx playwright install chromium >/dev/null
  SHIPELLE_E2E_URL="$server" SHIPELLE_E2E_FAKE_HOST="127.0.0.1:$E2E_FAKE_PORT" SHIPELLE_E2E_COMPOSE="$here/compose.yaml" npx playwright test
) || fail "browser test"

step "dashboard: the agent key reads the app Secrets table and Settings read-only in a browser (scripts/agent-browse.sh, the release check)"
e2e_agent_key="$(sed -n 's/^const e2eAgentKey = "\(.*\)"$/\1/p' "$here/fakeazure/main.go")"
[ ${#e2e_agent_key} -ge 32 ] || fail "no e2e agent key in fakeazure"
(umask 077 && printf 'Authorization: Bearer %s' "$e2e_agent_key" >"$work/agent.h")
out="$(SHIPELLE_AGENT_HEADER_FILE="$work/agent.h" SHIPELLE_AGENT_OUTPUT_DIR="$work/agent-browse" bash "$agent_browse" "$server" e2e-app 2>&1)" || fail "agent-browse: $out"
grep -q "^ok $server/apps/e2e-app and $server/settings read with the agent key" <<<"$out" || fail "agent-browse output: $out"
grep -q "app e2e-app: Secrets table, [1-9][0-9]* rows read" <<<"$out" || fail "agent-browse read no Secrets rows: $out"
grep -q "theme: 4 pages captured in light and dark" <<<"$out" || fail "agent-browse took no theme screenshots: $out"
[ "$(ls "$work/agent-browse"/theme-light-*.png "$work/agent-browse"/theme-dark-*.png | wc -l)" = 8 ] || fail "agent-browse theme screenshots: $(ls "$work/agent-browse")"

token() { E2E_EMAIL="$1" "$here/bin/clerk-token"; }
dev_tok="$(token dev@example.com)"
outsider_tok="$(token someone@customer.example)"
api() { curl -sS -H "X-Shipelle-Client: e2e" -H "Authorization: Bearer $1" -w '\n%{http_code}' "${@:3}" "$server$2"; }

step "API: a developer reads apps, status, logs and secret names"
grep -q '"developer":true' <<<"$(api "$dev_tok" /v1/me)" || fail "developer me"
out="$(api "$dev_tok" /v1/apps)"
grep -q '"name":"e2e-app"' <<<"$out" || fail "apps list: $out"
grep -q '"url":"https://e2e-app.dev.example.com"' <<<"$out" || fail "apps url: $out"
grep -q '"health":"Healthy"' <<<"$out" || fail "apps health: $out"
out="$(api "$dev_tok" /v1/apps/e2e-app)"
grep -q '"name":"e2e-app--d[a-z0-9]*"' <<<"$out" || fail "status revisions: $out"
grep -q '"traffic":100' <<<"$out" || fail "status traffic: $out"
out="$(api "$dev_tok" '/v1/apps/e2e-app/logs?since=15m')"
grep -q 'e2e-app listening on :8080' <<<"$out" || fail "logs: $out"
grep -q '"db-password"' <<<"$(api "$dev_tok" /v1/apps/e2e-app/secrets)" || fail "secret names"

step "API: an address outside @example.com is refused, reads included"
for p in /v1/me /v1/apps /v1/apps/e2e-app /v1/apps/e2e-app/logs /v1/apps/e2e-app/secrets /v1/apps/e2e-app/secrets/db-password; do
  out="$(api "$outsider_tok" "$p")"
  [ "$(echo "$out" | tail -1)" = "403" ] || fail "outsider $p: $out"
done
min_before="$(app_field min)"
for a in scale restart stop start; do
  out="$(api "$outsider_tok" "/v1/apps/e2e-app/$a" -X POST -H 'Content-Type: application/json' -d '{"min":2,"max":2}')"
  [ "$(echo "$out" | tail -1)" = "403" ] || fail "outsider $a: $out"
done
[ "$(app_field min)" = "$min_before" ] && [ "$(app_field running)" = "true" ] || fail "an outsider action changed the app"

step "API: an Entra token is refused"
out="$(api "$(E2E_ENTRA=true "$here/bin/clerk-token")" /v1/apps)"
[ "$(echo "$out" | tail -1)" = "401" ] || fail "entra token: $out"
grep -q "shipelle login" <<<"$out" || fail "entra token message: $out"

step "shipelle test: smoke, isolation and control through the shipelle server"
out="$("$shipelle" test 2>&1)" || fail "shipelle test: $out"
grep -q "shipelle test: 3 passed in env dev" <<<"$out" || fail "shipelle test summary: $out"
for t in smoke isolation control; do grep -q "^$t: PASS" <<<"$out" || fail "shipelle test $t: $out"; done
grep -q "isolation: FAIL reached: control" <<<"$out" || fail "control run lines: $out"
json="$("$shipelle" test --only control --json 2>/dev/null)" || fail "shipelle test --json: $json"
grep -q '"passed": true' <<<"$json" || fail "shipelle test json: $json"

step "shipelle test: an isolation run that reaches the platform fails"
curl -fsS -X POST "$E2E_FAKE/debug/isolation-result?result=1%20reached" >/dev/null
if out="$("$shipelle" test --only isolation 2>&1)"; then fail "a reached isolation run passed: $out"; fi
grep -q "^isolation: FAIL" <<<"$out" || fail "isolation failure output: $out"
curl -fsS -X POST "$E2E_FAKE/debug/isolation-result?result=all%20refused" >/dev/null

step "shipelle test: refused for an outsider"
if out="$(E2E_EMAIL=someone@customer.example "$shipelle" test --only smoke 2>&1)"; then fail "outsider shipelle test passed"; fi
grep -q "shipelle is only for @example.com" <<<"$out" || fail "outsider shipelle test message: $out"

step "deploy: examples/hello through the shipelle server, its secret as a file"
hello="$root/examples/hello"
if out="$("$shipelle" deploy --dir "$hello" --tag v0.0.1 2>&1)"; then fail "deploy with its secret unset: $out"; fi
grep -q "not set in env dev: greeting" <<<"$out" || fail "deploy missing-secret message: $out"
if curl -fsS "$E2E_FAKE/debug/app/hello" >/dev/null 2>&1; then fail "a refused deploy created the app"; fi
printf 'hi' | "$shipelle" secrets set hello greeting --stage >/dev/null
out="$("$shipelle" deploy --dir "$hello" --tag v0.0.1)" || fail "deploy: $out"
grep -q "^deployed sharedregistry.azurecr.io/shipelle-hello:v0.0.1 to hello in env dev: revision hello--d[a-z0-9]* is healthy at https://hello.apps.e2e.example.com$" <<<"$out" || fail "deploy output: $out"
grep -q '"image":"sharedregistry.azurecr.io/shipelle-hello:v0.0.1"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" || fail "deploy did not reach the app"
hello_tags() { "$shipelle" apps --json | jq -c '.[] | select(.name == "hello") | .tags'; }
[ "$(hello_tags)" = '{"group":"examples"}' ] || fail "shipelle apps --json after the deploy lacks hello's app.toml tags: $(hello_tags)"
printf 'hi' | "$shipelle" secrets set hello greeting >/dev/null || fail "secrets set hello greeting"
[ "$(hello_tags)" = '{"group":"examples"}' ] || fail "shipelle secrets set dropped hello's tags: $(hello_tags)"
json="$("$shipelle" deploy --dir "$hello" --tag v0.0.2 --json)" || fail "redeploy: $json"
grep -q '"created": false' <<<"$json" || fail "redeploy created: $json"
grep -q '"healthy": true' <<<"$json" || fail "redeploy health: $json"
grep -q '"previous": "hello--d' <<<"$json" || fail "redeploy previous: $json"
expect_out "shipelle-hello:v0.0.2" "status after redeploy" "$shipelle" status hello
[ "$(hello_tags)" = '{"group":"examples"}' ] || fail "the redeploy dropped hello's tags: $(hello_tags)"

step "domains: a public app answers at <app>.<domain>, bound with the wildcard certificate"
grep -q '"customDomains":\[{"bindingType":"SniEnabled","certificateId":"/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/managedEnvironments/dev-e2e-cae/certificates/e2e-wildcard","name":"hello.apps.e2e.example.com"}\]' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" || fail "hello is not bound: $(curl -fsS "$E2E_FAKE/debug/app/hello")"
[ "$("$shipelle" status hello | sed -n 's/^url  *//p' | head -1)" = "https://hello.apps.e2e.example.com" ] || fail "status does not list hello.apps.e2e.example.com first: $("$shipelle" status hello)"
out="$("$shipelle" domains sync)" || fail "domains sync: $out"
grep -q "^hello: unchanged https://hello.apps.e2e.example.com$" <<<"$out" || fail "domains sync output: $out"
own="$work/own"
mkdir -p "$own/deploy"
sed 's/^name = "hello"/name = "shipelle"/' "$hello/deploy/app.toml" >"$own/deploy/app.toml"
if out="$("$shipelle" deploy --dir "$own" --tag v0.0.1 2>&1)"; then fail "deployed the shipelle server itself: $out"; fi
grep -q "it is protected (the shipelle server itself)" <<<"$out" || fail "own-app refusal: $out"
if out="$("$shipelle" stop shipelle 2>&1)"; then fail "stopped the shipelle server itself: $out"; fi
grep -q "refusing to stop shipelle: it is protected (the shipelle server itself)" <<<"$out" || fail "own-app stop refusal: $out"
if out="$(E2E_EMAIL=someone@customer.example "$shipelle" deploy --dir "$hello" --tag v0.0.3 2>&1)"; then fail "outsider deploy allowed"; fi
grep -q "shipelle is only for @example.com" <<<"$out" || fail "outsider deploy message: $out"

step "several apps in one repo: shipelle deploy --config deploys two apps from one directory with two config files"
multi="$work/multi"
mkdir -p "$multi/deploy"
for a in web worker; do
  sed -e "s/^name = \"hello\"/name = \"multi-$a\"/" -e '/^secrets = /d' -e '/^GREETING_FILE = /d' "$hello/deploy/app.toml" >"$multi/deploy/$a.toml"
done
for a in web worker; do
  expect_out "^name *multi-$a$" "config --config deploy/$a.toml" sh -c 'cd "$1" && "$2" config --config "deploy/$3.toml"' _ "$multi" "$shipelle" "$a"
  out="$(cd "$multi" && "$shipelle" deploy --config "deploy/$a.toml" --tag v0.0.1)" || fail "deploy --config deploy/$a.toml: $out"
  grep -q "^deployed sharedregistry.azurecr.io/shipelle-hello:v0.0.1 to multi-$a in env dev: revision multi-$a--d[a-z0-9]* is healthy" <<<"$out" || fail "deploy --config $a output: $out"
  grep -q '"image":"sharedregistry.azurecr.io/shipelle-hello:v0.0.1"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/multi-$a")" || fail "deploy --config did not reach multi-$a"
done
if out="$(cd "$multi" && "$shipelle" deploy --dir . --config deploy/web.toml --tag v0.0.2 2>&1)"; then fail "deploy took --dir and --config: $out"; fi
grep -q "give --dir or --config, not both" <<<"$out" || fail "--dir with --config refusal: $out"
if out="$(cd "$multi" && "$shipelle" deploy --image multi-worker:v1 --config deploy/web.toml 2>&1)"; then fail "deploy --image for another app than the --config file's: $out"; fi
grep -q "names app multi-web" <<<"$out" || fail "--image/--config mismatch refusal: $out"
"$shipelle" destroy multi-web --confirm multi-web >/dev/null || fail "destroy multi-web"
"$shipelle" destroy multi-worker --confirm multi-worker >/dev/null || fail "destroy multi-worker"

step "release command: shipelle deploy runs [deploy] release_command in the new image before the revision serves; a failing or hung one fails the deploy"
rel="$work/release"
mkdir -p "$rel/deploy"
relcfg() {
  sed -e 's/^name = "hello"/name = "relapp"/' -e '/^secrets = /d' -e '/^GREETING_FILE = /d' "$hello/deploy/app.toml" >"$rel/deploy/relapp.toml"
  if [ -n "$1" ]; then printf '\n[deploy]\nrelease_command = %s\n' "$1" >>"$rel/deploy/relapp.toml"; fi
}
relapp() { curl -fsS "$E2E_FAKE/debug/app/relapp"; }
printf 'tok' | "$shipelle" secrets set relapp token --stage >/dev/null || fail "stage relapp's secret"
relcfg '["/bin/sh", "-c", "echo migrated"]'
expect_out '^release */bin/sh -c "echo migrated"$' "shipelle config shows the release command" "$shipelle" config --config "$rel/deploy/relapp.toml"
out="$("$shipelle" deploy --config "$rel/deploy/relapp.toml" --tag v0.0.1)" || fail "deploy with a release command: $out"
grep -q "^deployed sharedregistry.azurecr.io/shipelle-hello:v0.0.1 to relapp in env dev: revision relapp--d[a-z0-9]* is healthy" <<<"$out" || fail "release deploy output: $out"
jq -e '.initContainers | length == 1 and .[0].name == "release" and .[0].image == "sharedregistry.azurecr.io/shipelle-hello:v0.0.1" and .[0].command == ["/bin/sh","-c","echo migrated"] and (.[0].env | any(.name == "TOKEN" and .secretRef == "token"))' <<<"$(relapp)" >/dev/null || fail "the release init container: $(relapp)"
good_rev="$(relapp | jq -r .rev)"
relcfg '["/bin/false"]'
if out="$("$shipelle" deploy --config "$rel/deploy/relapp.toml" --tag v0.0.2 2>&1)"; then fail "a failing release command deployed: $out"; fi
grep -q "is not healthy: it is Unhealthy (state Failed); rolled back: revision relapp--$good_rev serves all traffic; relapp--[a-z0-9]* is deactivated; its release command runs first in each replica" <<<"$out" || fail "failing release message: $out"
jq -e --arg rev "$good_rev" '.rev == $rev and .image == "sharedregistry.azurecr.io/shipelle-hello:v0.0.1" and .failedHow == "failed" and .activeRevisionsMode == "Multiple" and .traffic == [{"revisionName": ("relapp--" + $rev), "weight": 100}] and .deactivated == ("relapp--" + .failedRev)' <<<"$(relapp)" >/dev/null || fail "the failed deploy did not roll back to the previous revision: $(relapp)"
st="$("$shipelle" status relapp --json)" || fail "shipelle status relapp after a failed deploy: $st"
jq -e --arg rev "relapp--$good_rev" '[.revisions[] | select(.name == $rev and .traffic == 100 and .health == "Healthy")] | length == 1' <<<"$st" >/dev/null || fail "shipelle status does not show the last healthy revision at 100%: $st"
jq -e --arg rev "relapp--$good_rev" '[.revisions[] | select(.name != $rev and .traffic != 0)] | length == 0' <<<"$st" >/dev/null || fail "shipelle status shows traffic on a revision other than the last healthy one: $st"
relcfg '["/bin/sh", "-c", "sleep 3600"]'
if out="$("$shipelle" deploy --config "$rel/deploy/relapp.toml" --tag v0.0.3 --timeout 12s 2>&1)"; then fail "a hung release command deployed: $out"; fi
grep -q "still unknown (state Activating) after 12s; rolled back: revision relapp--$good_rev serves all traffic" <<<"$out" || fail "hung release message: $out"
relcfg ''
out="$("$shipelle" deploy --config "$rel/deploy/relapp.toml" --tag v0.0.4)" || fail "deploy without a release command: $out"
jq -e '(.initContainers // []) | length == 0' <<<"$(relapp)" >/dev/null || fail "removing release_command left the init container: $(relapp)"
"$shipelle" destroy relapp --confirm relapp >/dev/null || fail "destroy relapp"

step "deploy: extra internal ports, as fly [[services]]"
sed -e 's/^name = "hello"/name = "grpcapp"/' -e '/^secrets = /d' -e '/^GREETING_FILE = /d' "$hello/deploy/app.toml" >"$rel/deploy/grpcapp.toml"
printf '\n[[ports]]\nport = 9090\nname = "grpc"\n' >>"$rel/deploy/grpcapp.toml"
grpcapp() { curl -fsS "$E2E_FAKE/debug/app/grpcapp"; }
expect_out '^ports *9090/tcp grpc [(]internal: grpcapp:9090[)]$' "shipelle config shows the extra port" "$shipelle" config --config "$rel/deploy/grpcapp.toml"
out="$("$shipelle" deploy --config "$rel/deploy/grpcapp.toml" --tag v0.0.1)" || fail "deploy with an extra port: $out"
jq -e '.additionalPortMappings == [{"external":false,"targetPort":9090,"exposedPort":9090}]' <<<"$(grpcapp)" >/dev/null || fail "the extra port mapping: $(grpcapp)"
expect_out '^port *9090/tcp internal: other shipelle apps dial grpcapp:9090$' "shipelle status shows the extra port" "$shipelle" status grpcapp
sed -i '/^\[\[ports\]\]/,$d' "$rel/deploy/grpcapp.toml"
out="$("$shipelle" deploy --config "$rel/deploy/grpcapp.toml" --tag v0.0.2)" || fail "deploy without ports: $out"
jq -e '(.additionalPortMappings // []) | length == 0' <<<"$(grpcapp)" >/dev/null || fail "removing [[ports]] left the mapping: $(grpcapp)"
"$shipelle" destroy grpcapp --confirm grpcapp >/dev/null || fail "destroy grpcapp"

step "volumes: shipelle volumes create, list and destroy, and [[mounts]] in deploy/app.toml, as fly volumes"
vol="$work/vol"
mkdir -p "$vol/deploy"
sed -e 's/^name = "hello"/name = "volapp"/' -e '/^secrets = /d' -e '/^GREETING_FILE = /d' "$hello/deploy/app.toml" >"$vol/deploy/app.toml"
printf '\n[[mounts]]\nsource = "data"\ndestination = "/data"\n' >>"$vol/deploy/app.toml"
volapp() { curl -fsS "$E2E_FAKE/debug/app/volapp"; }
volumes() { curl -fsS "$E2E_FAKE/debug/volumes"; }
if out="$("$shipelle" deploy --dir "$vol" --tag v0.0.1 2>&1)"; then fail "deploy mounted a missing volume: $out"; fi
grep -q "shipelle volumes create data -a volapp" <<<"$out" || fail "missing volume refusal: $out"
expect_out "created volume data (2 GB) for app volapp in env dev" "volumes create" "$shipelle" volumes create data -a volapp --size 2
if out="$("$shipelle" volumes create data -a volapp 2>&1)"; then fail "a second create: $out"; fi
grep -q "already exists" <<<"$out" || fail "second create refusal: $out"
jq -e '.shares["volapp-data"] == 2 and .storages["volapp-data"] == "volapp-data"' <<<"$(volumes)" >/dev/null || fail "the share and its environment storage: $(volumes)"
out="$("$shipelle" deploy --dir "$vol" --tag v0.0.1)" || fail "deploy with a mount: $out"
jq -e '(.volumes | any(.name == "vol-data" and .storageType == "AzureFile" and .storageName == "volapp-data")) and (.volumeMounts | any(.volumeName == "vol-data" and .mountPath == "/data"))' <<<"$(volapp)" >/dev/null || fail "the app does not mount the volume: $(volapp)"
expect_out "^data  *2GB  */data  *ready$" "volumes list shows the mount" "$shipelle" volumes list -a volapp
if out="$("$shipelle" volumes destroy data -a volapp --confirm data 2>&1)"; then fail "destroyed a mounted volume: $out"; fi
grep -q "mounted at /data" <<<"$out" || fail "mounted refusal: $out"
sed -i '/^\[\[mounts\]\]/,$d' "$vol/deploy/app.toml"
out="$("$shipelle" deploy --dir "$vol" --tag v0.0.2)" || fail "deploy without the mount: $out"
jq -e '(.volumes // []) | all(.storageType != "AzureFile")' <<<"$(volapp)" >/dev/null || fail "removing [[mounts]] left the volume mounted: $(volapp)"
expect_out "^data  *2GB  *-  *ready$" "the unmounted volume keeps its data" "$shipelle" volumes list -a volapp
if out="$("$shipelle" volumes destroy data -a volapp </dev/null 2>&1)"; then fail "destroy without a confirm: $out"; fi
grep -qE -- "nothing destroyed|--confirm data" <<<"$out" || fail "destroy without a confirm: $out"
expect_out "destroyed volume data of app volapp in env dev" "volumes destroy" "$shipelle" volumes destroy data -a volapp --confirm data
jq -e '.shares["volapp-data"] == null and .storages["volapp-data"] == null' <<<"$(volumes)" >/dev/null || fail "destroy left the share or its storage: $(volumes)"
"$shipelle" volumes create logs -a volapp >/dev/null || fail "volumes create logs"
expect_out "removed 1 volume(s) of volapp and their data: logs" "shipelle destroy removes the app's volumes" "$shipelle" destroy volapp --confirm volapp
jq -e '.shares == {} and .storages == {}' <<<"$(volumes)" >/dev/null || fail "shipelle destroy left a volume: $(volumes)"

step "agent: shipelle --skill alone deploys examples/hello (the deploy topic's flow, run as written)"
skill="$("$shipelle" --skill)"
[ "${skill%%$'\n'*}" = "---" ] || fail "shipelle --skill has no frontmatter"
grep -qx 'name: shipelle' <<<"$skill" || fail "shipelle --skill has no name"
help_deploy="$("$shipelle" help deploy)" || fail "shipelle help deploy"
flow="$(awk '/^```sh$/{f=1;next} /^```$/{if(f)exit} f' <<<"$help_deploy")"
grep -qF -- "$(echo "$flow" | grep 'shipelle deploy')" <<<"$skill" || fail "the deploy flow is not in shipelle --skill"
grep -q '^shipelle deploy --tag' <<<"$flow" || fail "deploy flow: $flow"
mkdir -p "$work/agent-bin"
cp "$work/shipelle" "$work/agent-bin/shipelle"
out="$(cd "$root" && PATH="$work/agent-bin:$PATH" GREETING=hi-agent TAG=v0.0.9 sh -e -c "$flow" 2>&1)" || fail "the skill's deploy flow failed: $out"
case "$out" in *hi-agent*) fail "the flow printed the secret value" ;; esac
grep -q '"image":"sharedregistry.azurecr.io/shipelle-hello:v0.0.9"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" || fail "the skill's flow did not deploy v0.0.9: $out"
[ "$(vault_value hello--greeting)" = "hi-agent" ] || fail "the skill's flow did not set the greeting"
"$shipelle" skill install --dir "$work" | grep -c '^wrote ' | grep -qx 3 || fail "skill install"

step "fly flow: shipelle apps create, shipelle auth docker, docker push, shipelle deploy --image"
out="$("$shipelle" apps create hello)" || fail "apps create: $out"
grep -q "images go to exampleregistry.azurecr.io/apps/hello" <<<"$out" || fail "apps create output: $out"
mkdir -p "$work/docker-bin"
cat >"$work/docker-bin/docker" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$DOCKER_LOG"
if [ "$1" = login ]; then cat >>"$DOCKER_LOG.stdin"; fi
echo "Login Succeeded"
EOF
chmod +x "$work/docker-bin/docker"
export DOCKER_LOG="$work/docker.log"
out="$(PATH="$work/docker-bin:$PATH" "$shipelle" auth docker)" || fail "auth docker: $out"
grep -q '^login exampleregistry.azurecr.io --username shipellepush-[0-9]*-[0-9a-f]* --password-stdin$' "$DOCKER_LOG" || fail "docker login args: $(cat "$DOCKER_LOG")"
grep -q '^e2e-push-shipellepush-' "$DOCKER_LOG.stdin" || fail "the password did not reach docker's stdin"
case "$out" in *e2e-push-*) fail "auth docker printed the password" ;; esac
grep -q "may push exampleregistry.azurecr.io/apps/\*" <<<"$out" || fail "auth docker output: $out"
reg="$(curl -fsS "$E2E_FAKE/debug/registry")"
grep -q '"scopeMapId":"/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.ContainerRegistry/registries/exampleregistry/scopeMaps/shipelle-apps-push"' <<<"$reg" || fail "token scope map: $reg"
grep -q '"expiry":"20[0-9-]*T[0-9:]*Z"' <<<"$reg" || fail "token expiry: $reg"
if json="$(PATH="$work/docker-bin:$PATH" "$shipelle" auth docker --json)"; then case "$json" in *e2e-push-*) fail "auth docker --json printed the password" ;; esac; else fail "auth docker --json"; fi
out="$(cd "$root/examples/hello" && "$shipelle" deploy --image hello:v1.0.0)" || fail "deploy --image: $out"
grep -q '"image":"exampleregistry.azurecr.io/apps/hello:v1.0.0"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" || fail "deploy --image did not reach the app: $out"
if out="$(cd "$root/examples/hello" && "$shipelle" deploy --image other:v1 2>&1)"; then fail "deploy --image for another app"; fi
curl -fsS -X POST "$E2E_FAKE/debug/registry/apps/hello" >/dev/null || fail "the fake registry did not take the pushed apps/hello"

step "pipeline: shipelle tokens create, then SHIPELLE_API_TOKEN alone pushes and deploys hello, as FLY_API_TOKEN"
tok="$("$shipelle" tokens create hello --name e2e-ci --expiry 1d 2>"$work/token.err")" || fail "tokens create: $(cat "$work/token.err")"
grep -q '^shipelledt_[0-9a-f]\{16\}_[A-Za-z0-9_-]\{43\}$' <<<"$tok" || fail "token shape: $tok"
grep -q "shown only now" "$work/token.err" || fail "tokens create warning: $(cat "$work/token.err")"
case "$(cat "$work/token.err")" in *"$tok"*) fail "tokens create printed the token twice" ;; esac
tok_id="$(cut -d_ -f2 <<<"$tok")"
stored="$(vault_value "shipelletoken--$tok_id")"
grep -q "\"hash\":\"$(printf '%s' "$tok" | sha256sum | cut -d' ' -f1)\"" <<<"$stored" || fail "the vault does not hold the token's hash: $stored"
if holds_token "$stored" "$tok"; then fail "the vault holds the token itself"; fi
grep -q '"app":"hello"' <<<"$stored" || fail "stored token app: $stored"
expect_out "$tok_id  *e2e-ci  *deploy  *dev@example.com" "tokens list" "$shipelle" tokens list hello
case "$("$shipelle" tokens list hello --json)" in *"$tok"*|*hash*) fail "tokens list returned the token or its hash" ;; esac
mkdir -p "$work/push-bin" "$work/pipe-home"
cat >"$work/push-bin/docker" <<'EOF'
#!/bin/sh
set -e
case "$1" in
login) printf '%s' "$4" >"$PUSH_STATE.user"; cat >"$PUSH_STATE.pass"; echo "Login Succeeded" ;;
push)
  path="${2#*/}"; repo="${path%:*}"; tag="${path##*:}"
  bearer="$(curl -fsS -u "$(cat "$PUSH_STATE.user"):$(cat "$PUSH_STATE.pass")" "$E2E_FAKE/acr/oauth2/token?service=exampleregistry.azurecr.io&scope=repository:$repo:push" | jq -r .access_token)"
  curl -fsS -X PUT -H "Authorization: Bearer $bearer" "$E2E_FAKE/acr/v2/$repo/manifests/$tag" ;;
*) exit 2 ;;
esac
EOF
chmod +x "$work/push-bin/docker"
pipe() { env -i PATH="$work/push-bin:$PATH" HOME="$work/pipe-home" SHIPELLE_SERVER_URL="$SHIPELLE_SERVER_URL" SHIPELLE_API_TOKEN="$tok" PUSH_STATE="$work/push" E2E_FAKE="$E2E_FAKE" "$@"; }
out="$(cd "$root/examples/hello" && pipe "$E2E_SHIPELLE_BIN" auth docker 2>&1)" || fail "pipeline auth docker: $out"
grep -q "may push exampleregistry.azurecr.io/apps/hello only" <<<"$out" || fail "pipeline auth docker output: $out"
reg="$(curl -fsS "$E2E_FAKE/debug/registry")"
jq -e '.scopeMaps["shipelle-app-hello-push"] == ["repositories/apps/hello/content/read","repositories/apps/hello/content/write","repositories/apps/hello/metadata/read"]' <<<"$reg" >/dev/null || fail "the app scope map: $reg"
pipe docker push exampleregistry.azurecr.io/apps/hello:e2e-sha1 || fail "pipeline docker push apps/hello"
if pipe docker push exampleregistry.azurecr.io/apps/other:e2e-sha1 2>/dev/null; then fail "the deploy token's docker login pushed apps/other"; fi
jq -e '.pushed | index("apps/hello:e2e-sha1") != null and index("apps/other:e2e-sha1") == null' <<<"$(curl -fsS "$E2E_FAKE/debug/registry")" >/dev/null || fail "pushes: $(curl -fsS "$E2E_FAKE/debug/registry")"
out="$(cd "$root/examples/hello" && pipe "$E2E_SHIPELLE_BIN" deploy --image hello:e2e-sha1 2>&1)" || fail "pipeline deploy --image: $out"
grep -q '"image":"exampleregistry.azurecr.io/apps/hello:e2e-sha1"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" || fail "the pipeline deploy did not reach the app: $out"
{ cat "$root/examples/hello/deploy/app.toml"; printf '\n[deploy]\nrelease_command = ["/hello", "migrate"]\n'; } >"$work/hello-release.toml"
out="$(cd "$root/examples/hello" && pipe "$E2E_SHIPELLE_BIN" deploy --image hello:e2e-sha1 --config "$work/hello-release.toml" 2>&1)" || fail "pipeline deploy with a release command: $out"
jq -e '.initContainers[0].name == "release" and .initContainers[0].command == ["/hello","migrate"] and .initContainers[0].image == "exampleregistry.azurecr.io/apps/hello:e2e-sha1"' <<<"$(curl -fsS "$E2E_FAKE/debug/app/hello")" >/dev/null || fail "the deploy token's deploy did not run the release command: $(curl -fsS "$E2E_FAKE/debug/app/hello")"
out="$(pipe "$E2E_SHIPELLE_BIN" status hello 2>&1)" || fail "pipeline status: $out"

step "pipeline: the deploy token is refused for another app, secrets, exec, destroy, scale, db and tokens"
refused() {
  local out
  if out="$(pipe "$E2E_SHIPELLE_BIN" "$@" </dev/null 2>&1)"; then fail "the deploy token ran: shipelle $*: $out"; fi
  grep -q "may only deploy, push images for, prove the health of and read the status of hello" <<<"$out" || fail "shipelle $* refusal: $out"
}
refused status e2e-app
refused secrets list hello
refused secrets get hello greeting --reveal
refused logs hello
refused destroy hello --confirm hello
refused scale hello --min 0 --max 1
refused restart hello
refused db list
refused tokens list hello
refused tokens create hello
refused tokens revoke hello "$tok_id"
if out="$(pipe "$E2E_SHIPELLE_BIN" exec hello -- true </dev/null 2>&1)"; then fail "the deploy token ran exec: $out"; fi
if out="$(pipe "$E2E_SHIPELLE_BIN" auth docker --app other 2>&1)"; then fail "the deploy token got a push token for other: $out"; fi
grep -q "may only deploy" <<<"$out" || fail "auth docker --app other refusal: $out"

step "pipeline: a deploy token created with --logs reads the logs of its own app only"
ltok="$("$shipelle" tokens create e2e-app --logs --name e2e-logs --expiry 1d 2>/dev/null)" || fail "tokens create --logs"
ltok_id="$(cut -d_ -f2 <<<"$ltok")"
expect_out "$ltok_id  *e2e-logs  *deploy, logs  *dev@example.com" "tokens list shows the logs permission" "$shipelle" tokens list e2e-app
logs_pipe() { env -i PATH="$PATH" HOME="$work/pipe-home" SHIPELLE_SERVER_URL="$SHIPELLE_SERVER_URL" SHIPELLE_API_TOKEN="$ltok" "$E2E_SHIPELLE_BIN" "$@" </dev/null 2>&1; }
out="$(logs_pipe logs e2e-app)" || fail "logs with a --logs token: $out"
grep -q "e2e-app listening on :8080" <<<"$out" || fail "logs with a --logs token: $out"
if out="$(logs_pipe logs hello)"; then fail "a --logs token read the logs of another app: $out"; fi
grep -q "may only deploy, push images for, prove the health of and read the status and logs of e2e-app" <<<"$out" || fail "logs of another app refusal: $out"
"$shipelle" tokens revoke e2e-app "$ltok_id" >/dev/null || fail "revoke the --logs token"

step "pipeline: a revoked deploy token is refused"
expect_out "revoked deploy token $tok_id of app hello" "tokens revoke" "$shipelle" tokens revoke hello "$tok_id"
if out="$(pipe "$E2E_SHIPELLE_BIN" status hello 2>&1)"; then fail "a revoked token still reads status"; fi
grep -q "revoked or unknown" <<<"$out" || fail "revoked token message: $out"
tok2="$("$shipelle" tokens create hello --name e2e-destroy 2>/dev/null)" || fail "second token"
tok2_id="$(cut -d_ -f2 <<<"$tok2")"

step "secrets: a secrets token pushes with shipelle secrets import and is refused get, export and deploy; a deploy token is refused import; export round-trips"
stok="$("$shipelle" tokens create hello --scope secrets --name e2e-infisical --expiry 1d 2>/dev/null)" || fail "tokens create --scope secrets"
stok_id="$(cut -d_ -f2 <<<"$stok")"
expect_out "$stok_id  *e2e-infisical  *secrets  *dev@example.com" "tokens list shows the secrets scope" "$shipelle" tokens list hello
spipe() { env -i PATH="$PATH" HOME="$work/pipe-home" SHIPELLE_SERVER_URL="$SHIPELLE_SERVER_URL" SHIPELLE_API_TOKEN="$stok" "$@"; }
out="$(printf 'E2E_PUSHED=from-infisical\n' | spipe "$E2E_SHIPELLE_BIN" secrets import hello --stage 2>&1)" || fail "secrets token import: $out"
[ "$(vault_value hello--e2e-pushed)" = "from-infisical" ] || fail "the secrets token's import did not reach the vault"
if out="$(spipe "$E2E_SHIPELLE_BIN" secrets get hello E2E_PUSHED --reveal </dev/null 2>&1)"; then fail "the secrets token ran secrets get"; fi
case "$out" in *from-infisical*) fail "secrets get with a secrets token printed a value" ;; esac
if out="$(spipe "$E2E_SHIPELLE_BIN" secrets export hello --reveal </dev/null 2>&1)"; then fail "the secrets token ran secrets export"; fi
case "$out" in *from-infisical*) fail "secrets export with a secrets token printed a value" ;; esac
if out="$(cd "$root/examples/hello" && spipe "$E2E_SHIPELLE_BIN" deploy --image hello:e2e-sha1 2>&1)"; then fail "the secrets token deployed: $out"; fi
grep -q "secrets token" <<<"$out" || fail "secrets token deploy refusal: $out"
if out="$(printf 'X=y\n' | env -i PATH="$PATH" HOME="$work/pipe-home" SHIPELLE_SERVER_URL="$SHIPELLE_SERVER_URL" SHIPELLE_API_TOKEN="$tok2" "$E2E_SHIPELLE_BIN" secrets import hello --stage 2>&1)"; then fail "a deploy token imported secrets: $out"; fi
"$shipelle" secrets export hello --reveal >"$work/hello.env" || fail "secrets export"
grep -qx "E2E_PUSHED=from-infisical" "$work/hello.env" || fail "export lacks the pushed secret"
before="$("$shipelle" secrets list hello --json)"
"$shipelle" secrets import hello --stage <"$work/hello.env" >/dev/null || fail "import the export"
[ "$("$shipelle" secrets list hello --json)" = "$before" ] || fail "export piped to import changed a digest"
if SHIPELLE_NO_REVEAL=1 "$shipelle" secrets export hello --reveal >/dev/null 2>&1; then fail "export ran under SHIPELLE_NO_REVEAL"; fi
if "$shipelle" secrets export hello >"$work/unrevealed.env" 2>/dev/null; then fail "export into a file without --reveal"; fi
[ ! -s "$work/unrevealed.env" ] || fail "export without --reveal wrote values"
"$shipelle" secrets unset hello E2E_PUSHED --stage >/dev/null || fail "unset the pushed secret"
"$shipelle" tokens revoke hello "$stok_id" >/dev/null || fail "revoke the secrets token"

step "agents: an operator-only key is refused to an agent and withheld from its export; a person reads it"
markers=(-u CLAUDECODE -u CURSOR_AGENT -u GEMINI_CLI -u CODEX_SANDBOX -u SATELLE_SESSION -u AI_AGENT -u SHIPELLE_AGENT)
person() { env "${markers[@]}" "$shipelle" "$@"; }
agent() { env "${markers[@]}" SHIPELLE_AGENT=e2e-agent "$shipelle" "$@"; }
printf 'opval-e2e-9' | person secrets set hello OP_ONLY_E2E --stage --operator-only >/dev/null || fail "set --operator-only"
grep -q "OP_ONLY_E2E.*(operator only)" <<<"$(person secrets list hello)" || fail "list does not mark the operator-only key: $(person secrets list hello)"
if out="$(agent secrets get hello OP_ONLY_E2E --reveal 2>&1)"; then fail "an agent read an operator-only key"; fi
grep -q "operator only" <<<"$out" || fail "agent refusal: $out"
case "$out" in *opval-e2e-9*) fail "the refusal printed the value" ;; esac
[ "$(person secrets get hello OP_ONLY_E2E --reveal)" = "opval-e2e-9" ] || fail "a person could not read an operator-only key"
agent secrets export hello --reveal >"$work/agent.env" 2>"$work/agent.err" || fail "agent export: $(cat "$work/agent.err")"
if grep -q "OP_ONLY_E2E\|opval-e2e-9" "$work/agent.env"; then fail "the agent's export carried the operator-only key"; fi
grep -q "withheld from this agent run.*op-only-e2e" "$work/agent.err" || fail "the agent's export does not name the withheld key: $(cat "$work/agent.err")"
if out="$(agent secrets access hello OP_ONLY_E2E --all 2>&1)"; then fail "an agent opened an operator-only key"; fi
grep -q "a person does that" <<<"$out" || fail "agent open refusal: $out"
grep -q '"effective"' <<<"$(agent settings --json)" || fail "shipelle settings --json"
grep -q "e2e-agent" <<<"$(agent settings)" || fail "shipelle settings does not name the agent"
person secrets unset hello OP_ONLY_E2E --stage >/dev/null || fail "unset the operator-only key"

step "destroy: refused without confirmation, done with --confirm"
if "$shipelle" destroy e2e-app </dev/null >/dev/null 2>&1; then fail "destroy without --confirm"; fi
curl -fsS "$E2E_FAKE/debug/app/e2e-app" >/dev/null || fail "app gone before confirm"
expect_out "destroyed e2e-app" "destroy output" "$shipelle" destroy e2e-app --confirm e2e-app
if curl -fsS "$E2E_FAKE/debug/app/e2e-app" >/dev/null 2>&1; then fail "app still there"; fi
if "$shipelle" restart e2e-app >/dev/null 2>&1; then fail "restart of a destroyed app"; fi
left="$("$shipelle" secrets list e2e-app)" || fail "secrets list after destroy: $left"
if grep -v '(global)' <<<"$left" | grep -q 'sha256:'; then fail "destroy left the app's secrets: $left"; fi
expect_out "removed the registry repository exampleregistry.azurecr.io/apps/hello" "destroy removes the pushed repository" "$shipelle" destroy hello --confirm hello
reg="$(curl -fsS "$E2E_FAKE/debug/registry")"
grep -q '"apps/hello"' <<<"$(jq -c '.repos' <<<"$reg")" && fail "apps/hello is still in the registry: $reg"
grep -q '"removed":\["apps/hello"\]' <<<"$reg" || fail "apps/hello was not removed: $reg"
jq -e '.tokens | keys | map(select(startswith("shipelledel-"))) | length == 0' <<<"$reg" >/dev/null || fail "a delete token was left: $reg"
jq -e '.scopeMaps["shipelle-app-hello-push"] == null' <<<"$reg" >/dev/null || fail "destroy left the app's push scope map: $reg"
if vault_value "shipelletoken--$tok2_id" >/dev/null 2>&1; then fail "destroy left hello's deploy token"; fi
if out="$(SHIPELLE_API_TOKEN="$tok2" "$E2E_SHIPELLE_BIN" status hello 2>&1)"; then fail "a token of a destroyed app still works: $out"; fi

. "$here/sandbox.sh"

step "outsider: an address outside @example.com may neither list names nor write"
if out="$(E2E_EMAIL=someone@customer.example "$shipelle" secrets list e2e-app 2>&1)"; then fail "outsider list of names allowed"; fi
grep -q "shipelle is only for @example.com" <<<"$out" || fail "outsider list message: $out"
if out="$(printf 'x' | E2E_EMAIL=someone@customer.example "$shipelle" secrets set e2e-app outsider-one 2>&1)"; then fail "outsider set allowed"; fi
grep -q "shipelle is only for @example.com" <<<"$out" || fail "outsider message: $out"

step "unverified: a Clerk token whose email is not verified is refused"
if out="$(E2E_VERIFIED=false "$shipelle" secrets list e2e-app 2>&1)"; then fail "unverified token allowed"; fi
grep -q "is not verified" <<<"$out" || fail "unverified message: $out"

step "entra: the shipelle CLI with an Entra token is refused"
if out="$(E2E_ENTRA=true "$shipelle" secrets list e2e-app 2>&1)"; then fail "entra token allowed"; fi
grep -q "shipelle login" <<<"$out" || fail "entra message: $out"

step "no token: refused"
code="$(curl -s -o /dev/null -w '%{http_code}' -H "X-Shipelle-Client: e2e" "$E2E_SERVER/v1/apps/e2e-app/secrets")"
[ "$code" = "401" ] || fail "no token: $code"

step "audit: changes logged with the caller, never a value"
"${compose[@]}" logs server >"$work/server.log" 2>&1
grep -q '"msg":"secret.set"' "$work/server.log" || fail "no secret.set audit line"
grep -q '"msg":"secret.read"' "$work/server.log" || fail "no secret.read audit line"
for a in app.scale app.restart app.stop app.start app.destroy app.deploy app.create registry.token exec.start exec.end test.start token.create token.revoke volume.create volume.destroy; do
  grep -q "\"msg\":\"$a\",\"caller\":\"dev@example.com\"" "$work/server.log" || fail "no $a audit line"
done
grep -q '"caller":"dev@example.com"' "$work/server.log" || fail "no caller in audit"
grep -q '"msg":"denied","caller":"someone@customer.example"' "$work/server.log" || fail "no denied line for the outsider"
if grep -q -e "$value" -e "k=1" -e "region-two" -e "e2e-push-" -e "$tok" -e "$tok2" -e "$ltok" "$work/server.log"; then fail "a value or a deploy token reached the server log"; fi
grep -q "\"msg\":\"app.deploy\",\"caller\":\"token:$tok_id (hello)\"" "$work/server.log" || fail "the pipeline deploy is not logged with its token"
[ "$(grep -c "\"msg\":\"denied\",\"caller\":\"token:$tok_id (hello)\"" "$work/server.log")" -ge 10 ] || fail "the token refusals are not logged"
grep -q '"msg":"app.deploy","caller":"dev@example.com".*"image":"sharedregistry.azurecr.io/shipelle-hello:v0.0.1".*"revision":"hello--d' "$work/server.log" || fail "app.deploy lacks the image or revision"
grep -q '"msg":"app.deploy refused".*"app":"shipelle"' "$work/server.log" || fail "no refusal line for the own-app deploy"
grep -q '"msg":"exec.start".*"replica":"e2e-app--d[a-z0-9]*-abc"' "$work/server.log" || fail "exec.start lacks the replica"
grep -q '"msg":"exec.token".*"app":"e2e-app"' "$work/server.log" || fail "the exec token retry was not logged"
grep -q '"msg":"test.start".*"test":"control","job":"dev-isolation-job".*"control":"1"' "$work/server.log" || fail "test.start lacks the control run"
if grep -q -e "hello from exec" -e "piped-one" -e "json-mode" -e "to-stderr" "$work/server.log"; then fail "exec content reached the server log"; fi
grep -q '"msg":"exec.start","caller":"dev@example.com".*"app":"e2e-box".*"type":"sandbox"' "$work/server.log" || fail "exec in a sandbox is not logged with the caller"
if grep -q -e "box-secret-e2e" -e "box-stderr" "$work/server.log"; then fail "a secret or the exec content of a sandbox reached the server log"; fi
if grep -q "ZTJlLXN0b3JhZ2Uta2V5LW5ldmVyLWxvZ2dlZA==" "$work/server.log"; then fail "the storage account key reached the server log"; fi

. "$here/smallest.sh"

echo "E2E PASS"
