#!/usr/bin/env bash
set -euo pipefail

version=latest
dir="$HOME/.local/bin"
from=${SHIPELLE_SERVER_URL:-}

usage() {
  echo "usage: install.sh --from URL [--version X.Y.Z|latest] [--dir DIR]" >&2
  echo "installs shipelle from a shipelle server's /download (--from, else SHIPELLE_SERVER_URL) and records the server as an environment in shipelle's config file; run it again with another server to add that one" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) [ $# -ge 2 ] || usage; version=$2; shift 2 ;;
    --dir) [ $# -ge 2 ] || usage; dir=$2; shift 2 ;;
    --from) [ $# -ge 2 ] || usage; from=$2; shift 2 ;;
    -h|--help) usage ;;
    *) usage ;;
  esac
done
if [ "$version" != latest ] && ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "install.sh: --version must be X.Y.Z or latest, not $version" >&2
  exit 2
fi
if [ -z "$from" ]; then
  echo "install.sh: no shipelle server: give --from <shipelle server URL> (or SHIPELLE_SERVER_URL)" >&2
  exit 2
fi
from=${from%/}
if ! [[ "$from" =~ ^https?://[^[:space:]\"\\]+$ ]]; then
  echo "install.sh: --from must be an http(s) URL, not $from" >&2
  exit 2
fi

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  MINGW*|MSYS*|CYGWIN*) os=windows ;;
  *) os="$(uname -s)" ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) arch="$(uname -m)" ;;
esac
case "$os/$arch" in
  linux/amd64|linux/arm64|darwin/amd64|darwin/arm64) file=shipelle-$os-$arch; target=shipelle ;;
  windows/amd64) file=shipelle-windows-amd64.exe; target=shipelle.exe ;;
  *)
    echo "install.sh: no shipelle build for $os/$arch; supported: linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64" >&2
    exit 2
    ;;
esac

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
command -v curl >/dev/null 2>&1 || { echo "install.sh: curl not found" >&2; exit 1; }
if ! curl -fsSL "$from/download/" -o "$work/index.json"; then
  echo "install.sh: $from has no shipelle downloads" >&2
  exit 1
fi
base="$from/download"
if [ "$version" != latest ]; then
  base="$from/download/v$version"
  if ! curl -fsSL "$base/SHA256SUMS" -o "$work/SHA256SUMS"; then
    served="$(sed -n 's/.*"versions":\[\([^]]*\)\].*/\1/p' "$work/index.json" | tr -d '"' | tr ',' ' ')"
    echo "install.sh: $from does not serve shipelle $version; it serves: ${served:-none listed}" >&2
    exit 2
  fi
elif ! curl -fsSL "$base/SHA256SUMS" -o "$work/SHA256SUMS"; then
  echo "install.sh: download failed from $from" >&2
  exit 1
fi
if ! curl -fsSL "$base/$file" -o "$work/$file"; then
  echo "install.sh: download failed from $from" >&2
  exit 1
fi
[ -f "$work/$file" ] || { echo "install.sh: $from serves no $file" >&2; exit 1; }
want="$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$work/SHA256SUMS" 2>/dev/null || true)"
got="$(sha256sum "$work/$file" 2>/dev/null | cut -d' ' -f1 || shasum -a 256 "$work/$file" | cut -d' ' -f1)"
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "install.sh: checksum mismatch for $file: refusing to install" >&2
  exit 1
fi

mkdir -p "$dir"
cp "$work/$file" "$dir/$target.tmp"
chmod 0755 "$dir/$target.tmp"
mv "$dir/$target.tmp" "$dir/$target"
echo "installed $dir/$target: $("$dir/$target" --version)"
case ":$PATH:" in *":$dir:"*) ;; *) echo "add $dir to PATH" ;; esac
if ! "$dir/$target" env add "$from"; then
  echo "install.sh: shipelle is installed, but $from is not recorded as an environment, for the reason above: once that is put right, run $dir/$target env add $from" >&2
  exit 1
fi
