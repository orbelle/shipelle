#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"

[ $# -eq 1 ] || { echo "usage: scripts/release/build.sh COMMIT" >&2; exit 2; }
read_commit "$1"

if read_build; then
  say "$version at $commit is already built"
else
  mkdir "$scratch/src"
  git -C "$root" archive "$commit" | tar -x -C "$scratch/src"
  mkdir -p "$(dirname "$build")"
  part=$(mktemp -d "$build.part.XXXXXX")
  trap 'rm -rf "$scratch" "$part"' EXIT
  docker buildx build --platform linux/amd64 --pull --no-cache --provenance=false --sbom=false \
    --build-arg "VERSION=$version" --build-arg "COMMIT=$commit" \
    --label "org.opencontainers.image.source=https://github.com/$GH_REPO" \
    --label "org.opencontainers.image.version=$version" \
    --label "org.opencontainers.image.revision=$commit" \
    --output "type=oci,dest=$part/$(archive_name "$version")" "$scratch/src"
  sha256=$(sha256_of "$part/$(archive_name "$version")")
  digest=$(digest_of "$part/$(archive_name "$version")") || refuse "the build of $version gave no archive of one image"
  jq -n --arg commit "$commit" --arg version "$version" --arg sha256 "$sha256" --arg digest "$digest" \
    '{$commit, $version, $sha256, $digest}' > "$part/build.json"
  rm -rf "$build"
  mv -T "$part" "$build"
  say "built $version at $commit"
fi
say "archive $archive"
say "sha256 $sha256"
say "digest $digest"
