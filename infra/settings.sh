#!/usr/bin/env bash
# Says which settings of a stack's two functions aren't as infra/settings.tsv has them, beside the other stack's as this
# computer last read it. It reads the functions and changes nothing on them, writes names and never a value, and never
# fails the run that calls it. Run it once for each stack from one computer that reaches both: a run of infra/aws.sh on a
# machine that's thrown away has no other stack to compare with, and says only which settings the file doesn't have.
#
# Usage: [AGENTS_STACK=test] infra/settings.sh
# Config: AGENTS_REGION (eu-west-1), AGENTS_SETTINGS_DIR ($HOME/.agents-settings), where what's compared is kept
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/stack.sh"
STACK=$(stack_name) || exit 0
S=$(stack_suffix "$STACK") || exit 0
for fn in agents "agents-kiffalerts"; do
  name=agents$S${fn#agents}
  echo "settings of $name:" >&2
  aws --region "${AGENTS_REGION:-eu-west-1}" lambda get-function-configuration --function-name "$name" --query Environment.Variables --output json |
    python3 "$HERE/settings_alike.py" "$HERE/settings.tsv" "${AGENTS_SETTINGS_DIR:-$HOME/.agents-settings}/$fn" "$STACK" >&2 ||
    echo "settings: they couldn't be compared" >&2
done
exit 0
