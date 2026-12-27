#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"

[ $# -eq 3 ] || { echo "usage: scripts/release/push.sh TAG SHA256 DIGEST" >&2; exit 2; }
tag=$1
sha256=$2
digest=$3
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || refuse "not a release tag: $tag"
[[ "$sha256" =~ ^[0-9a-f]{64}$ ]] || refuse "not a sha256: $sha256"
[[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || refuse "not a digest: $digest"
archive=$scratch/$(archive_name "$tag")
ref=$image:$tag

gh release view "$tag" --json isDraft > "$scratch/view"
[ "$(jq -r .isDraft "$scratch/view")" = true ] || refuse "the release $tag is not a draft"
gh release download "$tag" --pattern "$(archive_name "$tag")" --dir "$scratch"
got=$(sha256_of "$archive")
[ "$got" = "$sha256" ] || refuse "the sha256 of the archive is $got, not $sha256"
got=$(digest_of "$archive") || refuse "the archive is not one whole image"
[ "$got" = "$digest" ] || refuse "the digest of the archive is $got, not $digest"

export REGISTRY_AUTH_FILE=$scratch/auth.json
printf '%s' "$GH_TOKEN" | skopeo login ghcr.io --username "$GITHUB_ACTOR" --password-stdin
if skopeo inspect --raw "docker://$ref" > "$scratch/held" 2> "$scratch/err"; then
  held=sha256:$(sha256_of "$scratch/held")
  [ "$held" = "$digest" ] || refuse "$ref already exists as $held; a release tag is never published twice"
  say "$ref@$digest is already pushed"
  exit 0
fi
grep -qE 'manifest unknown|name unknown' "$scratch/err" || refuse "could not tell whether $ref exists, so nothing is pushed: $(cat "$scratch/err")"
skopeo copy --preserve-digests "oci-archive:$archive" "docker://$ref"
skopeo inspect --raw "docker://$ref" > "$scratch/held"
held=sha256:$(sha256_of "$scratch/held")
[ "$held" = "$digest" ] || refuse "$ref is $held at ghcr.io, not $digest"
say "pushed $ref@$digest"
