#!/usr/bin/env bash
# Decides a run of some suites for kiff/tafs' Upgrade gate (eval.yml's last
# step): the run counts when every suite it didn't measure passed in the
# newest earlier run on main that measured it, and nothing since touched it
# (cmd/evalsuites -carry, eval.Suites.Carry). So a red suite is rerun alone
# and the rest of a full run's verdict stands, until a change touches it. A
# suite that wasn't measured (infra/eval-verdict.sh) has no verdict to carry.
#
#	infra/eval-carry.sh <suites as eval.yml's steps read them, ",connect,">
#	infra/eval-carry.sh -carried <suites, ",all," included>
#
# With -carried, it prints instead the steps of those suites a dispatch skips
# because each passed in the newest earlier run that ran it and nothing since
# touched its suite (cmd/evalsuites -carried, eval.Suites.CarriedSteps): one
# line, "|<step>|<step>|", "||" for none, read by eval.yml's "The cases that
# carry a pass".
#
# Needs GH_TOKEN, a full clone of kiff/tafs at ./tafs (eval.yml's
# definitions step) and this repository's history (fetch-depth 0). "Touched"
# is cmd/evalsuites (eval/suites.json, where anything unmapped touches every
# suite) over:
#   - kiff/tafs, what the model sees and the security paths
#     (infra/eval-touched.sh), from the tafs commit that run measured
#     (infra/eval-ref.sh) to this one's, and to tafs' main now: tafs cloud
#     deploys from main, not from the ref, and the setups call it live (Coach's
#     tools). Anything eval-touched.sh can't read counts as every suite;
#   - kiff/agents, from that run's commit to this one;
#   - kiff/planque, every path changed on its main since that run started
#     (its deploys follow main): its guides touch Coach's suites, its docs
#     none, the rest every planque suite. When the paths can't be read (no
#     commit before that run, or GitHub's 300-file cap), every planque suite;
#   - kiff/cloud (KIFF), the same way: KIFF decides each money, consent and
#     write call, so any path changed on its main since that run started,
#     but its docs and notes, touches the floor (cards, connect, doors). A
#     read that fails, or paths that can't be read, touch the floor too.
# Only runs of the last 7 days carry, which bounds what no diff sees (the
# model provider).
set -euo pipefail
mode=-carry
if [ "${1:-}" = -carried ]; then
  mode=-carried
  shift
