#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
protoc -I proto --go_out="$out" --go_opt=module=github.com/orbelle/shipelle --go-grpc_out="$out" --go-grpc_opt=module=github.com/orbelle/shipelle proto/shipelle/dashboard/v1/dashboard.proto
go run ./internal/tools/nocomments "$out"/internal/dashpb/*.go
mkdir -p internal/dashpb
cp "$out"/internal/dashpb/*.go internal/dashpb/
