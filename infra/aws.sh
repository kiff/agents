#!/usr/bin/env bash
# Creates kiff/agents on AWS, or brings it back in line. Safe to run again:
# each part is looked up first and only made or updated when it differs.
#
#   agents               DynamoDB: the one table (pk, sk), on-demand, TTL on "ttl",
#                        no indexes, no streams.
#   agents               Lambda (cmd/lambda, provided.al2023, arm64): the API behind
#                        an AWS_IAM function URL in RESPONSE_STREAM mode; background
#                        runs, schedule firings and the sweep. Async retries off.
#   agents-kiffalerts    Lambda (cmd/kiffalerts): only POST /kiff/alerts, behind a
#                        URL with no IAM auth (KIFF signs each alert), BUFFERED;
#                        and POST /planque/hands (planque signs each note) once
#                        PLANQUE_HAND_KEYS is set in the shell that runs this:
#                        planque's hand-over public key(s), SPKI base64url, read
#                        back from planque's KMS key. Unset, that route is 404.
#   agents-lambda        the API function's role.
#   agents-kiffalerts    the alerts function's role: only the run items an answer
#                        touches, and the KIFF accounts' secrets.
#   agents-scheduler     the role EventBridge Scheduler invokes the API function with.
#   agents               the schedule group: the agents' schedules (s-<hash>) and
#                        agents-sweep, every minute.
#   kiff-agents-attachments  S3: the files people attach to chat messages
#                        (kiff/tafs#209), private, encrypted, TLS only. The sweep
#                        removes each when its message goes; a lifecycle rule
#                        removes anything left 38 days on (30 days' retention and
#                        the week a record outlives it). The files tafs' runs
#                        deliver are under delivered/: the sweep removes each
#                        30 days on, and their own rule anything left at 31.
#                        People's data exports are under exports/: the sweep
#                        removes each a day on, and their own rule anything
#                        left at 2.
#
# Secrets (made by a person or by tafs cloud, never by this script, except the
# model key below):
#   agents/<tenant>/<key_ref>      an agent's KIFF key            AGENTS_SECRETS_PREFIX
#                                  (written by tafs cloud before the keys'
#                                  key below; now read, moved and deleted)
#   agents-accounts/<KIFF account> {"tenant","secret"} for alerts KIFF_ACCOUNTS_PREFIX
#   agents-drafts/<tenant>/<draft> a taf draft's claim secret     AGENTS_DRAFTS_PREFIX
#                                  (written by the API function before the
#                                  drafts' key below; now only read and deleted)
#   agents-sealing/<tenant>        the key a tenant's chats seal  AGENTS_SEALING_PREFIX
#                                  their kept reads with (#172; made by the
#                                  API function, the first time it's needed)
#   agents-model/anthropic         the model provider's key       AGENTS_MODEL_KEY_SECRET
#
# The model key's secret can be another one in the region, outside the agents'
# prefix: a replica of the key the caller already keeps, for example
# (AGENTS_MODEL_KEY_SECRET=<name>). Unset, an existing function keeps the one it
# already reads, and a new one uses agents-model/anthropic. When it doesn't
# exist, the key is read from
# stdin, so it never appears in a command line or a log:
#
#   some-command-printing-the-key | infra/aws.sh
#
# Needs an aws-cli recent enough for add-permission --invoked-via-function-url
# (2.28 is not); the deploy workflow uses the current one.
#
# Nothing account-specific is written here: the account comes from the
# caller's credentials, and ARNs are built from it at run time.
#
# No AGENTS_GATEWAYS or AGENTS_KIFF_API: KIFF's gateway and API are the
# defaults, and they come as a pair (cmd/lambda's kiffAPIFor).
#
# Usage: infra/aws.sh            (from the repository root)
# Config: AGENTS_REGION (eu-west-1), AGENTS_CALLER_ROLE (tafs-cloud-lambda), the
# IAM role whose sessions may call the API; AGENTS_PLANQUES
# (https://planque.kiff.dev), the planques a definition may name (#91);
# AGENTS_NOTIFY_URLS (as the function has it, else none), the URLs a run may be
# announced to when it ends
# or pauses (kiff/tafs#206); AGENTS_RUN_GRANTS (as the function has it, else
# unset), whether a member's run takes the account's run grant: unset, no;
# take; require; AGENTS_TOTALS (as the function has it, else unset), record
# totals: "record" turns them on (runner.Runner.RecordTotals), anything else off.
# AGENTS_STACK (unset: production, as before; or test) and, on test,
# AGENTS_EXPECT_ACCOUNT, the test account's id: on the test stack the GitHub
# roles trust only kiff/agents' protected "test" environment (no branch role),
# and the run stops before any change unless the account is that one and not
# production's, the "test" environment admits main alone, and no planque or
# notify URL is a kiff.dev host or an address by number, and no bucket is
# production's (infra/stack.sh). On test every name this script makes ends in
# -test (agents-test, agents-test-lambda, agents-test/, alias/agents-test-keys,
# ...), so neither stack can write over the other's. On test, also give
# AGENTS_PLANQUES, AGENTS_ATTACHMENTS_BUCKET and AGENTS_EVAL_BUCKET.
set -euo pipefail
. "$(dirname "$0")/bedrock-policy.sh"

