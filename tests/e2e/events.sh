names_change() {
  awk -v app="$2" '
    /^event: / { change = $2 == "change" }
    change && /^data: / && $0 ~ "\"changed\":\\[[^]]*\"" app "\"" { found = 1 }
    END { exit !found }
  ' "$1"
}

wait_change() {
  local events="$1" app="$2" seconds="$3"
  for _ in $(seq 1 "$seconds"); do
    names_change "$events" "$app" && return 0
    sleep 1
  done
  names_change "$events" "$app"
}
