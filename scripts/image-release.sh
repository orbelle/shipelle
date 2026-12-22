#!/usr/bin/env bash
set -euo pipefail

[ $# -eq 4 ] || { echo "usage: image-release.sh <tag> <image> <digest> <out-dir>" >&2; exit 2; }
tag=$1
image=$2
digest=$3
out=$4

[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "not a release tag: $tag; only vX.Y.Z is published" >&2; exit 1; }
[[ "$image" =~ ^ghcr\.io/[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9._-]*$ ]] || { echo "not a ghcr.io package: $image; want ghcr.io/<owner>/<repository>, lower case, with no tag" >&2; exit 1; }
[[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "not an image digest: $digest; want sha256:<64 hex>" >&2; exit 1; }

mkdir -p "$out"
printf 'image: %s:%s@%s\n' "$image" "$tag" "$digest" > "$out/notes.md"
printf '{"image":"%s","tag":"%s","digest":"%s"}\n' "$image" "$tag" "$digest" > "$out/image.json"
