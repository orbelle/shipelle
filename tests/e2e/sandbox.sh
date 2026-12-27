boxes() { curl -fsS http://127.0.0.1:18090/debug/sandboxes; }
box_status() { "$shipelle" status e2e-box --json | jq -r "$1"; }

step "sandbox: shipelle deploy runs an image as a sandbox, and shipelle status shows it"
box="$work/box"
mkdir -p "$box/deploy"
printf 'version = 1\ntype = "sandbox"\nname = "e2e-box"\nimage = "e2e-box"\ncpu = 1\nsecrets = ["box-key"]\n\n[vars]\nMODE = "e2e"\n' >"$box/deploy/app.toml"
boxes_before="$(boxes | jq -c 'del(.made)')" || fail "the fake Azure does not list its sandboxes"
printf 'box-secret-e2e' | "$shipelle" secrets set e2e-box BOX_KEY --stage >/dev/null || fail "a secret of the sandbox"
curl -fsS -X POST http://127.0.0.1:18090/debug/registry/apps/e2e-box >/dev/null || fail "the fake registry did not take apps/e2e-box"
out="$(cd "$box" && "$shipelle" deploy --image e2e-box:v1)" || fail "deploy of a sandbox: $out"
grep -q "^deployed exampleregistry.azurecr.io/apps/e2e-box@sha256:[0-9a-f]* to e2e-box in env dev: sandbox .* in group e2e-boxes is Running" <<<"$out" || fail "deploy of a sandbox output: $out"
out="$("$shipelle" status e2e-box)" || fail "status of a sandbox: $out"
for want in "^type *sandbox$" "^state *Running$" "^image *exampleregistry.azurecr.io/apps/e2e-box@sha256:" "^size *cpu 1000m, memory 2048Mi, disk 20480Mi$" "^age *[0-9]" "^group *e2e-boxes$"; do
  grep -q "$want" <<<"$out" || fail "status of a sandbox lacks $want: $out"
done
first_box="$(box_status .sandbox.id)"
first_image="$(box_status .image)"

step "sandbox: a new image replaces the running sandbox"
out="$(cd "$box" && "$shipelle" deploy --image e2e-box:v2)" || fail "second deploy of a sandbox: $out"
second_box="$(box_status .sandbox.id)"
[ "$second_box" != "$first_box" ] || fail "the second deploy left the first sandbox: $second_box"
[ "$(box_status .image)" != "$first_image" ] || fail "the second deploy left the first image: $first_image"
jq -e --arg old "$first_box" '(.sandboxes | index($old)) == null and (.sandboxes | length) == 3 and (.diskimages | length) == 1' <<<"$(boxes)" >/dev/null || fail "the second deploy did not remove the first sandbox and its image: $(boxes)"

step "sandbox: exec gives the output and the exit code; a shell, logs and scale are refused with the reason"
rc=0
"$shipelle" exec e2e-box -- sh -c 'echo "out-$MODE-$BOX_KEY"; echo box-stderr >&2; exit 4' >"$work/box.out" 2>"$work/box.err" || rc=$?
[ "$rc" = 4 ] || fail "exec in a sandbox: exit $rc: $(cat "$work/box.err")"
[ "$(cat "$work/box.out")" = "out-e2e-box-secret-e2e" ] && [ "$(cat "$work/box.err")" = box-stderr ] || fail "exec in a sandbox: $(cat "$work/box.out" "$work/box.err")"
box_refused() {
  local want=$1 out
  shift
  if out="$("$shipelle" "$@" </dev/null 2>&1)"; then fail "ran on a sandbox: shipelle $*: $out"; fi
  grep -qF -- "$want" <<<"$out" || fail "shipelle $* on a sandbox: $out"
}
box_refused "cannot open a shell in it" exec e2e-box
box_refused "cannot show what its main process printed" logs e2e-box
box_refused "it runs as a sandbox, which has no replicas" scale e2e-box --min 0 --max 1
[ "$(box_status .sandbox.state)" = Running ] || fail "a refused command changed the sandbox"

step "sandbox: stop keeps it in the list, start runs it again"
"$shipelle" stop e2e-box >/dev/null || fail "stop of a sandbox"
[ "$(box_status .sandbox.state)" = Stopped ] || fail "the sandbox is not stopped: $(box_status .sandbox.state)"
expect_out "^e2e-box *sandbox .*/apps/e2e-box@sha256:.* Stopped " "shipelle apps: the stopped sandbox of e2e-box" "$shipelle" apps
box_refused "is not running" exec e2e-box -- true
"$shipelle" start e2e-box >/dev/null || fail "start of a sandbox"
[ "$(box_status .sandbox.state)" = Running ] || fail "the sandbox does not run again: $(box_status .sandbox.state)"
expect_out "^again$" "exec after start" "$shipelle" exec e2e-box -- echo again

step "sandbox: one that shipelle did not deploy is not changed; destroy leaves nothing of its own"
if out="$("$shipelle" stop 0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e01 2>&1)"; then fail "stopped a sandbox of someone else: $out"; fi
expect_out "^0b51f3a2-6c0e-4d0b-9a53-3f1c1c0e2e01 .* Running " "the sandbox of someone else still runs" "$shipelle" apps
expect_out "removed the sandbox of e2e-box" "destroy of a sandbox" "$shipelle" destroy e2e-box --confirm e2e-box
[ "$(boxes | jq -c 'del(.made)')" = "$boxes_before" ] || fail "destroy left something of the sandbox: $(boxes)"
[ "$(boxes | jq '[.made[] | split("/")[0]] | group_by(.) | map(length) | add')" = 5 ] || fail "the run did not make two images, two sandboxes and a snapshot: $(boxes)"
if "$shipelle" status e2e-box >/dev/null 2>&1; then fail "status shows a destroyed sandbox"; fi
if vault_value e2e-box--box-key >/dev/null 2>&1; then fail "destroy left the secret of the sandbox"; fi