REGION=${AGENTS_REGION:-eu-west-1}
CALLER_ROLE=${AGENTS_CALLER_ROLE:-tafs-cloud-lambda}
# Which stack this run builds (infra/stack.sh): unset is production, as before.
# Every name below ends with the stack's suffix: none on production, -test on
# the test stack, so neither can write over the other's.
. "$(dirname "$0")/stack.sh"
STACK=$(stack_name) || exit 1
S=$(stack_suffix "$STACK") || exit 1
TABLE=agents$S
FN=agents$S
ALERTS_FN=agents$S-kiffalerts
ROLE=agents$S-lambda
ALERTS_ROLE=agents$S-kiffalerts
SCHED_ROLE=agents$S-scheduler
GROUP=agents$S
SWEEP=agents$S-sweep
SECRETS_PREFIX=agents$S/
ACCOUNTS_PREFIX=agents$S-accounts/
# Claim secrets of taf drafts the setup agent submits (#91): outside the agents'
# key prefix, so no key reference can name one.
DRAFTS_PREFIX=agents$S-drafts/
# Each tenant's key for what its chats keep of their reads (#172): outside the
# agents' key prefix too.
SEALING_PREFIX=agents$S-sealing/
# The one KMS key draft records are sealed with in the table: a record costs
# nothing of its own, where a secret per draft cost $0.40 a month for as long
# as it was kept.
DRAFTS_KEY_ALIAS=alias/agents$S-drafts
# The one KMS key the tafs' KIFF keys are sealed with in the table, another
# than the drafts' one: a role that may open drafts may not open keys, and
# the reverse. tafs cloud writes keys through the API (AGENTS_KEY_WRITERS),
# never this key or the table.
KEYS_KEY_ALIAS=alias/agents$S-keys
PLANQUES=${AGENTS_PLANQUES:-https://planque.kiff.dev}
NOTIFY_URLS=${AGENTS_NOTIFY_URLS:-}
MODEL_SECRET=${AGENTS_MODEL_KEY_SECRET:-agents$S-model/anthropic}
RUN_GRANTS=${AGENTS_RUN_GRANTS:-}
TOTALS=${AGENTS_TOTALS:-}
ATTACHMENTS=${AGENTS_ATTACHMENTS_BUCKET:-kiff-agents-attachments}
REPORTS=${AGENTS_EVAL_BUCKET:-kiff-agents-eval-reports}

# The aws binary by its path, not `command aws`: macOS's bash 3.2 exits under
# set -e when a `command` call fails, even on the left of `|| true`.
AWS_BIN=$(type -P aws)
aws() { "$AWS_BIN" --region "$REGION" --output text "$@"; }
say() { echo "• $*" >&2; }
# A setting as a function has it: empty when it has none, or when the function
# doesn't exist yet (a first run). Any other failed read stops the run, so a
# rerun never drops a setting, the owner's hold switch among them, because one
# read failed.
kept() { # function, setting
  local out err
  err=$(mktemp)
  if out=$(aws lambda get-function-configuration --function-name "$1" --query "Environment.Variables.$2" 2>"$err"); then
    rm -f "$err"
    [ "$out" = "None" ] && out=""
    printf '%s' "$out"
  elif grep -q ResourceNotFoundException "$err"; then
    rm -f "$err"
  else
    rm -f "$err"
    echo "couldn't read $2 from $1: stopping, so this run doesn't drop it" >&2
    return 1
  fi
}

# An existing function keeps the model key's secret it already reads: a rerun
# without AGENTS_MODEL_KEY_SECRET must never point it at another secret.
if [ -z "${AGENTS_MODEL_KEY_SECRET:-}" ]; then
  current=$(aws lambda get-function-configuration --function-name "$FN" \
    --query 'Environment.Variables.AGENTS_MODEL_KEY_SECRET' 2>/dev/null || true)
  if [ -n "$current" ] && [ "$current" != "None" ]; then MODEL_SECRET=$current; fi
fi
# And the URLs runs are announced to: a rerun without AGENTS_NOTIFY_URLS keeps
# them, and tafs cloud's public URL (its TAFS_PUBLIC_URL + /v1/runs/ended) must
# be among them, or every run Coach hands a taf is refused.
if [ -z "${AGENTS_NOTIFY_URLS+set}" ]; then
  current=$(aws lambda get-function-configuration --function-name "$FN" \
    --query 'Environment.Variables.AGENTS_NOTIFY_URLS' 2>/dev/null || true)
  if [ -n "$current" ] && [ "$current" != "None" ]; then NOTIFY_URLS=$current; fi
fi
# And whether it takes run grants: a rerun without AGENTS_RUN_GRANTS keeps it.
if [ -z "${AGENTS_RUN_GRANTS+set}" ]; then
  current=$(aws lambda get-function-configuration --function-name "$FN" \
    --query 'Environment.Variables.AGENTS_RUN_GRANTS' 2>/dev/null || true)
  if [ -n "$current" ] && [ "$current" != "None" ]; then RUN_GRANTS=$current; fi
fi
# And record totals: a rerun without AGENTS_TOTALS keeps them, so a hand run
# after the switch never turns them off while the apps show the record's count.
if [ -z "${AGENTS_TOTALS+set}" ]; then
  current=$(aws lambda get-function-configuration --function-name "$FN" \
    --query 'Environment.Variables.AGENTS_TOTALS' 2>/dev/null || true)
  if [ -n "$current" ] && [ "$current" != "None" ]; then TOTALS=$current; fi
fi
# And the Bedrock backup's settings (docs/runs.md): its source and fallback,
# the day's cap, each account's share of it, the store reviewers' slice (the
# accounts it's for and its size), and the accounts with shares of their own; and whether delivered files are shown
# (AGENTS_FILES_SHOWN); and the run switches set by hand: whether runs get the
# result tool (AGENTS_RESULTS), how many runs a tenant may have going
# (AGENTS_TENANT_RUNS), and whether a held call is kept until the run ends
# (AGENTS_KIFF_HOLD, the owner's switch). One given is set (empty removes it),
# one not given is kept as the function has it, so a rerun never turns any of
# them on or off, or changes a limit, by itself. cmd/lambda reads each; infra's
# test checks every setting it reads is written or kept here.
BEDROCK_ENV=""
for k in AGENTS_MODEL_SOURCE AGENTS_BEDROCK_FALLBACK AGENTS_BEDROCK_DAILY_USD AGENTS_BEDROCK_ACCOUNT_DAILY_USD \
  AGENTS_BEDROCK_UNBOUNDED_DAILY_USD \
  AGENTS_BEDROCK_RESERVED_USD AGENTS_BEDROCK_RESERVED_TENANTS AGENTS_BEDROCK_TENANT_CAPS AGENTS_FILES_SHOWN \
  AGENTS_RESULTS AGENTS_TENANT_RUNS AGENTS_KIFF_HOLD; do
  if [ -n "${!k+set}" ]; then
    v=${!k}
  else
    v=$(kept "$FN" "$k")
  fi
  if [ -n "$v" ]; then
    if [ "$k" = AGENTS_BEDROCK_RESERVED_TENANTS ]; then
      # Tenant ids, comma-separated.
      # Never echoed: tenant ids stay out of the run's log.
      case "$v" in *[!A-Za-z0-9.,]*) echo "$k is tenant ids (letters and digits) separated by commas, and this one isn't" >&2; exit 1 ;; esac
    elif [ "$k" = AGENTS_BEDROCK_TENANT_CAPS ]; then
      # tenant=usd pairs, comma-separated. Never echoed, as above.
      case "$v" in *[!A-Za-z0-9.,=]*) echo "$k is tenant=usd pairs (letters, digits and a dot) separated by commas, and this one isn't" >&2; exit 1 ;; esac
    else
      case "$v" in *[!A-Za-z0-9.]*) echo "$k is letters, digits and a dot, not \"$v\"" >&2; exit 1 ;; esac
    fi
    BEDROCK_ENV="$BEDROCK_ENV,\"$k\":\"$v\""
  fi
