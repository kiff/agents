#!/usr/bin/env bash
# Ships a commit's code to one stack's two functions, for deploy.yml: the same steps for production and the test server.
#
#   infra/ship.sh newest               is this commit still main's? deploy=true to GITHUB_OUTPUT, or why not to the summary
#   infra/ship.sh contract             KIFF's live gateway has reached the contract go.mod pins, or it stops
#   infra/ship.sh build                both functions, to build/
#   infra/ship.sh deploy <stack>       their code, and nothing else of them; stack is production or test
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=infra/stack.sh
. infra/stack.sh

newest() {
  local head
  head=$(git ls-remote origin refs/heads/main | cut -f1)
  if [ "$head" = "$(git rev-parse HEAD)" ]; then
    echo "deploy=true" >> "$GITHUB_OUTPUT"
  else
    echo "main is at $head now; its own run deploys it" >> "$GITHUB_STEP_SUMMARY"
  fi
}

# The draft tool sends Cards by the contract go.mod pins (kiff/cloud's contract module). KIFF's live gateway says which
# commit it runs (KIFF-Commit on its health answer); a pin KIFF in production hasn't reached yet would send a Card shape
# it hasn't learned, so the deploy stops until it has. "At or after" is ancestry, not a date. An answer that can't be read
# stops it too: unknown is not a pass. With HEALTH unset (the gateway's health URL), the check is skipped and the summary
# says so.
contract() {
  local pin live status
  pin=$(grep -E '^\s*github\.com/kiff/cloud/contract\s' go.mod | awk '{print $2}' | grep -oE '[0-9a-f]{12}$' || true)
  if [ -z "$pin" ]; then
    echo "::error::go.mod pins no contract commit"; exit 1
  fi
  if [ -z "${HEALTH:-}" ]; then
    echo "- contract: KIFF_GATEWAY_HEALTH isn't set, so KIFF's live commit wasn't checked against the pin $pin" >> "$GITHUB_STEP_SUMMARY"
    return 0
  fi
  live=$(curl -fsS --retry 3 -D - -o /dev/null "$HEALTH" | tr -d '\r' | awk -F': ' 'tolower($1)=="kiff-commit"{print $2}' | grep -oE '^[0-9a-f]{7,40}$' || true)
  if [ -z "$live" ]; then
    echo "::error::KIFF's gateway health answer carries no commit: the deploy stops"; exit 1
  fi
  status=$(curl -fsS --retry 3 "https://api.github.com/repos/kiff/cloud/compare/$pin...$live" | jq -r '.status // empty' || true)
  case "$status" in
    identical|ahead) echo "- contract: KIFF runs $live, at or after the pin $pin" >> "$GITHUB_STEP_SUMMARY" ;;
    behind|diverged) echo "::error::KIFF runs $live, which hasn't reached the contract pin $pin ($status): the deploy stops until KIFF's deploy is live"; exit 1 ;;
    *) echo "::error::couldn't compare KIFF's live $live with the pin $pin: the deploy stops"; exit 1 ;;
  esac
}

build() {
  local cmd
  for cmd in lambda kiffalerts; do
    mkdir -p "build/$cmd"
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -tags lambda.norpc -ldflags=-s -o "build/$cmd/bootstrap" "./cmd/$cmd"
    (cd "build/$cmd" && zip -q -X "../$cmd.zip" bootstrap)
  done
}

deploy() {
  local s sha pair fn arn
  s=$(stack_suffix "$1")
  sha=$(git rev-parse HEAD)
  for pair in "agents$s:lambda" "agents$s-kiffalerts:kiffalerts"; do
    fn=${pair%%:*}
    aws lambda update-function-code --function-name "$fn" --zip-file "fileb://build/${pair##*:}.zip" >/dev/null
    aws lambda wait function-updated-v2 --function-name "$fn"
    # The test server says which commit it runs by this tag, and a try reads it there. The tag goes with the code: a
    # version nobody labelled would be taken for the one before.
    if [ "$1" = test ]; then
      arn=$(aws lambda get-function-configuration --function-name "$fn" --query FunctionArn --output text)
      aws lambda tag-resource --resource "$arn" --tags "commit=$sha"
    fi
    echo "$fn runs $(git rev-parse --short HEAD)"
  done
}

case "${1:-}" in
  newest|contract|build) "$1" ;;
  deploy) deploy "${2:?production or test}" ;;
  *) echo "usage: infra/ship.sh newest | contract | build | deploy <stack>" >&2; exit 2 ;;
esac
