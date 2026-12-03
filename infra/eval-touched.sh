#!/usr/bin/env bash
# Which of the Eval's suites a kiff/tafs change touches (eval/suites.json's
# purpose): what the model sees, compared item by item, and the security
# paths, whatever moves.
#
#	infra/eval-touched.sh <tafs clone> <base> <head>
#
# Exports what the model sees at both commits (infra/eval-seen.sh, each kept
# under $RUNNER_TEMP/eval-seen/<commit> for the job's next call), compares the
# two item by item, and hands the items that differ, with the paths changed
# between the commits, to cmd/evalsuites -tafs. It prints the suites,
# comma-separated, "all", or nothing when no suite is touched (the last passes
# carry).
#
# Fail-safe: a commit that can't be read, an export or a compare that fails,
# or a line evalsuites can't read prints "all", with why on stderr. Run it from
# this repository's root.
set -uo pipefail
[ $# -eq 3 ] || { echo "usage: $0 <tafs clone> <base> <head>" >&2; exit 2; }
tafs=$1
here=$(cd "$(dirname "$0")" && pwd)
cache=${RUNNER_TEMP:-/tmp}/eval-seen
bin=${RUNNER_TEMP:-/tmp}/evalsuites-touched
all() {
  echo "::warning::$1: every suite counts as touched" >&2
  echo all
  exit 0
}

base=$(git -C "$tafs" rev-parse --verify --quiet "$2^{commit}") || all "kiff/tafs has no commit $2"
head=$(git -C "$tafs" rev-parse --verify --quiet "$3^{commit}") || all "kiff/tafs has no commit $3"
[ "$base" != "$head" ] || exit 0
mkdir -p "$cache"
(cd "$here/.." && go build -o "$bin" ./cmd/evalsuites) || all "cmd/evalsuites didn't build"

# What the model sees at one commit, from the cache or exported now.
seen() {
  local sha=$1 wt ok
  [ -f "$cache/$sha/core.json" ] && return 0
  rm -rf "$cache/$sha" "$cache/$sha.part"
  wt=$(mktemp -d)
  git -C "$tafs" worktree add --quiet --detach "$wt/tafs" "$sha" >&2 || { rm -rf "$wt"; return 1; }
  "$here/eval-seen.sh" "$wt/tafs" "$cache/$sha.part" >&2 && mv "$cache/$sha.part" "$cache/$sha"
  ok=$?
  git -C "$tafs" worktree remove --force "$wt/tafs" >&2
  rm -rf "$wt" "$cache/$sha.part"
  return $ok
}
seen "$base" || all "what the model sees at kiff/tafs ${base:0:12} couldn't be exported"
seen "$head" || all "what the model sees at kiff/tafs ${head:0:12} couldn't be exported"

# The items that differ: in one export and not the other, or not the same.
files=$({ (cd "$cache/$base" && find . -type f) && (cd "$cache/$head" && find . -type f); } | sed 's|^\./||' | sort -u) \
  || all "the exports couldn't be listed"
items=""
while read -r f; do
  [ -n "$f" ] || continue
  if cmp -s "$cache/$base/$f" "$cache/$head/$f"; then continue; fi
  case $f in
    core.json) item=core ;;
    coach-tools.json) item=coach-tools ;;
    skill/*.json) item="skill/$(basename "$f" .json)/" ;;
    *) item=$f ;; # def/<file>, or a file eval/suites.json doesn't map: every suite
  esac
  items="$items$item"$'\n'
done <<<"$files"
paths=$(git -C "$tafs" diff --name-only "$base" "$head") || all "the paths between ${base:0:12} and ${head:0:12} couldn't be read"
if [ -n "$items" ]; then
  echo "What the model sees changed from kiff/tafs ${base:0:12} to ${head:0:12}: $(printf '%s' "$items" | tr '\n' ' ')" >&2
fi
suites=$({ printf '%s' "$items" | sed '/^$/d; s/^/seen /'; printf '%s\n' "$paths" | sed '/^$/d; s/^/path /'; } | "$bin" -tafs) \
  || all "cmd/evalsuites -tafs failed"
echo "$suites"