done

ACCOUNT=$(aws sts get-caller-identity --query Account)
# The test stack stops here unless the account and every pointer are its own.
stack_check "$STACK" "$ACCOUNT" "${AGENTS_EXPECT_ACCOUNT:-}" "$PLANQUES" "$NOTIFY_URLS" "$ATTACHMENTS" "$REPORTS" || exit 1
if [ "$STACK" != production ]; then
  # The GitHub environment its roles trust must admit main alone.
  env_main_only \
    "$(gh api repos/kiff/agents/environments/test --jq '[.deployment_branch_policy.protected_branches, .deployment_branch_policy.custom_branch_policies]|tojson' 2>/dev/null || true)" \
    "$(gh api repos/kiff/agents/environments/test/deployment-branch-policies --jq '[.branch_policies[]|"\(.type // "branch"):\(.name)"]|join(",")' 2>/dev/null || true)" || exit 1
  say "building the $STACK stack (names end in $S)"
fi
ARN_FN="arn:aws:lambda:$REGION:$ACCOUNT:function:$FN"
ARN_TABLE="arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE"
ARN_SECRET="arn:aws:secretsmanager:$REGION:$ACCOUNT:secret"

# --- The drafts' key -------------------------------------------------------

# Made once, kept: deleting it makes every draft record unreadable. Only the
# account administers it; the API function's role may use it, through its
# policy below, only with a draft's encryption context.
DRAFTS_KEY=$(aws kms describe-key --key-id "$DRAFTS_KEY_ALIAS" --query KeyMetadata.Arn 2>/dev/null || true)
if [ -z "$DRAFTS_KEY" ] || [ "$DRAFTS_KEY" = "None" ]; then
  say "creating the drafts' KMS key"
  DRAFTS_KEY=$(aws kms create-key --description "kiff/agents: seals taf draft records" \
    --key-usage ENCRYPT_DECRYPT --key-spec SYMMETRIC_DEFAULT --query KeyMetadata.Arn)
  aws kms create-alias --alias-name "$DRAFTS_KEY_ALIAS" --target-key-id "$DRAFTS_KEY"
fi
# The same for the tafs' keys: deleting it makes every key in the table
# unreadable.
KEYS_KEY=$(aws kms describe-key --key-id "$KEYS_KEY_ALIAS" --query KeyMetadata.Arn 2>/dev/null || true)
if [ -z "$KEYS_KEY" ] || [ "$KEYS_KEY" = "None" ]; then
  say "creating the tafs' keys' KMS key"
  KEYS_KEY=$(aws kms create-key --description "kiff/agents: seals the tafs' KIFF keys" \
    --key-usage ENCRYPT_DECRYPT --key-spec SYMMETRIC_DEFAULT --query KeyMetadata.Arn)
  aws kms create-alias --alias-name "$KEYS_KEY_ALIAS" --target-key-id "$KEYS_KEY"
fi

# --- The table -------------------------------------------------------------

if ! aws dynamodb describe-table --table-name "$TABLE" >/dev/null 2>&1; then
  aws dynamodb create-table --table-name "$TABLE" --billing-mode PAY_PER_REQUEST \
    --attribute-definitions AttributeName=pk,AttributeType=S AttributeName=sk,AttributeType=S \
    --key-schema AttributeName=pk,KeyType=HASH AttributeName=sk,KeyType=RANGE >/dev/null
  aws dynamodb wait table-exists --table-name "$TABLE"
  say "created table $TABLE"
fi
if [ "$(aws dynamodb describe-time-to-live --table-name "$TABLE" --query TimeToLiveDescription.TimeToLiveStatus)" != "ENABLED" ]; then
  aws dynamodb update-time-to-live --table-name "$TABLE" --time-to-live-specification Enabled=true,AttributeName=ttl >/dev/null
  say "turned on TTL for $TABLE"
fi
# Point-in-time recovery: the last 35 days can be restored, in the region, as
# the security page says of our databases' backups.
if [ "$(aws dynamodb describe-continuous-backups --table-name "$TABLE" --query ContinuousBackupsDescription.PointInTimeRecoveryDescription.PointInTimeRecoveryStatus)" != "ENABLED" ]; then
  aws dynamodb update-continuous-backups --table-name "$TABLE" --point-in-time-recovery-specification PointInTimeRecoveryEnabled=true >/dev/null
  say "turned on point-in-time recovery for $TABLE"
fi

# Deletion protection: the table can't be dropped by one command, by hand or
# by a script; a person turns it off first.
if [ "$(aws dynamodb describe-table --table-name "$TABLE" --query Table.DeletionProtectionEnabled)" != "True" ]; then
  aws dynamodb update-table --table-name "$TABLE" --deletion-protection-enabled >/dev/null
  say "turned on deletion protection for $TABLE"
fi

# --- Attached files (kiff/tafs#209) ------------------------------------------

# Every bucket here blocks all public access, set once: a new bucket has it on
# already, and the Infra workflow's role may never change it (nor delete a
# bucket's policy). So it's written only when it isn't all on, and a bucket
# that lost it stops the run for a person to set it again.
private_bucket() {
  [ "$(aws s3api get-public-access-block --bucket "$1" --query 'PublicAccessBlockConfiguration.[BlockPublicAcls,IgnorePublicAcls,BlockPublicPolicy,RestrictPublicBuckets]' 2>/dev/null)" = "$(printf 'True\tTrue\tTrue\tTrue')" ] && return
  aws s3api put-public-access-block --bucket "$1" --public-access-block-configuration \
    BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true || {
    echo "bucket $1 doesn't block all public access, and this role may not change that: a person sets all four" >&2; exit 1; }
  say "bucket $1: public access blocked"
}

# A bucket's policy too: the Infra workflow's role may never write one (a
# policy can grant another account without being public), so it's written only
# when it isn't already this script's, and a bucket whose policy differs stops
# the run for a person.
bucket_policy() { # bucket, policy JSON
  local live
  live=$(aws s3api get-bucket-policy --bucket "$1" --query Policy 2>/dev/null || true)
  [ -n "$live" ] && [ "$(jq -S -c . <<<"$live")" = "$(jq -S -c . <<<"$2")" ] && return
  aws s3api put-bucket-policy --bucket "$1" --policy "$2" || {
    echo "bucket $1's policy isn't the one this script writes, and this role may not change it: a person sets it" >&2; exit 1; }
  say "bucket $1: policy written"
}

# The app uploads and downloads through presigned URLs only: nothing in the
# bucket is public, and S3 refuses any request not over TLS.
if ! aws s3api head-bucket --bucket "$ATTACHMENTS" >/dev/null 2>&1; then
  aws s3api create-bucket --bucket "$ATTACHMENTS" --create-bucket-configuration LocationConstraint="$REGION" >/dev/null
  say "created bucket $ATTACHMENTS"
fi
# People's files stay in the region (eu-west-1 unless AGENTS_REGION says): a
# bucket of that name anywhere else stops here.
where=$(aws s3api get-bucket-location --bucket "$ATTACHMENTS" --query LocationConstraint)
[ "$where" = "$REGION" ] || { echo "bucket $ATTACHMENTS is in $where, not $REGION" >&2; exit 1; }
private_bucket "$ATTACHMENTS"
aws s3api put-bucket-ownership-controls --bucket "$ATTACHMENTS" --ownership-controls 'Rules=[{ObjectOwnership=BucketOwnerEnforced}]'
aws s3api put-bucket-encryption --bucket "$ATTACHMENTS" --server-side-encryption-configuration \
  '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
aws s3api put-bucket-lifecycle-configuration --bucket "$ATTACHMENTS" --lifecycle-configuration \
  '{"Rules":[{"ID":"leftovers-38-days","Status":"Enabled","Filter":{"Prefix":""},"Expiration":{"Days":38},"AbortIncompleteMultipartUpload":{"DaysAfterInitiation":1}},{"ID":"delivered-31-days","Status":"Enabled","Filter":{"Prefix":"delivered/"},"Expiration":{"Days":31}},{"ID":"exports-2-days","Status":"Enabled","Filter":{"Prefix":"exports/"},"Expiration":{"Days":2}}]}'
bucket_policy "$ATTACHMENTS" '{"Version":"2012-10-17","Statement":[{"Sid":"tls-only","Effect":"Deny","Principal":"*","Action":"s3:*",
 "Resource":["arn:aws:s3:::'"$ATTACHMENTS"'","arn:aws:s3:::'"$ATTACHMENTS"'/*"],"Condition":{"Bool":{"aws:SecureTransport":"false"}}}]}'

