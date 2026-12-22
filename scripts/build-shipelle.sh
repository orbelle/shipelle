#!/usr/bin/env bash
set -euo pipefail

usage() { echo "usage: scripts/build-shipelle.sh VERSION OUT_DIR" >&2; exit 2; }
[ $# -eq 2 ] || usage
version=$1
out=$2
[ -n "$version" ] || usage

root="$(cd "$(dirname "$0")/.." && pwd)"
mkdir -p "$out"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  os=${target%/*}
  arch=${target#*/}
  ext=""
  [ "$os" = windows ] && ext=.exe
  (cd "$root" && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -X github.com/orbelle/shipelle/internal/cli.Version=$version" \
    -o "$out/shipelle-$os-$arch$ext" ./cmd/shipelle)
done
(cd "$out" && sha256sum shipelle-* > SHA256SUMS)
