# Which stack infra/aws.sh builds. Sourced by it, and by stack_test.go.
#
# AGENTS_STACK unset (or "production"): production, exactly as before.
# AGENTS_STACK=test: the test stack, in its own AWS account. There, the
# GitHub roles trust only kiff/agents' protected "test" environment, never a
# branch, and the run stops before it changes anything unless the account and
# every pointer are the test stack's own.

# stack_name: the stack this run builds, or a refusal for any other value.
stack_name() {
  case "${AGENTS_STACK:-production}" in
    production | test) printf '%s' "${AGENTS_STACK:-production}" ;;
    *) echo "AGENTS_STACK is production or test, not \"$AGENTS_STACK\"" >&2; return 1 ;;
  esac
}

# github_subject <stack> <role>: what a GitHub role's OIDC subject ends with,
# after the repository's immutable prefix. role is deploy, eval or
# eval-branches. The test stack has no branch role: a branch never reaches it.
github_subject() {
  case "$1:$2" in
    production:deploy | production:eval) printf 'ref:refs/heads/main' ;;
    production:eval-branches) printf 'ref:refs/heads/*' ;;
    test:deploy | test:eval) printf 'environment:test' ;;
    *) echo "no GitHub role $2 on the $1 stack" >&2; return 1 ;;
  esac
}

# host_of <url>: the URL's host, lower case, with no path, query, fragment,
# userinfo, port or trailing dot.
host_of() {
  local h=${1#*://}
  h=${h%%[/?#]*}
  h=${h##*@}
  h=${h%%:*}
  h=${h%.}
  printf '%s' "$h" | tr '[:upper:]' '[:lower:]'
}

# The production hosts and buckets a test stack must never point at.
PRODUCTION_HOSTS="planque.kiff.dev cloud.tafs.kiff.dev"
PRODUCTION_BUCKETS="kiff-agents-attachments kiff-agents-eval-reports"

# stack_check <stack> <account> <expected account> <planques> <notify urls>
# <attachments bucket> <reports bucket>: on test, refuses (before any change)
# unless the credentials are the expected account and no pointer is
# production's. Production passes as before.
stack_check() {
  local stack=$1 account=$2 want=$3 planques=$4 notify=$5 attachments=$6 reports=$7 url host p b
  [ "$stack" = production ] && return 0
  [ -n "$want" ] || { echo "AGENTS_STACK=test needs AGENTS_EXPECT_ACCOUNT, the test account's id; nothing was changed" >&2; return 1; }
  [ "$account" = "$want" ] || { echo "AGENTS_STACK=test: these credentials aren't the expected test account; nothing was changed" >&2; return 1; }
  [ -n "$planques" ] || { echo "AGENTS_STACK=test needs AGENTS_PLANQUES, the test stack's planque; nothing was changed" >&2; return 1; }
  for url in ${planques//,/ } ${notify//,/ }; do
    host=$(host_of "$url")
    for p in $PRODUCTION_HOSTS; do
      case "$host" in
        "$p" | *."$p") echo "AGENTS_STACK=test: a setting points at production ($p); nothing was changed" >&2; return 1 ;;
      esac
    done
  done
  for b in "$attachments" "$reports"; do
    [ -n "$b" ] || { echo "AGENTS_STACK=test needs its own AGENTS_ATTACHMENTS_BUCKET and AGENTS_EVAL_BUCKET; nothing was changed" >&2; return 1; }
    for p in $PRODUCTION_BUCKETS; do
      [ "$b" = "$p" ] && { echo "AGENTS_STACK=test: bucket $b is production's; nothing was changed" >&2; return 1; }
    done
  done
  return 0
}