# --- The model key ---------------------------------------------------------

if ! aws secretsmanager describe-secret --secret-id "$MODEL_SECRET" >/dev/null 2>&1; then
  if [ -t 0 ]; then
    echo "the model key's secret $MODEL_SECRET doesn't exist: pipe the key into this script" >&2
    exit 1
  fi
  KEY=$(tr -d '[:space:]')
  [ -n "$KEY" ] || { echo "no model key on stdin" >&2; exit 1; }
  # printf is a builtin: the key reaches the CLI on its stdin, never in an argv.
  printf %s "$KEY" | aws secretsmanager create-secret --name "$MODEL_SECRET" --secret-string file:///dev/stdin >/dev/null
  unset KEY
  say "stored the model key in $MODEL_SECRET"
fi

# --- Roles -----------------------------------------------------------------

# Each role carries the permissions boundary agents-boundary once
# infra/github-infra.sh has made it: the most the role may ever do, whatever
# its own policy says. The Infra workflow's role may write a role only while
# it carries it, and may never change a trust, so a trust is written only
# when it differs (by a person) and the boundary before any policy.
BOUNDARY="arn:aws:iam::$ACCOUNT:policy/agents-boundary"
aws iam get-policy --policy-arn "$BOUNDARY" >/dev/null 2>&1 || BOUNDARY=""
role() { # name, trust policy JSON
  if ! aws iam get-role --role-name "$1" >/dev/null 2>&1; then
    aws iam create-role --role-name "$1" --assume-role-policy-document "$2" ${BOUNDARY:+--permissions-boundary "$BOUNDARY"} >/dev/null
    say "created role $1"
    return
  fi
  if [ "$(aws iam get-role --role-name "$1" --query Role.AssumeRolePolicyDocument --output json | jq -S -c .)" != "$(jq -S -c . <<<"$2")" ]; then
    aws iam update-assume-role-policy --role-name "$1" --policy-document "$2"
    say "role $1: trust updated"
  fi
  if [ -n "$BOUNDARY" ] && [ "$(aws iam get-role --role-name "$1" --query Role.PermissionsBoundary.PermissionsBoundaryArn)" != "$BOUNDARY" ]; then
    aws iam put-role-permissions-boundary --role-name "$1" --permissions-boundary "$BOUNDARY"
    say "role $1: boundary agents-boundary"
  fi
}

LAMBDA_TRUST='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}'
SCHED_TRUST=$(cat <<EOF
{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"scheduler.amazonaws.com"},"Action":"sts:AssumeRole",
 "Condition":{"StringEquals":{"aws:SourceAccount":"$ACCOUNT"}}}]}
EOF
)
role "$ROLE" "$LAMBDA_TRUST"
role "$ALERTS_ROLE" "$LAMBDA_TRUST"
role "$SCHED_ROLE" "$SCHED_TRUST"

LOGS='{"Effect":"Allow","Action":["logs:CreateLogStream","logs:PutLogEvents"],"Resource":"arn:aws:logs:'"$REGION:$ACCOUNT"':log-group:/aws/lambda/agents*:*"}'
ITEMS='"dynamodb:GetItem","dynamodb:BatchGetItem","dynamodb:Query","dynamodb:PutItem","dynamodb:UpdateItem","dynamodb:DeleteItem","dynamodb:BatchWriteItem","dynamodb:ConditionCheckItem"'

