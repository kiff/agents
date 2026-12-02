#!/usr/bin/env bash
# The kiff/tafs commit an Eval run measured: the one its title names (", tafs
# <sha>", a run given eval.yml's tafs_ref), else eval/tafs.ref at the run's
# commit. kiff/tafs' Upgrade gate reads a run the same way; infra/eval-carry.sh
# and eval-follow.yml read earlier runs through this.
#
#	infra/eval-ref.sh <run id> <the run's head sha>
#
# Prints the 40-character sha, or fails when neither can be read. Needs GH_TOKEN
# and this repository's history for the fallback.
set -euo pipefail
[ $# -eq 2 ] || { echo "usage: $0 <run id> <head sha>" >&2; exit 2; }
id=$1; sha=$2; repo=${GITHUB_REPOSITORY:-kiff/agents}
title=$(gh api "repos/$repo/actions/runs/$id" --jq .display_title 2>/dev/null || true)
named='(^|[ ,])tafs ([0-9a-f]{40})([ ,]|$)'
if [[ "$title" =~ $named ]]; then echo "${BASH_REMATCH[2]}"; exit 0; fi
ref=$(git show "$sha:eval/tafs.ref" 2>/dev/null | tr -d '[:space:]' || true)
if [[ "$ref" =~ ^[0-9a-f]{40}$ ]]; then echo "$ref"; exit 0; fi
echo "eval-ref: run $id names no tafs commit, and eval/tafs.ref can't be read at ${sha:0:12}" >&2
exit 1
