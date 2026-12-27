#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"

[ $# -eq 1 ] || { echo "usage: scripts/release/publish.sh COMMIT" >&2; exit 2; }
read_commit "$1"
read_build || refuse "$version at $commit has no whole build; run scripts/release/build.sh $commit"
"$root/scripts/image-release.sh" "$version" "$image" "$digest" "$scratch/releases.md" "$scratch/release"

poll=15
polls=120
running='^(queued|in_progress|waiting|requested|pending)$'

check_tag() {
  local tags at
  tags=$(git -C "$root" ls-remote origin "refs/tags/$version" "refs/tags/$version^{}") || refuse "the tags of origin cannot be read"
  at=$(printf '%s\n' "$tags" | tail -n 1 | cut -f 1)
  [ -z "$at" ] || [ "$at" = "$commit" ] || refuse "the tag $version is on $at, not on $commit"
}

read_release() {
  if gh release view "$version" --json isDraft,targetCommitish,body,assets > "$scratch/view" 2> "$scratch/err"; then
    return
  fi
  grep -q 'release not found' "$scratch/err" || refuse "the release $version cannot be read: $(cat "$scratch/err")"
  echo null > "$scratch/view"
}

read_run() {
  gh run list --workflow image.yml --event workflow_dispatch --limit 50 \
    --json databaseId,status,conclusion,url,displayTitle > "$scratch/runs" || return 1
  jq -r --arg title "image $version $sha256" \
    '[.[] | select(.displayTitle == $title)] | max_by(.databaseId) // {databaseId: 0, status: "none"}
      | "\(.databaseId) \(if .status == "completed" then .conclusion else .status end) \(.url // "")"' "$scratch/runs" > "$scratch/run" || return 1
  read -r run state url < "$scratch/run"
}

check_tag
read_release
case $(jq -r 'if . == null then "none" elif .isDraft then "draft" else "public" end' "$scratch/view") in
none)
  gh release create "$version" --draft --target "$commit" --title "$version" --notes-file "$scratch/release/notes.md"
  ;;
draft)
  target=$(jq -r .targetCommitish "$scratch/view")
  [ "$target" = "$commit" ] || refuse "a draft of $version is for $target, not for $commit"
  ;;
public)
  [ "$(jq -r .body "$scratch/view" | tr -d '\r')" = "$(cat "$scratch/release/notes.md")" ] ||
    refuse "$version is already public with another image; a release is never replaced"
  say "$version at $commit is already public: $image:$version@$digest"
  exit 0
  ;;
esac

held=$(jq -r --arg name "$(archive_name "$version")" '.assets // [] | .[] | select(.name == $name) | .digest' "$scratch/view")
[ "$held" = "sha256:$sha256" ] || gh release upload "$version" "$archive" --clobber

read_run || refuse "the runs of image.yml cannot be read"
seen=0
if [ "$state" != success ] && ! [[ "$state" =~ $running ]]; then
  seen=$run
  gh workflow run image.yml --ref main -f "tag=$version" -f "sha256=$sha256" -f "digest=$digest"
fi
while [ "$run" -le "$seen" ] || [[ "$state" =~ $running ]]; do
  [ "$polls" -gt 0 ] || refuse "image.yml did not end in time (${url:-no run is seen}); run this again to go on"
  polls=$((polls - 1))
  sleep "$poll"
  read_run || say "the runs of image.yml cannot be read; trying again"
done
[ "$state" = success ] || refuse "image.yml ended as $state: $url"

gh release upload "$version" "$scratch/release/image.json" --clobber
check_tag
gh release edit "$version" --draft=false --notes-file "$scratch/release/notes.md"
say "published $image:$version@$digest"