# The API function: every item of its table (no scans, no table changes), the
# agents' keys and the model key, invoking itself for background runs, and the
# schedules of its own group, made with the scheduler's role. For taf drafts
# (#91) it also creates an agent's key when it claims one, never over an
# existing secret, and seals the drafts' records with the drafts' key, only
# under a draft's encryption context; the claim secrets kept under their own
# prefix before are only read and deleted.
# It makes and reads each tenant's sealing key (#172), never replacing one.
# It reads, writes and deletes attached files, and lists them to remove an
# agent's or a tenant's (kiff/tafs#209).
# The tafs' keys' old secrets, moved to the table, are deleted with a
# recovery window; it restores one only to delete it at once, when its key is
# removed or its account erased.
aws iam put-role-policy --role-name "$ROLE" --policy-name agents --policy-document "$(cat <<EOF
{"Version":"2012-10-17","Statement":[
 $LOGS,
 {"Effect":"Allow","Action":[$ITEMS],"Resource":"$ARN_TABLE"},
 {"Effect":"Allow","Action":"secretsmanager:GetSecretValue","Resource":["$ARN_SECRET:${SECRETS_PREFIX}*","$ARN_SECRET:${MODEL_SECRET}-??????","$ARN_SECRET:${DRAFTS_PREFIX}*","$ARN_SECRET:${SEALING_PREFIX}*","$ARN_SECRET:${ACCOUNTS_PREFIX}*"]},
 {"Effect":"Allow","Action":"secretsmanager:CreateSecret","Resource":["$ARN_SECRET:${SECRETS_PREFIX}*","$ARN_SECRET:${SEALING_PREFIX}*"]},
 {"Effect":"Allow","Action":["kms:Encrypt","kms:Decrypt"],"Resource":"$DRAFTS_KEY",
  "Condition":{"StringEquals":{"kms:EncryptionContext:purpose":"kiff/agents draft record v1"},
   "ForAllValues:StringEquals":{"kms:EncryptionContextKeys":["purpose","tenant","draft"]},
   "Null":{"kms:EncryptionContext:tenant":"false","kms:EncryptionContext:draft":"false"}}},
 {"Effect":"Allow","Action":["kms:Encrypt","kms:Decrypt"],"Resource":"$KEYS_KEY",
  "Condition":{"StringEquals":{"kms:EncryptionContext:purpose":"kiff/agents taf key v1"},
   "ForAllValues:StringEquals":{"kms:EncryptionContextKeys":["purpose","tenant","ref"]},
   "Null":{"kms:EncryptionContext:tenant":"false","kms:EncryptionContext:ref":"false"}}},
 {"Effect":"Allow","Action":["kms:Encrypt","kms:Decrypt"],"Resource":"$KEYS_KEY",
  "Condition":{"StringEquals":{"kms:EncryptionContext:purpose":"kiff/agents sealing key v1"},
   "ForAllValues:StringEquals":{"kms:EncryptionContextKeys":["purpose","tenant"]},
   "Null":{"kms:EncryptionContext:tenant":"false"}}},
 {"Effect":"Allow","Action":["kms:Encrypt","kms:Decrypt"],"Resource":"$KEYS_KEY",
  "Condition":{"StringEquals":{"kms:EncryptionContext:purpose":"kiff/agents alert secret v1"},
   "ForAllValues:StringEquals":{"kms:EncryptionContextKeys":["purpose","tenant"]},
   "Null":{"kms:EncryptionContext:tenant":"false"}}},
 {"Effect":"Allow","Action":"secretsmanager:DeleteSecret","Resource":["$ARN_SECRET:${DRAFTS_PREFIX}*","$ARN_SECRET:${SEALING_PREFIX}*","$ARN_SECRET:${SECRETS_PREFIX}*"]},
 {"Effect":"Allow","Action":"secretsmanager:RestoreSecret","Resource":"$ARN_SECRET:${SECRETS_PREFIX}*"},
 {"Effect":"Allow","Action":"secretsmanager:ListSecrets","Resource":"*"},
 {"Effect":"Allow","Action":"lambda:InvokeFunction","Resource":"$ARN_FN"},
 {"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject"],"Resource":"arn:aws:s3:::$ATTACHMENTS/*"},
 {"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::$ATTACHMENTS"},
 {"Effect":"Allow","Action":["scheduler:CreateSchedule","scheduler:UpdateSchedule","scheduler:DeleteSchedule","scheduler:GetSchedule"],
  "Resource":"arn:aws:scheduler:$REGION:$ACCOUNT:schedule/$GROUP/*"},
 {"Effect":"Allow","Action":"iam:PassRole","Resource":"arn:aws:iam::$ACCOUNT:role/$SCHED_ROLE",
  "Condition":{"StringEquals":{"iam:PassedToService":"scheduler.amazonaws.com"}}}
]}
EOF
)"

# The alerts function sits behind an open URL: only the run items an answer
# touches (docs/issues/13-server.md), and only the KIFF accounts' secrets. It
# may not invoke anything.
aws iam put-role-policy --role-name "$ALERTS_ROLE" --policy-name agents-kiffalerts --policy-document "$(cat <<EOF
{"Version":"2012-10-17","Statement":[
 $LOGS,
 {"Effect":"Allow","Action":["dynamodb:GetItem","dynamodb:Query","dynamodb:PutItem","dynamodb:UpdateItem","dynamodb:DeleteItem","dynamodb:ConditionCheckItem"],
  "Resource":"$ARN_TABLE","Condition":{"ForAllValues:StringLike":{"dynamodb:LeadingKeys":["R|*","H|*","L|*","O|*","W","WP","WK"]}}},
 {"Effect":"Allow","Action":"dynamodb:GetItem",
  "Resource":"$ARN_TABLE","Condition":{"ForAllValues:StringLike":{"dynamodb:LeadingKeys":["A2|*"]}}},
 {"Effect":"Allow","Action":"kms:Decrypt","Resource":"$KEYS_KEY",
  "Condition":{"StringEquals":{"kms:EncryptionContext:purpose":"kiff/agents alert secret v1"},
   "ForAllValues:StringEquals":{"kms:EncryptionContextKeys":["purpose","tenant"]},
   "Null":{"kms:EncryptionContext:tenant":"false"}}},
 {"Effect":"Allow","Action":"secretsmanager:GetSecretValue","Resource":"$ARN_SECRET:${ACCOUNTS_PREFIX}*"}
]}
EOF
)"

# EventBridge Scheduler invokes only the API function.
aws iam put-role-policy --role-name "$SCHED_ROLE" --policy-name agents-scheduler --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"lambda:InvokeFunction","Resource":"'"$ARN_FN"'"}]}'

