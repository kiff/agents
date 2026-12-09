#!/usr/bin/env bash
# One dispatch a plan: eval.yml's preflight asks this first, before anything
# is spent. A plan is the run's title (its suites, cases, repeat, override and
# tafs_ref, eval.yml's run-name) at its agents commit (so the same
# eval/tafs.ref). The run is refused when an earlier run of the same plan is
# queued or running, or started spending (its "Can this run open the gate?"
# held) in the last 24 hours: without the claim, a second dispatch of a plan
# runs it again, and spends again. A run not completed a day after it was made never will
# (eval-follow.yml says why), so it doesn't hold the plan.
#
#	infra/eval-claim.sh RUN_ID COMMIT AGAIN
#
# exit 0 with one line for the step summary when the run may start; else 5,
# saying on stdout which earlier run holds the plan. AGAIN "true" (eval.yml's
# again input) lets a deliberate re-run through: a new spend, on its own yes.
# A read of GitHub's API that fails refuses too: a claim it can't check isn't
# held. Needs GH_TOKEN and GITHUB_REPOSITORY.
set -euo pipefail

run=${1:?RUN_ID} commit=${2:?COMMIT} again=${3:-false}
repo=${GITHUB_REPOSITORY:?}
gate="Can this run open the gate?"

if [ "$again" = true ]; then
	echo "The same plan again, on purpose (again): the one-dispatch claim isn't checked."
	exit 0
fi

api() { # api <path> [gh api's flags]: three tries, GitHub's API answers a 502 now and then
	local i
	for i in 1 2 3; do
		gh api "$@" </dev/null && return 0
		[ "$i" = 3 ] || sleep $((i * ${EVAL_CLAIM_BACKOFF:-5}))
	done
	return 1
}

refuse() {
	echo "$1"
	exit 5
}

if ! self=$(api "repos/$repo/actions/runs/$run" --jq '{display_title, created_at}'); then
	refuse "the one-dispatch claim couldn't read this run ($run)"
fi
title=$(jq -r .display_title <<<"$self")
made=$(jq -r .created_at <<<"$self")
day_ago=$(date -u -d "${EVAL_CLAIM_NOW:-now} - 24 hours" +%Y-%m-%dT%H:%M:%SZ)

# The earlier runs of the same plan, made in the last 24 hours, newest first. Both sides are UTC ISO 8601
# with a Z (GitHub's created_at and day_ago), so they compare as strings.
if ! earlier=$(api "repos/$repo/actions/workflows/eval.yml/runs?head_sha=$commit&per_page=100" \
	--jq "[.workflow_runs[] | select(.id != $run and .display_title == $(jq -c .display_title <<<"$self")
		and (.created_at < \"$made\" or (.created_at == \"$made\" and .id < $run))
		and .created_at >= \"$day_ago\") | {id, status, created_at}]"); then
	refuse "the one-dispatch claim couldn't read the earlier runs of \"$title\""
fi

while read -r id status created; do
	[ -n "$id" ] || continue
	if [ "$status" != completed ]; then
		refuse "run $id of the same plan (\"$title\" at ${commit:0:12}) is $status, made $created"
	fi
	if ! spent=$(api "repos/$repo/actions/runs/$id/jobs" --jq "[.jobs[] | select(.name == \"eval\") | .steps[]
		| select(.name == \"$gate\" and .conclusion == \"success\")] | length"); then
		refuse "the one-dispatch claim couldn't read run $id of \"$title\""
	fi
	if [ "$spent" != 0 ]; then
		refuse "run $id of the same plan (\"$title\" at ${commit:0:12}) started spending, made $created"
	fi
done < <(jq -r '.[] | "\(.id) \(.status) \(.created_at)"' <<<"$earlier")

echo "The plan \"$title\" at \`${commit:0:12}\` is this run's alone: no earlier run of it is queued, running or spent in the last 24 hours."
