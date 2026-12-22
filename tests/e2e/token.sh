token_secret() {
  local rest="${1#*_}"
  printf '%s' "${rest#*_}"
}

holds_token() {
  local stored="$1" tok="$2"
  grep -qF -e "$tok" <<<"$stored" && return 0
  grep -qF -e "$(token_secret "$tok")" <<<"$stored"
}