# --- Code ------------------------------------------------------------------

BUILD=$(mktemp -d)
trap 'rm -rf "$BUILD"' EXIT
for cmd in lambda kiffalerts; do
  mkdir -p "$BUILD/$cmd"
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -tags lambda.norpc -ldflags=-s -o "$BUILD/$cmd/bootstrap" "./cmd/$cmd"
  (cd "$BUILD/$cmd" && zip -q -X ../$cmd.zip bootstrap)
done
say "built cmd/lambda and cmd/kiffalerts at $(git rev-parse --short HEAD)"

# A role made a moment ago can't be assumed by Lambda yet.
sleep_for_new_role() { for _ in 1 2 3 4 5 6; do "$@" && return 0; sleep 10; done; "$@"; }

ENV_FN=$(cat <<EOF
{"Variables":{"AGENTS_TABLE":"$TABLE","AGENTS_CALLERS":"arn:aws:sts::$ACCOUNT:assumed-role/$CALLER_ROLE/",
 "SCHEDULE_GROUP":"$GROUP","SCHEDULE_TARGET":"$ARN_FN","SCHEDULE_ROLE":"arn:aws:iam::$ACCOUNT:role/$SCHED_ROLE",
 "AGENTS_SECRETS_PREFIX":"$SECRETS_PREFIX","AGENTS_MODEL_KEY_SECRET":"$MODEL_SECRET",
 "AGENTS_PLANQUES":"$PLANQUES","AGENTS_NOTIFY_URLS":"$NOTIFY_URLS","AGENTS_DRAFTS_PREFIX":"$DRAFTS_PREFIX","AGENTS_DRAFTS_KMS_KEY":"$DRAFTS_KEY","AGENTS_KEYS_KMS_KEY":"$KEYS_KEY","AGENTS_KEY_WRITERS":"arn:aws:sts::$ACCOUNT:assumed-role/$CALLER_ROLE/","AGENTS_SEALING_PREFIX":"$SEALING_PREFIX","AGENTS_SEALING_KMS_KEY":"$KEYS_KEY","AGENTS_ALERTS_KMS_KEY":"$KEYS_KEY","KIFF_ACCOUNTS_PREFIX":"$ACCOUNTS_PREFIX",
 "AGENTS_RUN_GRANTS":"$RUN_GRANTS","AGENTS_TOTALS":"$TOTALS","AGENTS_ATTACHMENTS_BUCKET":"$ATTACHMENTS"$BEDROCK_ENV}}
EOF
)
# planque's hand-over keys go into the function's JSON as they are: public halves, base64url and commas only.
if [[ -n ${PLANQUE_HAND_KEYS:-} && ! $PLANQUE_HAND_KEYS =~ ^[A-Za-z0-9_-]+(,[A-Za-z0-9_-]+)?$ ]]; then
	echo "PLANQUE_HAND_KEYS: one or two SPKI keys, base64url, comma-separated" >&2
	exit 1
fi
# The hold switch is set on both functions and read back on each, so a rerun
# keeps the alerts function's as it has it too (given, it's set; empty removes it).
if [ -n "${AGENTS_KIFF_HOLD+set}" ]; then
  ALERTS_HOLD=$AGENTS_KIFF_HOLD
else
  ALERTS_HOLD=$(kept "$ALERTS_FN" AGENTS_KIFF_HOLD)
fi
case "$ALERTS_HOLD" in *[!A-Za-z0-9.]*) echo "AGENTS_KIFF_HOLD is letters, digits and a dot, not \"$ALERTS_HOLD\"" >&2; exit 1 ;; esac
ALERTS_KEPT=""
[ -n "$ALERTS_HOLD" ] && ALERTS_KEPT=',"AGENTS_KIFF_HOLD":"'"$ALERTS_HOLD"'"'
ENV_ALERTS='{"Variables":{"AGENTS_TABLE":"'"$TABLE"'","KIFF_ACCOUNTS_PREFIX":"'"$ACCOUNTS_PREFIX"'","AGENTS_SECRETS_PREFIX":"'"$SECRETS_PREFIX"'","AGENTS_ALERTS_KMS_KEY":"'"$KEYS_KEY"'","PLANQUE_HAND_KEYS":"'"${PLANQUE_HAND_KEYS:-}"'"'"$ALERTS_KEPT"'}}'

function_up() { # name, role, zip, timeout, memory, environment
  if ! aws lambda get-function --function-name "$1" >/dev/null 2>&1; then
    sleep_for_new_role aws lambda create-function --function-name "$1" --runtime provided.al2023 --architectures arm64 \
      --handler bootstrap --role "arn:aws:iam::$ACCOUNT:role/$2" --zip-file "fileb://$3" \
      --timeout "$4" --memory-size "$5" --environment "$6" >/dev/null
    say "created function $1"
  else
    aws lambda update-function-configuration --function-name "$1" --role "arn:aws:iam::$ACCOUNT:role/$2" \
      --timeout "$4" --memory-size "$5" --environment "$6" >/dev/null
    aws lambda wait function-updated-v2 --function-name "$1"
    label_commit "$STACK" "$1" changing
    aws lambda update-function-code --function-name "$1" --zip-file "fileb://$3" >/dev/null
  fi
  aws lambda wait function-updated-v2 --function-name "$1"
  label_commit "$STACK" "$1" "$(commit_here)"
  aws logs create-log-group --log-group-name "/aws/lambda/$1" 2>/dev/null || true
  aws logs put-retention-policy --log-group-name "/aws/lambda/$1" --retention-in-days 30
}

# Runs must fit Lambda's 15 minutes; the lease ends a minute after that.
function_up "$FN" "$ROLE" "$BUILD/lambda.zip" 900 512 "$ENV_FN"
function_up "$ALERTS_FN" "$ALERTS_ROLE" "$BUILD/kiffalerts.zip" 15 128 "$ENV_ALERTS"

# Which settings aren't as infra/settings.tsv has them. It changes nothing, and the run goes on whatever it says.
bash "$(dirname "$0")/settings.sh"

# The runner claims each run once, and the sweep ends what a crash leaves.
aws lambda put-function-event-invoke-config --function-name "$FN" --maximum-retry-attempts 0 >/dev/null
# Anyone can post to the alerts URL: each post costs an invocation and a secret read.
aws lambda put-function-concurrency --function-name "$ALERTS_FN" --reserved-concurrent-executions 5 >/dev/null

