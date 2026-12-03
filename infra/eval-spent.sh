#!/usr/bin/env bash
# What an Eval run spent, as markdown, for its private report (eval.yml's
# "What this run spent"): each cmd/eval results file's case runs, with their
# agents' and judges' cost and the input tokens their turns took (and how many
# the cache served), and each cmd/e2e chat's cost from its transcript ("chat
# cost $…": its model turns and its judge; a chat's transcript gives dollars,
# not tokens). Then the run's total. Never print it to the log: a run's cost
# is private, as the transcripts are.
#
#	infra/eval-spent.sh > spent.md
#
# Run it from the job's directory, after the suites.
set -uo pipefail
echo "## What this run spent"
echo
total=0
for f in results.json results-handoff.json results-doors.json results-tickets.json; do
  [ -f "$f" ] || continue
  line=$(jq -r --arg f "$f" '
    (map(.cost_micro_usd // 0) | add // 0) as $agents | (map(.judge_cost_micro_usd // 0) | add // 0) as $judges
    | "\($agents + $judges) - \($f): \(length) case runs, agents US$\($agents / 1e6 * 100 | round / 100), judges US$\($judges / 1e6 * 100 | round / 100), \(map(.context.prompt_tokens // 0) | add // 0) input tokens (\(map(.context.cache_read_tokens // 0) | add // 0) from the cache), \(map(.context.turns // 0) | add // 0) turns"' "$f") || {
    echo "- $f: couldn't be read"
    continue
  }
  total=$((total + ${line%% *}))
  echo "${line#* }"
done
for f in setup*.md desk*.md invoices*.md replay-intros*.md plan-*.md route*.md; do
  [ -f "$f" ] || continue
  usd=$(grep -h -o -E '^chat cost \$[0-9]+(\.[0-9]+)?' "$f" | head -1 | sed 's/^chat cost \$//')
  if [ -z "$usd" ]; then
    echo "- $f: no chat cost line (the chat didn't end, or wrote none)"
    continue
  fi
  echo "- $f: US\$$usd, its model turns and its judge"
  total=$((total + $(awk -v u="$usd" 'BEGIN { printf "%d", u * 1e6 }')))
done
echo
awk -v t="$total" 'BEGIN { printf "**In all: US$%.2f.** The ceiling written before the dispatch covers the agents'"'"' runs; the judges come on top.\n", t / 1e6 }'
