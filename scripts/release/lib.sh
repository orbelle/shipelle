set -euo pipefail
umask 022

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
export GH_REPO=${GH_REPO:-orbelle/shipelle}
image=ghcr.io/${GH_REPO,,}
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT

refuse() { echo "release: $*" >&2; exit 1; }
say() { echo "release: $*"; }

archive_name() { echo "shipelle-$1-linux-amd64.oci.tar"; }

sha256_of() { sha256sum < "$1" | cut -d ' ' -f 1; }

digest_of() {
  local digest
  digest=$(tar -xOf "$1" index.json | jq -er 'select(.manifests | length == 1) | .manifests[0].digest') || return 1
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || return 1
  tar -xOf "$1" "blobs/sha256/${digest#sha256:}" > "$scratch/manifest" || return 1
  [ "sha256:$(sha256_of "$scratch/manifest")" = "$digest" ] || return 1
  echo "$digest"
}

read_commit() {
  [[ "${1:-}" =~ ^[0-9a-f]{40}$ ]] || refuse "not a full commit of 40 hex digits: '${1:-}'"
  commit=$1
  git -C "$root" fetch --quiet --no-tags origin +refs/heads/main:refs/remotes/origin/main || refuse "the branch main of origin cannot be read"
  git -C "$root" merge-base --is-ancestor "$commit" refs/remotes/origin/main 2> /dev/null || refuse "$commit is not on main"
  git -C "$root" show "$commit:docs/releases.md" > "$scratch/releases.md" || refuse "$commit has no docs/releases.md"
  version=$(sed -n '/^## /{s/^## //p;q;}' "$scratch/releases.md")
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || refuse "docs/releases.md at $commit has no section vX.Y.Z at its top"
  build=${XDG_CACHE_HOME:-$HOME/.cache}/shipelle-release/$commit
  archive=$build/$(archive_name "$version")
}

read_build() {
  [ -f "$build/build.json" ] && [ -f "$archive" ] || return 1
  sha256=$(sha256_of "$archive")
  digest=$(digest_of "$archive") || return 1
  jq -e --arg commit "$commit" --arg version "$version" --arg sha256 "$sha256" --arg digest "$digest" \
    '. == {$commit, $version, $sha256, $digest}' "$build/build.json" > /dev/null
}
