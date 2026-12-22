#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/token.sh"

fails=0
check() { if ! "$@"; then echo "FAIL: $*" >&2; fails=$((fails + 1)); fi; }
refuse() { if "$@"; then echo "FAIL (want false): $*" >&2; fails=$((fails + 1)); fi; }

secret='ab_cdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOP'
tok="shipelledt_0123456789abcdef_$secret"
hash="$(printf '%s' "$tok" | sha256sum | cut -d' ' -f1)"
stored="{\"hash\":\"$hash\",\"name\":\"e2e-ci\",\"app\":\"hello\",\"label\":\"ab\"}"

check [ "${#secret}" = 43 ]
check [ "$(token_secret "$tok")" = "$secret" ]
check [ "$(token_secret shipelledt_0123456789abcdef_plainSecret)" = plainSecret ]

old="$(cut -d_ -f3 <<<"$tok")"
check [ "$old" = ab ]
case "$stored" in *"$old"*) ;; *) echo "FAIL: the old fragment check no longer shows the flake" >&2; fails=$((fails + 1)) ;; esac

refuse holds_token "$stored" "$tok"
check holds_token "{\"hash\":\"$hash\",\"secret\":\"$secret\"}" "$tok"
check holds_token "{\"token\":\"$tok\"}" "$tok"
refuse holds_token "{\"secret\":\"${secret%?}\"}" "$tok"

if [ "$fails" -ne 0 ]; then
  echo "token_test.sh: $fails failure(s)" >&2
  exit 1
fi
echo "token_test.sh: ok"
