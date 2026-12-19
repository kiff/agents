#!/usr/bin/env bash
# What tafs cloud, planque and agents run live, for an Eval's report, read from
# GitHub's API (the three repositories are public, so the run's own token reads
# them). A service whose live answer names its commit (planque's /healthz) is
# read there first: its line is that commit's deploy, whatever the job ended
# as. planque's deploy job can end red on a later step (the browser worker's)
# with its function already live, and an Eval on 9 Dec read the green job
# before it, so a deploy in the middle of the run went unseen. The others, or
# a live answer that can't be read, are each one's newest deploy job on main
# that succeeded: a deploy that fails puts the code before it back, so the
# newest success is what runs.
# eval.yml takes it at the start and at the end: a deploy between the two
# makes the run mixed, which counts for kiff/tafs' Upgrade gate only once
# judged (its rule-B check). The log and the report carry commits and times
# only, never anything a function holds.
#
#	infra/eval-deployed.sh                   one line per service:
#	    <service> <commit> <finished, UTC> <run id>, and "<service> deploying <run id>"
#	    while a newer deploy of it is under way; "<service> <commit> - live" when
#	    it's live at a commit none of its last 15 deploy runs took there
#	infra/eval-deployed.sh compare START END the report's block on stdout;
#	    exit 0 when nothing changed, 3 when the run is mixed (or a side is
#	    missing, which proves nothing)
#	infra/eval-deployed.sh is SERVICE COMMIT SNAPSHOT  exit 0 when the
#	    snapshot (the first form's lines) has SERVICE's newest successful
#	    deploy at COMMIT, with none of it under way; else 4, saying on stdout
#	    which deploy the run waits for. eval.yml's preflight refuses to start
#	    on it, so a run never starts before its own commit's deploy has landed.
#
# On the test stack (E2E_STACK=test), no service has deploy runs to read: each
# is deployed by hand from a pinned commit. So each one's live commit is read
# from the service itself, and one that can't be read is "unknown", never a
# guess and never production's: planque's /healthz at E2E_PLANQUE, the
# tafs-commit header tafs cloud puts on every answer at E2E_TAFS_CLOUD, and the
# commit tag agents-test's function (EVAL_AGENTS_FUNCTION) is given once its
# code is live, read with the test role's credentials.
#
# Needs GH_TOKEN for the first form on production.
set -euo pipefail

# service repository workflow deploy-job live-commit-URL ("-": none)
SERVICES="tafs-cloud kiff/tafs runtime.yml deploy -
planque kiff/planque ci.yml deploy https://planque.kiff.dev/healthz
agents kiff/agents deploy.yml deploy -"

api() { # api <path> [gh api's flags]: three tries, GitHub's API answers a 502 now and then
	local i
	for i in 1 2 3; do
		gh api "$@" </dev/null && return 0
		sleep $((i * 5))
	done
	return 1
}

live() { # live <url>: the commit the service's live answer names, three tries; empty when it can't be read
	local i got
	for i in 1 2 3; do
		got=$(curl -sf --max-time 20 "$1" </dev/null | jq -r '.commit // empty' 2>/dev/null || true)
		if [[ "$got" =~ ^[0-9a-f]{40}$ ]]; then
			echo "$got"
			return 0
		fi
		[ "$i" = 3 ] || sleep $((i * 5))
	done
}

commit_of() { # commit_of <text>: a 40-character commit, alone; empty otherwise
	[[ "$1" =~ ^[0-9a-f]{40}$ ]] && echo "$1" || true
}

header_commit() { # header_commit <url>: the tafs-commit header tafs cloud answers with, three tries: its commit's
	# first 12 characters (kiff/tafs commit.ts), all it serves, so a prefix stands for it here and in the report
	local i got
	for i in 1 2 3; do
		got=$(curl -s -o /dev/null -D - --max-time 20 "$1" </dev/null | tr -d '\r' |
			awk 'tolower($1) == "tafs-commit:" { print $2; exit }' || true)
		[[ "$got" =~ ^[0-9a-f]{12}$ ]] || got=$(commit_of "$got")
		if [ -n "$got" ]; then
			echo "$got"
			return 0
		fi
		[ "$i" = 3 ] || sleep $((i * 5))
	done
}

tag_commit() { # tag_commit <function>: the commit tag on the function, as the test role reads it
	# With lambda:ListTags on that one function, which takes its ARN: built from the role's own account and
	# the region, so the role needs no read of the function's settings or code.
	[ -n "$1" ] || return 0
	local account arn
	account=$(aws sts get-caller-identity --query Account --output text 2>/dev/null </dev/null || true)
	case "$account" in [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]) ;; *) return 0 ;; esac
	arn="arn:aws:lambda:${AWS_REGION:-${AWS_DEFAULT_REGION:-eu-west-1}}:$account:function:$1"
	commit_of "$(aws lambda list-tags --resource "$arn" --query 'Tags.commit' --output text 2>/dev/null </dev/null || true)"
}

test_snapshot() {
	local service now
	for service in tafs-cloud planque agents; do
		case $service in
		tafs-cloud) now=$([ -n "${E2E_TAFS_CLOUD:-}" ] && header_commit "${E2E_TAFS_CLOUD%/}/healthz" || true) ;;
		planque) now=$([ -n "${E2E_PLANQUE:-}" ] && live "${E2E_PLANQUE%/}/healthz" || true) ;;
		agents) now=$(tag_commit "${EVAL_AGENTS_FUNCTION:-}") ;;
		esac
		if [ -n "$now" ]; then
			echo "$service $now - live"
		else
			echo "eval-deployed: the test stack's $service: its live commit couldn't be read" >&2
			echo "$service unknown"
		fi
	done
}

