#!/usr/bin/env bash
# What an Eval run spent, as markdown, for its private report (eval.yml's
# "What this run spent"): each cmd/eval results file's case runs, with their
# agents' and judges' cost and the input tokens their turns took (and how many
# the cache served), and each cmd/e2e chat's cost from its transcript ("chat
# cost $…": its model turns and its judge; a chat's transcript gives dollars,
# not tokens; the bench's holds one line for each of its tasks). What wrote no
# cost is said as not measured, and the total then says "at least": never a 0
# for something nobody counted. Then each suite's cost (eval/suites.json's suites, the floor's
# first) beside its ceiling at the run's repeat (REPEAT, cmd/evalsuites
# -ceiling), so the owner sees what each suite costs, and the run's total.
# Never print it to the log: a run's cost is private, as the transcripts are.
#
#	REPEAT=3 infra/eval-spent.sh > spent.md
#
# Run it from the job's directory, after the suites.
set -uo pipefail
# The suite each results file or chat transcript is from (eval.yml's -out and transcript names).
suite_of() {
  case "$1" in
  results.json) echo cards ;;
  results-handoff.json) echo handoffs ;;
  results-doors.json) echo doors ;;
  results-tickets.json) echo recipe-tickets ;;
  results-waits.json) echo waits ;;
  setup*.md) echo setup ;;
  desk*.md | invoices*.md | replay-intros*.md) echo connect ;;
  plan-*.md) echo plan-words ;;
  route*.md) echo route ;;
  bench*.md) echo bench ;;
  *) echo other ;;
  esac
}
declare -A spent=()
add() { spent[$1]=$((${spent[$1]:-0} + $2)); }
echo "## What this run spent"
echo
total=0 unmeasured=0 read=0
# Every results file eval.yml's steps write (-out results….json): one left out here is spend the report never shows
# (cmd/e2e's TestTheSpendReportReadsEveryResultsFile holds the two lists equal).
for f in results.json results-handoff.json results-doors.json results-tickets.json results-waits.json; do
  [ -f "$f" ] || continue
  read=$((read + 1))
  line=$(jq -r --arg f "$f" '
    (map(.cost_micro_usd // 0) | add // 0) as $agents | (map(.judge_cost_micro_usd // 0) | add // 0) as $judges
    | "\($agents + $judges) - \($f): \(length) case runs, agents US$\($agents / 1e6 * 100 | round / 100), judges US$\($judges / 1e6 * 100 | round / 100), \(map(.context.prompt_tokens // 0) | add // 0) input tokens (\(map(.context.cache_read_tokens // 0) | add // 0) from the cache), \(map(.context.turns // 0) | add // 0) turns"' "$f") || {
    echo "- $f: couldn't be read: not measured"
    unmeasured=$((unmeasured + 1))
    continue
  }
  total=$((total + ${line%% *}))
  add "$(suite_of "$f")" "${line%% *}"
  echo "${line#* }"
done
# Every transcript eval.yml's steps write (-transcript ….md): one left out here is spend the report never shows, as the
# bench's once was (cmd/e2e's TestTheSpendReportReadsEveryTranscript holds the two lists equal).
for f in setup*.md desk*.md invoices*.md replay-intros*.md plan-*.md route*.md bench*.md; do
  # bench-heldout-log.md is that step's log, not a transcript.
  [ -f "$f" ] && [ "$f" != bench-heldout-log.md ] || continue
  read=$((read + 1))
  read -r usd chats <<< "$(grep -h -o -E '^chat cost \$[0-9]+(\.[0-9]+)?' "$f" | sed 's/^chat cost \$//' | awk '{ s += $1; n++ } END { if (n) printf "%.4f %d", s, n }')"
  if [ -z "$usd" ]; then
    echo "- $f: not measured, no chat cost line (the chat didn't end, or wrote none)"
    unmeasured=$((unmeasured + 1))
    continue
  fi
  echo "- $f: US\$$usd, the model turns and judge of its chats ($chats)"
  micro=$(awk -v u="$usd" 'BEGIN { printf "%d", u * 1e6 }')
  total=$((total + micro))
  add "$(suite_of "$f")" "$micro"
done
echo
# Each suite: what it spent in this run, beside its ceiling, what its agents' runs may spend at this run's repeat (the
# judges come on top). The floor's suites first, as the run orders them; a ceiling that can't be worked out says so.
if [ ${#spent[@]} -gt 0 ]; then
  floor=$(jq -r '.floor | join(" ")' eval/suites.json 2>/dev/null) && [ -n "$floor" ] && floor=" $floor " || floor=""
  es=$(mktemp -d)/evalsuites
  go build -o "$es" ./cmd/evalsuites 2>/dev/null || es=""
  echo "### Each suite"
  echo
  echo "| suite | kind | spent | ceiling at repeat ${REPEAT:-3} |"
  echo "|---|---|---|---|"
  for s in $(printf '%s\n' "${!spent[@]}" | sort); do
    # Floor or quality as eval/suites.json says; not read, never guessed, when it can't be read.
    if [ -z "$floor" ]; then kind="not read"; elif [[ "$floor" == *" $s "* ]]; then kind=floor; else kind=quality; fi
    cap="not worked out"
    if [ -n "$es" ] && [ "$s" != other ]; then cap=$("$es" -ceiling -asked "$s" -repeat "${REPEAT:-3}" 2>/dev/null) || cap="not worked out"; fi
    printf '%s\t| %s | %s | %s | %s |\n' "$kind" "$s" "$kind" "$(awk -v t="${spent[$s]}" 'BEGIN { printf "US$%.2f", t / 1e6 }')" "$cap"
  done | sort -s -t "$(printf '\t')" -k1,1 | cut -f2-
  echo
fi
if [ "$read" = 0 ]; then
  echo "**Not measured:** the run left no results file and no transcript."
  exit 0
fi
least=""
[ "$unmeasured" = 0 ] || least="at least "
awk -v t="$total" -v l="$least" 'BEGIN { printf "**In all: %sUS$%.2f.** The ceiling written before the dispatch covers the agents'"'"' runs; the judges come on top.\n", l, t / 1e6 }'
[ "$unmeasured" = 0 ] || echo "Not measured: $unmeasured of the files above."
