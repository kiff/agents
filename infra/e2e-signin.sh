#!/bin/sh
# Signs the e2e test in to KIFF on its own account, on a new phone key, makes
# its setup agent, and puts what the test needs in this repository's secrets.
# Two steps, in this order, because the test's account is a proof test
# account: KIFF takes only keys on its test keys there (any other is refused,
# 409 test_tenant_key), and a session holding a test key lives 14 days.
#
#	infra/e2e-signin.sh key                     1. make the key, print its fingerprints
#	E2E_TENANT=<id> infra/e2e-signin.sh signin  2. once it's on KIFF's test keys: sign in
#	infra/e2e-signin.sh setup-key               only if 2 kept the session but couldn't claim Setup's key
#
# 1. `key` makes a new phone key and a new approval key, each in a 0600 file
#    under E2E_KEYS (default ~/.kiff-e2e), and prints their fingerprints. They're added to
#    KIFF_PROOF_TEST_KEYS (the production environment's secret, on the
#    owner's yes), beside the old key's until the new session is set, and
#    KIFF deployed with them. A key file already there is kept, never
#    overwritten: its fingerprint may be on the list already.
# 2. `signin`, after that deploy, signs in with that key. It prints a link:
#    open it signed in to the test's account (E2E_TENANT), and approve within
#    10 minutes. A sign-in approved on any other account writes nothing and
#    changes no secret.
# 3. Then, in this order, never during an Eval or E2E:
#    a. delete the old phone's device from the test's account (an admin, in
#       KIFF), which ends its session;
#    b. only then take the old key's fingerprint off KIFF_PROOF_TEST_KEYS, at
#       a later KIFF change. Taken off while the old device is still on the
#       account, it turns KIFF's use check against every test key there (this
#       phone's, the people's, the proofs') at once.
#
# A new phone key isn't enrolled with planque: the test's first run would
# mint planque's connector key (POST /v1/keys) from the phone's session, which
# KIFF refuses to a test key (test_key_route). So after signing in, enrol the
# new phone once with a connector key a person mints, before the first run.
#
# E2E_SESSION_ALONE=1 with `signin` signs in and nothing else: no setup agent
# and no key for it. For an account whose Coach the app is to start (-say).
#
# E2E_TENANT is the test's own account's id: an account no person uses, with
# no alert target, so the test's holds and grants reach nobody.
#
# Run it in your own terminal, from a checkout of kiff/agents, signed in to
# gh with a right to set its secrets. The session's token, the setup agent's
# key and the phone key go from a 0600 file straight to `gh secret set` on
# its standard input, never on a command line or the screen, and the files
# are removed. The secrets:
#
#	E2E_KIFF_SESSION  E2E_SETUP_KEY  E2E_PHONE_KEY  E2E_APPROVAL_KEY
#
# or, with E2E_SECRETS_ENV=test (the test stack's account), the same four as
# TEST_E2E_KIFF_SESSION, TEST_E2E_SETUP_KEY, TEST_E2E_PHONE_KEY and
# TEST_E2E_APPROVAL_KEY in the test environment, which only a test-stack Eval
# reads.
#
# The session lasts 14 days (a test key's): sign in again before then, from
# step 1, so the key changes each time.
set -eu
cd "$(dirname "$0")/.."
step=${1:-}
case $step in key | signin | setup-key) ;; *) echo "first: key, then signin (see the top of this file)" >&2; exit 2 ;; esac
# The test stack's account (E2E_SECRETS_ENV=test): its secrets go to the test environment under their TEST_ names,
# which a test-stack Eval reads alone; production's, under their own names, are never touched. Nothing else is taken.
case "${E2E_SECRETS_ENV:-}" in
"") prefix="" where="--repo kiff/agents" ;;
test)
	prefix="TEST_" where="--repo kiff/agents --env test"
	# Its own key, never production's: a key file already in the default folder is production's phone.
	[ -n "${E2E_KEYS:-}" ] || { echo "a test-stack account keeps its keys apart: set E2E_KEYS to a folder of its own" >&2; exit 1; }
	;;
*) echo "E2E_SECRETS_ENV is test or unset; no secret changed" >&2; exit 1 ;;
esac
keys=${E2E_KEYS:-$HOME/.kiff-e2e}
umask 077
mkdir -p "$keys"