snapshot() {
	if [ "${E2E_STACK:-production}" = test ]; then
		test_snapshot
		return
	fi
	local service repo workflow job url runs id jobs found now
	while read -r service repo workflow job url; do
		now=""
		if [ "$url" != - ]; then
			now=$(live "$url")
			[ -n "$now" ] || echo "eval-deployed: $service's live commit couldn't be read at $url: its newest successful deploy stands for it" >&2
		fi
		runs=$(api "repos/$repo/actions/workflows/$workflow/runs?branch=main&per_page=15" \
			--jq '.workflow_runs[] | select(.event == "push" or .event == "workflow_dispatch" or .event == "workflow_run") | "\(.id) \(.head_sha)"')
		found=""
		while read -r id sha; do
			[ -n "$id" ] || continue
			jobs=$(api "repos/$repo/actions/runs/$id/jobs" \
				--jq ".jobs[] | select(.name == \"$job\") | \"\\(.status) \\(.conclusion) \\(.completed_at)\"")
			[ -n "$jobs" ] || continue
			read -r status conclusion at <<<"$jobs"
			if [ "$status" != completed ]; then
				echo "$service deploying $id"
				continue
			fi
			# Live, the commit that answers is the one deployed, red job or green; without it, the newest success.
			if { [ -n "$now" ] && [ "$sha" = "$now" ]; } || { [ -z "$now" ] && [ "$conclusion" = success ]; }; then
				echo "$service $sha $at $id"
				found=1
				break
			fi
		done <<<"$runs"
		if [ -z "$found" ] && [ -n "$now" ]; then
			# Live at a commit none of its last deploy runs took there (deployed by hand): still what it runs.
			echo "$service $now - live"
		elif [ -z "$found" ]; then
			echo "$service unknown"
		fi
	done <<<"$SERVICES"
}

side() { # side <service> <snapshot>: its lines there, "commit at run" shortened, joined with "; "
	grep -E "^$1 " "$2" 2>/dev/null | cut -d' ' -f2- |
		awk '$1 ~ /^[0-9a-f]{40}$/ { $1 = substr($1, 1, 12) } { print }' | paste -sd';' - | sed 's/;/; /g' || true
}

compare() { # compare <start> <end>
	local start=$1 end=$2 mixed="" service a b
	echo "## Deployed"
	echo
	if [ "${E2E_STACK:-production}" = test ]; then
		echo "What each service of the test stack ran at the run's start and end, read from the service itself: tafs cloud's tafs-commit header (its commit's first 12 characters), planque's /healthz, and agents-test's commit tag. A service not read is unknown."
	else
		echo "What each service ran at the run's start and end: the commit its live answer names (planque's /healthz), else its newest successful deploy on main, from GitHub's API."
	fi
	echo
	echo "| service | at the start | at the end |"
	echo "|---|---|---|"
	while read -r service _; do
		a=$(side "$service" "$start")
		b=$(side "$service" "$end")
		echo "| $service | ${a:-not read} | ${b:-not read} |"
		# Changed, under way at either end, or not read: the run can't show it ran on one version.
		if [ -z "$a" ] || [ "$a" != "$b" ] || [[ "$a" == *deploying* ]] || [[ "$b" == *deploying* ]] || [[ "$a" == *unknown* ]]; then
			mixed="$mixed $service"
		fi
	done <<<"$SERVICES"
	echo
	if [ -n "$mixed" ]; then
		echo "deployed: mixed:$mixed"
		return 3
	fi
	echo "deployed: unchanged"
}

is() { # is <service> <commit> <snapshot>
	local service=$1 commit=$2 snap=$3 line under
	under=$(grep -E "^$service deploying " "$snap" 2>/dev/null | head -1 | cut -d' ' -f3 || true)
	line=$(grep -E "^$service [0-9a-f]{40} " "$snap" 2>/dev/null | head -1 || true)
	if [ -n "$under" ]; then
		echo "$service's deploy run $under is under way: start again once it has finished"
		return 4
	fi
	if [ -z "$line" ]; then
		echo "$service's deploys couldn't be read, so what it runs is unknown"
		return 4
	fi
	read -r _ sha _ id <<<"$line"
	if [ "$sha" != "$commit" ]; then
		echo "$service runs ${sha:0:12} (deploy run $id), not the dispatched ${commit:0:12}: wait for its Go workflow and deploy on main"
		return 4
	fi
	echo "$service runs the dispatched ${commit:0:12} (deploy run $id)"
}

case "${1:-}" in
"") snapshot ;;
is)
	[ $# -eq 4 ] || { echo "usage: $0 is <service> <commit> <snapshot>" >&2; exit 2; }
	is "$2" "$3" "$4"
	;;
compare)
	[ $# -eq 3 ] || { echo "usage: $0 [compare <start> <end>]" >&2; exit 2; }
	compare "$2" "$3"
	;;
*) echo "usage: $0 [compare <start> <end> | is <service> <commit> <snapshot>]" >&2; exit 2 ;;
esac