url_up() { # function, auth type, invoke mode
  if ! aws lambda get-function-url-config --function-name "$1" >/dev/null 2>&1; then
    aws lambda create-function-url-config --function-name "$1" --auth-type "$2" --invoke-mode "$3" >/dev/null
    say "created the URL of $1"
  else
    aws lambda update-function-url-config --function-name "$1" --auth-type "$2" --invoke-mode "$3" >/dev/null
  fi
}
url_up "$FN" AWS_IAM RESPONSE_STREAM
url_up "$ALERTS_FN" NONE BUFFERED

# The alerts URL is public: KIFF's signature is its check. Nobody may invoke
# the API function except through IAM: no resource policy grants it.
# Both are needed: invoking through the URL, and invoking only when it comes
# through the URL, so nobody can invoke the function directly.
POLICY=$(aws lambda get-policy --function-name "$ALERTS_FN" --query Policy 2>/dev/null || true)
case "$POLICY" in *'"Sid":"public-url"'*) ;; *)
  aws lambda add-permission --function-name "$ALERTS_FN" --statement-id public-url \
    --action lambda:InvokeFunctionUrl --principal '*' --function-url-auth-type NONE >/dev/null ;;
esac
case "$POLICY" in *'"Sid":"public-url-invoke"'*) ;; *)
  aws lambda add-permission --function-name "$ALERTS_FN" --statement-id public-url-invoke \
    --action lambda:InvokeFunction --principal '*' --invoked-via-function-url >/dev/null ;;
esac

# --- Schedules -------------------------------------------------------------

aws scheduler get-schedule-group --name "$GROUP" >/dev/null 2>&1 || {
  aws scheduler create-schedule-group --name "$GROUP" >/dev/null
  say "created schedule group $GROUP"
}
SWEEP_TARGET='{"Arn":"'"$ARN_FN"'","RoleArn":"arn:aws:iam::'"$ACCOUNT"':role/'"$SCHED_ROLE"'","Input":"{\"sweep\":{}}","RetryPolicy":{"MaximumRetryAttempts":0}}'
if aws scheduler get-schedule --group-name "$GROUP" --name "$SWEEP" >/dev/null 2>&1; then
  aws scheduler update-schedule --group-name "$GROUP" --name "$SWEEP" --schedule-expression "rate(1 minute)" \
    --flexible-time-window Mode=OFF --target "$SWEEP_TARGET" --state ENABLED >/dev/null
else
  sleep_for_new_role aws scheduler create-schedule --group-name "$GROUP" --name "$SWEEP" --schedule-expression "rate(1 minute)" \
    --flexible-time-window Mode=OFF --target "$SWEEP_TARGET" --state ENABLED >/dev/null
  say "created the sweep, every minute"
fi

# --- The deploy role, for this repository's main only ------------------------

# GitHub's immutable subject (owner and repository by id), so a renamed or
# recreated repository can't take the role over. The OIDC provider is the
# account's one for token.actions.githubusercontent.com.
DEPLOY_ROLE=agents$S-github-deploy
SUB=$(gh api repos/kiff/agents/actions/oidc/customization/sub --jq .sub_claim_prefix)
OIDC="arn:aws:iam::$ACCOUNT:oidc-provider/token.actions.githubusercontent.com"
# Each role's subject, computed first so an unknown one stops the run here.
DEPLOY_SUB="$SUB:$(github_subject "$STACK" deploy)" || exit 1
if [ "$STACK" = test ]; then EVAL_SUB="$SUB:$(github_subject "$STACK" eval)" || exit 1; fi
role "$DEPLOY_ROLE" "$(cat <<EOF
{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"$OIDC"},"Action":"sts:AssumeRoleWithWebIdentity",
 "Condition":{"StringEquals":{"token.actions.githubusercontent.com:aud":"sts.amazonaws.com","token.actions.githubusercontent.com:sub":"$DEPLOY_SUB"}}}]}
EOF
)"
# On the test stack it also labels them with the commit it put there, which is what a try reads.
DEPLOY_MAY='"lambda:UpdateFunctionCode","lambda:GetFunction","lambda:GetFunctionConfiguration"'
if [ "$STACK" = test ]; then DEPLOY_MAY="$DEPLOY_MAY,\"lambda:TagResource\""; fi
aws iam put-role-policy --role-name "$DEPLOY_ROLE" --policy-name deploy-agents --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":['"$DEPLOY_MAY"'],
    "Resource":["'"$ARN_FN"'","arn:aws:lambda:'"$REGION:$ACCOUNT"':function:'"$ALERTS_FN"'"]}]}'
# The workflow reads the role from a secret, never from code.
SECRET="AWS_DEPLOY_ROLE --repo kiff/agents"
if [ "$STACK" = test ]; then SECRET="TEST_AWS_DEPLOY_ROLE --repo kiff/agents --env test"; fi
echo "deploy role: set it as the workflow's secret: aws iam get-role --role-name $DEPLOY_ROLE --query Role.Arn --output text | gh secret set $SECRET" >&2

# --- The reports of sentences tried by hand, private (#78), test stack only --

# e2e-say's log is public, so its full report (each run's checks and why, with
# the run's ids) goes to this bucket instead: private, encrypted, kept 90 days.
# Its role may only write reports, from the protected test environment.
if [ "$STACK" = test ]; then
EVAL_ROLE=agents$S-github-eval
if ! aws s3api head-bucket --bucket "$REPORTS" >/dev/null 2>&1; then
  aws s3api create-bucket --bucket "$REPORTS" --create-bucket-configuration LocationConstraint="$REGION" >/dev/null
  say "created bucket $REPORTS"
fi
private_bucket "$REPORTS"
aws s3api put-bucket-ownership-controls --bucket "$REPORTS" --ownership-controls 'Rules=[{ObjectOwnership=BucketOwnerEnforced}]'
aws s3api put-bucket-encryption --bucket "$REPORTS" --server-side-encryption-configuration \
  '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
aws s3api put-bucket-lifecycle-configuration --bucket "$REPORTS" --lifecycle-configuration \
  '{"Rules":[{"ID":"reports-90-days","Status":"Enabled","Filter":{"Prefix":""},"Expiration":{"Days":90}}]}'
role "$EVAL_ROLE" "$(cat <<EOF
{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"$OIDC"},"Action":"sts:AssumeRoleWithWebIdentity",
 "Condition":{"StringEquals":{"token.actions.githubusercontent.com:aud":"sts.amazonaws.com","token.actions.githubusercontent.com:sub":"$EVAL_SUB"}}}]}