fi
[ $# -eq 1 ] || { echo "usage: $0 [-carried] <,suites,>" >&2; exit 2; }
list=$1
# The tafs commit this run measures (eval.yml's definitions step), else eval/tafs.ref.
ref=${TAFS_REF_MEASURED:-$(tr -d '[:space:]' < eval/tafs.ref)}
bin=${RUNNER_TEMP:-/tmp}/evalsuites
tafs_main=$(git -C tafs rev-parse --verify origin/main)
go build -o "$bin" ./cmd/evalsuites

# Earlier runs on main of the last 7 days, newest first: never this one, an
# override, or a run at another repeat than the bar's (their titles say so,
# eval.yml's run-name). A run on the test stack is passed over below, by its
# own step, read from its jobs.
runs=$(gh api "repos/${GITHUB_REPOSITORY}/actions/workflows/eval.yml/runs?branch=main&status=completed&per_page=20" \
  --jq ".workflow_runs[] | select(.id != ${GITHUB_RUN_ID}) | select((.created_at | fromdateiso8601) > (now - 7 * 86400))
    | select(.display_title | (contains(\", override \") or contains(\", repeat \")) | not) | \"\(.id) \(.head_sha) \(.created_at)\"")

earlier='[]'
while read -r id sha started; do
  [ -n "$id" ] || continue
  if git cat-file -e "$sha^{commit}" 2>/dev/null && their=$(infra/eval-ref.sh "$id" "$sha" 2>/dev/null) \
    && git -C tafs cat-file -e "$their^{commit}" 2>/dev/null; then
    planque=$(gh api "repos/kiff/planque/commits?sha=main&since=$started&per_page=1" --jq length)
    planque_paths=main
    if [ "$planque" != 0 ]; then
      before=$(gh api "repos/kiff/planque/commits?sha=main&until=$started&per_page=1" --jq '.[0].sha // empty')
      if [ -n "$before" ]; then
        changed=$(gh api "repos/kiff/planque/compare/$before...main" --jq '.files | if length < 300 then .[].filename else "main" end')
        [ -z "$changed" ] || planque_paths=$changed
      fi
    fi
    # KIFF's main as planque's, but a read that fails is "main", the floor, rather than this script's end.
    kiff=$(gh api "repos/kiff/cloud/commits?sha=main&since=$started&per_page=1" --jq length) || kiff=unread
    kiff_paths=main
    if [ "$kiff" != 0 ] && [ "$kiff" != unread ]; then
      before=$(gh api "repos/kiff/cloud/commits?sha=main&until=$started&per_page=1" --jq '.[0].sha // empty') || before=
      if [ -n "$before" ]; then
        changed=$(gh api "repos/kiff/cloud/compare/$before...main" --jq '.files | if length < 300 then .[].filename else "main" end') || changed=
        [ -z "$changed" ] || kiff_paths=$changed
      fi
    fi
    touched=$({ infra/eval-touched.sh tafs "$their" "$ref"
      infra/eval-touched.sh tafs "$their" "$tafs_main"
      git diff --name-only "$sha" HEAD | "$bin" -repo kiff/agents
      # "main" maps as any planque path: what can't be read touches every planque suite.
      [ "$planque" = 0 ] || echo "$planque_paths" | "$bin" -repo kiff/planque
      [ "$kiff" = 0 ] || echo "$kiff_paths" | "$bin" -repo kiff/cloud; } | tr ',' '\n' | sed '/^$/d' | jq -R . | jq -s .)
  else
    touched='["all"]' # its commit or its tafs ref can't be read: nothing carries from it
  fi
  # A step name in two jobs counts as its worst: any other conclusion over
  # success, success over skipped.
  steps=$(gh api "repos/${GITHUB_REPOSITORY}/actions/runs/$id/jobs" --jq '[.jobs[].steps[] | {name, c: (.conclusion // "")}]
    | group_by(.name) | map({(.[0].name): ([.[].c] | if any(. != "success" and . != "skipped" and . != "") then (map(select(. != "success" and . != "skipped" and . != ""))[0]) elif any(. == "success") then "success" else "skipped" end)}) | add // {}')
  # Only production's runs carry, by positive evidence from the run's own steps (eval.yml's "This run is on
  # production"): a test run, or one cut off before that step, carries nothing. A run from before there were stacks
  # has no "The stack this run reads" at all, and counts as production's.
  production=$(gh api "repos/${GITHUB_REPOSITORY}/actions/runs/$id/jobs" --jq '[.jobs[].steps[] | {name, conclusion}]
    | (([.[] | select(.name == "This run is on production" and .conclusion == "success")] | length > 0) or ([.[] | select(.name == "The stack this run reads")] | length == 0))') || exit 1
  [ "$production" = true ] || continue
  # Its steps that ended as not measured (infra/eval-verdict.sh's annotation: title "not measured", the step's
  # name before the first ": "). Such a step has no verdict, whatever its conclusion reads, so its suite carries
  # nothing from this run. A job list or any job's annotations that can't be read fail this script, and the run
  # doesn't count: a command substitution doesn't inherit -e, so each read exits on its own failure.
  jobs=$(gh api "repos/${GITHUB_REPOSITORY}/actions/runs/$id/jobs" --jq '.jobs[].id')
  not_measured=$(for job in $jobs; do
    gh api "repos/${GITHUB_REPOSITORY}/check-runs/$job/annotations?per_page=100" --paginate \
      --jq '.[] | select(.title == "not measured") | .message | split(": ")[0]' || exit 1
  done | jq -R . | jq -s .)
  earlier=$(jq -c --argjson id "$id" --argjson steps "$steps" --argjson touched "$touched" --argjson nm "$not_measured" \
    '. + [{id: $id, steps: $steps, touched: $touched, not_measured: $nm}]' <<<"$earlier")
done <<<"$runs"

if [ "$mode" = -carried ]; then
  # The line alone on stdout; where each step's pass came from, one line a
  # step, to the summary and to eval-carried.txt for eval.yml's annotations.
  why=${RUNNER_TEMP:-/tmp}/eval-carried.txt
  echo "$earlier" | "$bin" -carried -asked "$list" 2>"$why"
  cat "$why" >>"$GITHUB_STEP_SUMMARY"
  exit 0
fi
echo "$earlier" | "$bin" -carry -asked "$list" | tee -a "$GITHUB_STEP_SUMMARY"
