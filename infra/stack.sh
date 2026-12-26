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
# after the repository's immutable prefix. role is deploy, or eval
# on the test stack alone: production has no role but its deploy's.
github_subject() {
  case "$1:$2" in
    production:deploy) printf 'environment:production' ;;
    test:deploy | test:eval) printf 'environment:test' ;;
    *) echo "no GitHub role $2 on the $1 stack" >&2; return 1 ;;
  esac
}

# stack_suffix <stack>: what every name the stack makes ends with, so neither
# stack's run can write over the other's table, functions, roles, schedules,
# secrets or keys, whichever account it runs in.
stack_suffix() {
  case "$1" in
    production) printf '' ;;
    test) printf '%s' -test ;;
    *) echo "no stack $1" >&2; return 1 ;;
  esac
}

# Production's AWS account, as the SHA-256 of its id: the test stack refuses
# it outright. The hash keeps the id out of this public repository.
PRODUCTION_ACCOUNT_SHA256=4a239c5ff57402fba6420ffd0141271a353fceae91dab1f0234dad291580193e

sha256_of() {
  if type -P sha256sum >/dev/null; then printf '%s' "$1" | sha256sum | cut -c1-64
  else printf '%s' "$1" | shasum -a 256 | cut -c1-64; fi
}

# env_main_only <protection> <policies>: the GitHub "test" environment admits
# main alone. protection is its deployment_branch_policy as
# [protected_branches,custom_branch_policies] ("[false,true]"); policies are its
# branch policies as type:name, comma-separated ("branch:main").
env_main_only() {
  [ "$1" = "[false,true]" ] && [ "$2" = "branch:main" ] && return 0
  echo "AGENTS_STACK=test: kiff/agents' GitHub environment test must admit main alone; nothing was changed" >&2
  return 1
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
  [ "$(sha256_of "$account")" != "$PRODUCTION_ACCOUNT_SHA256" ] || { echo "AGENTS_STACK=test: these credentials are production's account; nothing was changed" >&2; return 1; }
  [ -n "$planques" ] || { echo "AGENTS_STACK=test needs AGENTS_PLANQUES, the test stack's planque; nothing was changed" >&2; return 1; }
  local urls=() u
  IFS=, read -ra u <<<"$planques"; urls+=("${u[@]}")
  if [ -n "$notify" ]; then IFS=, read -ra u <<<"$notify"; urls+=("${u[@]}"); fi
  for url in "${urls[@]}"; do
    host=$(host_of "$url")
    case "$host" in
      "" | *[!a-z0-9.-]* | *[!0-9.]*) ;;
      *) echo "AGENTS_STACK=test: an address by number ($host) can't be checked; give a host name; nothing was changed" >&2; return 1 ;;
    esac
    case "$host" in
      "" | *[!a-z0-9.-]*) echo "AGENTS_STACK=test: \"$url\" has no plain host name; nothing was changed" >&2; return 1 ;;
      kiff.dev | *.kiff.dev) echo "AGENTS_STACK=test: a setting points at a kiff.dev host ($host), production's domain; nothing was changed" >&2; return 1 ;;
    esac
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

# label_commit <stack> <function> <commit>: what the test server says it runs, which whoever tries something there reads
# first. Set to "changing" before a function's code changes and to the commit after it, so a deploy that stops in between
# never leaves the commit before. Production's functions carry no such label, and their deploy role may set none.
label_commit() {
  [ "$1" = test ] || return 0
  local arn
  arn=$(aws lambda get-function-configuration --function-name "$2" --query FunctionArn --output text) &&
    aws lambda tag-resource --resource "$arn" --tags "commit=$3"
}

# commit_here: the commit this tree stands on, and "-changed" after it where a tracked file isn't as committed.
commit_here() {
  local sha
  sha=$(git rev-parse HEAD) || return 1
  if git diff --quiet HEAD --; then printf '%s' "$sha"; else printf '%s-changed' "$sha"; fi
}
