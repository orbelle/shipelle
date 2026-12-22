#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: scripts/page-time.sh --url <page url> --key-file <file holding the agent key> [--runs n]" >&2
  exit 2
}

url="" key_file="" runs=10
while [ $# -gt 0 ]; do
  case "$1" in
    --url) url="$2"; shift 2 ;;
    --key-file) key_file="$2"; shift 2 ;;
    --runs) runs="$2"; shift 2 ;;
    *) usage ;;
  esac
done
[ -n "$url" ] && [ -r "$key_file" ] || usage

header="$(mktemp)"
trap 'rm -f "$header"' EXIT
chmod 600 "$header"
printf 'Authorization: Bearer %s\n' "$(tr -d '\r\n' <"$key_file")" >"$header"

times=()
for _ in $(seq 1 "$runs"); do
  out="$(curl -sS -o /dev/null -H @"$header" -w '%{http_code} %{time_total}' "$url")"
  code="${out%% *}"
  [ "$code" = 200 ] || { echo "page-time: $url answered $code" >&2; exit 1; }
  times+=("$(awk -v t="${out#* }" 'BEGIN { printf "%d", t * 1000 }')")
done
sorted="$(printf '%s\n' "${times[@]}" | sort -n)"
median="$(awk '{ a[NR] = $1 } END { if (NR % 2) print a[(NR + 1) / 2]; else print int((a[NR / 2] + a[NR / 2 + 1]) / 2) }' <<<"$sorted")"
echo "url $url"
echo "runs $runs"
echo "ms $(tr '\n' ' ' <<<"$sorted")"
echo "median_ms $median"
