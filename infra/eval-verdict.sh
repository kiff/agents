#!/usr/bin/env bash
# A quality suite's verdict, as eval.yml's steps end on it: passed, failed or
# not measured, with how many of its case runs ran. A suite that measured
# nothing never reads as passed: its step ends red, and its annotation (title
# "not measured", the step's name first) tells infra/eval-carry.sh that this
# run has no verdict to carry for it (eval.Suites.Carry), and kiff/tafs'
# Upgrade gate never takes the run as a pass.
#
#	infra/eval-verdict.sh not-measured "<step name>" "<why>"
#	infra/eval-verdict.sh measured "<step name>" <the suite's exit status> <case runs that ran>
#
# Each line also goes to verdicts.md, uploaded with the private report.
set -uo pipefail
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
kind=${1:-}
step=${2:-}
[ -n "$step" ] || { echo "usage: $0 not-measured|measured <step name> ..." >&2; exit 2; }
say() {
  echo "$step: $1" >> verdicts.md
  echo "$step: **$1**" >> "$summary"
}
not_measured() {
  say "not measured, $1"
  echo "::error title=not measured::$step: $1"
  exit 1
}
case "$kind" in
not-measured)
  [ $# -eq 3 ] && [ -n "$3" ] || { echo "usage: $0 not-measured <step name> <why>" >&2; exit 2; }
  not_measured "$3"
  ;;
measured)
  [ $# -eq 4 ] || { echo "usage: $0 measured <step name> <exit status> <case runs>" >&2; exit 2; }
  status=$3 runs=$4
  [[ "$status" =~ ^[0-9]+$ ]] || { echo "exit status $status isn't a number" >&2; exit 2; }
  # A count that can't be read is none: the step can't show it measured anything.
  [[ "$runs" =~ ^[0-9]+$ ]] || runs=0
  if [ "$runs" = 0 ]; then
    if [ "$status" = 0 ]; then
      not_measured "it ran no case"
    fi
    say "failed, no case ran"
    exit "$status"
  fi
  if [ "$status" = 0 ]; then
    say "passed, $runs case runs"
  else
    say "failed, $runs case runs"
  fi
  exit "$status"
  ;;
*)
  echo "usage: $0 not-measured|measured <step name> ..." >&2
  exit 2
  ;;
esac