if [ "$step" = setup-key ]; then
	[ -f "$keys/session" ] && [ -f "$keys/phone.key" ] || { echo "no kept session here: sign in first" >&2; exit 1; }
	f=$(mktemp)
	trap 'rm -f "$f"' EXIT INT TERM
	E2E_KIFF_SESSION=$(cat "$keys/session") E2E_PHONE_KEY=$(cat "$keys/phone.key") go run ./cmd/e2e -setup-key "$f"
	[ -s "$f" ] || { echo "no Setup key claimed; nothing changed" >&2; exit 1; }
	# shellcheck disable=SC2086
	tr -d '\n' <"$f" | gh secret set "${prefix}E2E_SETUP_KEY" $where
	rm -f "$f" "$keys/session" "$keys/phone.key"
	echo "${prefix}E2E_SETUP_KEY is set${E2E_SECRETS_ENV:+ in the $E2E_SECRETS_ENV environment}."
	exit 0
fi

if [ "$step" = key ]; then
	# Each key made only where none is: one already there may be on KIFF's test keys.
	if [ -e "$keys/phone.key" ]; then
		echo "a phone key is already made ($keys/phone.key), kept; remove it to make another"
	else
		go run ./cmd/e2e -phone-key "$keys/phone.key"
	fi
	# The approval key goes in the sign-in: a new device's session is held to the approval key it signs in with, or
	# is view-only, and a view-only session is never handed Setup's claim (KIFF seals it to tafs cloud instead).
	if [ -e "$keys/approval.key" ]; then
		echo "an approval key is already made ($keys/approval.key), kept; remove it to make another"
	else
		go run ./cmd/e2e -approval-key "$keys/approval.key"
	fi
	echo "Next: add these fingerprints to KIFF_PROOF_TEST_KEYS (production environment), on the owner's yes, and deploy KIFF."
	echo "Then: E2E_TENANT=<id> infra/e2e-signin.sh signin"
	exit 0
fi

account=${E2E_TENANT:?set it to the test account id}
[ -f "$keys/phone.key" ] || { echo "no key made yet; run: infra/e2e-signin.sh key" >&2; exit 1; }
# Without an approval key the new session is view-only and can't claim Setup's key: refused here, before the owner
# approves anything.
[ -f "$keys/approval.key" ] || { echo "no approval key made yet; run: infra/e2e-signin.sh key (a session without one is view-only)" >&2; exit 1; }
f=$(mktemp)
trap 'rm -f "$f"' EXIT INT TERM
echo "(if KIFF answers test_tenant_key in the browser, the key isn't on its test keys yet: add it and deploy first)"
# The approval key reaches the sign-in in its environment, never on its command line.
rc=0
E2E_APPROVAL_KEY=$(cat "$keys/approval.key") go run ./cmd/e2e -signin "$f" -key "$keys/phone.key" -account "$account" ${E2E_SESSION_ALONE:+-session-alone} || rc=$?
[ "$(wc -l <"$f")" -eq 3 ] || { echo "the sign-in wrote nothing; no secret changed" >&2; exit 1; }
# shellcheck disable=SC2086 # $where is two or four words, never a value
sed -n 1p "$f" | tr -d '\n' | gh secret set "${prefix}E2E_KIFF_SESSION" $where
# shellcheck disable=SC2086
sed -n 3p "$f" | tr -d '\n' | gh secret set "${prefix}E2E_PHONE_KEY" $where
# The approval key the session is now held to, so the test signs with the one KIFF bound.
# shellcheck disable=SC2086
tr -d '\n' <"$keys/approval.key" | gh secret set "${prefix}E2E_APPROVAL_KEY" $where
if [ "$rc" -ne 0 ]; then
	# Signed in, but Setup's key wasn't claimed: the session is kept here (0600) beside the phone key, so setup-key can
	# claim it again with no one approving anything again.
	sed -n 1p "$f" | tr -d '\n' >"$keys/session"
	rm -f "$f" "$keys/approval.key"
	echo "signed in and the session is set, but Setup's key wasn't claimed (above); once that's fixed: infra/e2e-signin.sh setup-key" >&2
	exit 1
fi
# An empty second line is Setup's key kept as it is.
if [ -n "$(sed -n 2p "$f")" ]; then
	# shellcheck disable=SC2086
	sed -n 2p "$f" | tr -d '\n' | gh secret set "${prefix}E2E_SETUP_KEY" $where
fi
rm -f "$f" "$keys/phone.key" "$keys/approval.key"
echo "${prefix}E2E_KIFF_SESSION, ${prefix}E2E_SETUP_KEY, ${prefix}E2E_PHONE_KEY and ${prefix}E2E_APPROVAL_KEY are set${E2E_SECRETS_ENV:+ in the $E2E_SECRETS_ENV environment}."
echo "Next, in this order and never during an Eval: delete the old phone's device from the test's account, then (only then) take its fingerprint off KIFF_PROOF_TEST_KEYS."
