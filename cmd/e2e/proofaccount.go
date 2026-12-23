package main

// What the weekly proof and the sentences share: the one test account they may run on, whose refusal an error is, and
// what an error may say on a public log.

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// proofKeys are the phone keys a proof may run as, by fingerprint (the
// first 16 hex characters of the SHA-256 of the DER public key, as KIFF
// shows it): the weekly proof's key, and the test phone the sentences run as.
var proofKeys = []string{"68dccba567dafea9", "a98af0aa046b0fdb"}

// keyFingerprint is a public key's fingerprint, as KIFF shows it.
func keyFingerprint(pub *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])[:16], nil
}

// proofPin refuses a proof that isn't on the test account (want, from the
// kiff-test environment) as one of proofKeys. Neither is said in full: the
// log is public.
func proofPin(tenant, want, fingerprint string) error {
	switch {
	case want == "":
		return errors.New("PROOF_TENANT isn't set: a proof runs only on the test account")
	case tenant != want:
		return errors.New("the session isn't the test account's")
	case !slices.Contains(proofKeys, fingerprint):
		return errors.New("the phone key isn't the proof key")
	}
	return nil
}

// proofAccount is proofPin for the account PROOF_TENANT names.
func proofAccount(env func(string) string) func(tenant, fingerprint string) error {
	return func(tenant, fingerprint string) error { return proofPin(tenant, env("PROOF_TENANT"), fingerprint) }
}

// oursRefused is how KIFF, planque and tafs cloud refuse the runner's own
// identity: a 401 or a 403, or a code that names the caller's session, key,
// device or signature. Its session ending or its key unpaired is ours to
// mend, never the app's failure.
var oursRefused = regexp.MustCompile(`(?:^|[^0-9])(?:401|403)(?:[^0-9]|$)|\b(?:unauthenticated|unauthorized|forbidden|test_key_tenant|signature_(?:required|invalid|missing|unchecked)|device_session_required|passkey_not_this_session|view_only|critical_key_required)\b`)

// ours reports whether err is the runner's identity refused. Such a step
// ends the run as an error: shown and alerted on, never counted against the
// app, so a credential of ours never turns an app red.
func ours(err error) bool { return err != nil && oursRefused.MatchString(err.Error()) }

var (
	// emailLike and keyLike are what a why must never carry: KIFF refuses a
	// summary with a credential in it, and the summary is shown on a console.
	emailLike = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	keyLike   = regexp.MustCompile(`\b[A-Za-z0-9_\-]*[0-9][A-Za-z0-9_\-]*[A-Za-z][A-Za-z0-9_\-]{14,}\b|\b[A-Za-z0-9_\-]*[A-Za-z][A-Za-z0-9_\-]*[0-9][A-Za-z0-9_\-]{14,}\b`)
	idLike    = regexp.MustCompile(`\b(?:grt|agt|tc|exc|drf|card)_[A-Za-z0-9]+\b`)
	urlLike   = regexp.MustCompile(`https?://\S+`)
)

// scrubWhy keeps a why to one line of at most 200 characters, with ids,
// keys, addresses and links taken out.
func scrubWhy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for _, re := range []*regexp.Regexp{urlLike, emailLike, idLike, keyLike} {
		s = re.ReplaceAllString(s, "<…>")
	}
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