EOF
)"
# It reads which commit its agents function runs from that function's commit
# tag, so it may also list that one function's tags, and nothing else of it
# (not its settings or code).
aws iam put-role-policy --role-name "$EVAL_ROLE" --policy-name eval-reports --policy-document \
  '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::'"$REPORTS"'/reports/*"},{"Effect":"Allow","Action":"lambda:ListTags","Resource":"'"$ARN_FN"'"}]}'
# It may also send a plan's mails once before its tries (e2e-say's seed), by
# SES: from our test writer's identity alone, as that one address, and to the
# kept mailbox alone. All three are read here at the apply and never written in
# the repository; without all three the statement is taken away, and a seed
# with mails is refused by SES. A writer whose identity is in another account
# takes a sending policy for this role there too, by that account's owner.
SEED_IDENTITY=${AGENTS_EVAL_SEED_IDENTITY:-}
SEED_FROM=${AGENTS_EVAL_SEED_FROM:-}
SEED_TO=${AGENTS_EVAL_SEED_TO:-}
plain_address() { [[ "$1" =~ ^[A-Za-z0-9._+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]]; }
if [ -n "$SEED_IDENTITY$SEED_FROM$SEED_TO" ]; then
  [[ "$SEED_IDENTITY" =~ ^arn:aws:ses:[a-z0-9-]+:[0-9]{12}:identity/[A-Za-z0-9._@+-]+$ ]] || { echo "AGENTS_EVAL_SEED_IDENTITY: the writer's SES identity, by its ARN" >&2; exit 1; }
  plain_address "$SEED_FROM" && plain_address "$SEED_TO" || { echo "AGENTS_EVAL_SEED_FROM and AGENTS_EVAL_SEED_TO: one plain address each" >&2; exit 1; }
  aws iam put-role-policy --role-name "$EVAL_ROLE" --policy-name eval-seed-mail --policy-document \
    '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ses:SendEmail","Resource":"'"$SEED_IDENTITY"'","Condition":{"StringEquals":{"ses:FromAddress":"'"$SEED_FROM"'"},"ForAllValues:StringEquals":{"ses:Recipients":["'"$SEED_TO"'"]},"Null":{"ses:Recipients":"false"}}}]}'
  say "eval role: may send the seed's mails from the writer to the kept mailbox alone"
  seed_account=$(cut -d: -f5 <<<"$SEED_IDENTITY")
  [ "$seed_account" = "$ACCOUNT" ] || say "eval role: the writer's identity is another account's: its owner allows $EVAL_ROLE to send from it there (an SES sending policy on that identity), or SES refuses"
else
  aws iam delete-role-policy --role-name "$EVAL_ROLE" --policy-name eval-seed-mail 2>/dev/null || true
  say "eval role: sends no mail (no AGENTS_EVAL_SEED_IDENTITY, AGENTS_EVAL_SEED_FROM and AGENTS_EVAL_SEED_TO)"
fi
echo "eval role: set it as the secret TEST_AWS_EVAL_ROLE: aws iam get-role --role-name $EVAL_ROLE --query Role.Arn --output text | gh secret set TEST_AWS_EVAL_ROLE --repo kiff/agents" >&2
fi

# --- It checks itself ------------------------------------------------------
# A setting that's empty or wrong fails here, not on a person's device:
# tafs cloud's runs-ended URL among the notify URLs (else every run Coach hands
# a taf is refused), the attachments bucket, and run grants. Expected values can
# be changed with AGENTS_EXPECT_NOTIFY_URL and AGENTS_EXPECT_RUN_GRANTS.
expect_notify=${AGENTS_EXPECT_NOTIFY_URL:-https://cloud.tafs.kiff.dev/v1/runs/ended}
expect_grants=${AGENTS_EXPECT_RUN_GRANTS-require}
setting() { aws lambda get-function-configuration --function-name "$FN" --query "Environment.Variables.$1"; }
failed=0
if [ "$STACK" != production ] && [ -z "$NOTIFY_URLS" ] && [ -z "${AGENTS_EXPECT_NOTIFY_URL:-}" ]; then
  say "check: no notify URL on the $STACK stack yet (its tafs cloud comes after); runs are refused until one is set"
else
  case ",$(setting AGENTS_NOTIFY_URLS)," in
    *",$expect_notify,"*) ;;
    *) echo "check: AGENTS_NOTIFY_URLS doesn't include $expect_notify" >&2; failed=1 ;;
  esac
fi
[ "$(setting AGENTS_ATTACHMENTS_BUCKET)" = "$ATTACHMENTS" ] || { echo "check: AGENTS_ATTACHMENTS_BUCKET isn't $ATTACHMENTS" >&2; failed=1; }
if [ -n "$expect_grants" ] && [ "$(setting AGENTS_RUN_GRANTS)" != "$expect_grants" ]; then
  echo "check: AGENTS_RUN_GRANTS isn't $expect_grants" >&2; failed=1
fi
[ "$failed" = 0 ] || { echo "check: the function's settings are wrong; see above" >&2; exit 1; }
say "checked: notify URL, attachments bucket and run grants are as expected"

# The Bedrock backup (model/bedrock, cmd/lambda's sourceConfig): permission for
# the API function to call Claude through the EU inference profiles, and
# nothing broader. No other role gets it from here.
# Off unless AGENTS_BEDROCK=on, so running this script turns nothing on by
# itself; the function's own settings
# (AGENTS_MODEL_SOURCE, AGENTS_BEDROCK_FALLBACK, AGENTS_BEDROCK_DAILY_USD)
# decide whether any turn goes there.
# The document is infra/bedrock-policy.sh's.
if [ "${AGENTS_BEDROCK:-}" = "on" ]; then
  bedrock_policy=$(bedrock_policy "$REGION" "$ACCOUNT")
  aws iam put-role-policy --role-name "$ROLE" --policy-name bedrock-backup --policy-document "$bedrock_policy"
  say "Bedrock backup: $ROLE may call the eu. Claude profiles"
fi

echo "api:    $(aws lambda get-function-url-config --function-name "$FN" --query FunctionUrl)"
echo "alerts: $(aws lambda get-function-url-config --function-name "$ALERTS_FN" --query FunctionUrl)kiff/alerts"
