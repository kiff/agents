package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

func TestTheProofRunsOnlyOnTheTestAccountAsTheProofKey(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := keyFingerprint(&k.PublicKey)
	for _, c := range []struct {
		tenant, want, fp string
		ok               bool
	}{
		{"t1", "t1", "68dccba567dafea9", true},
		{"t1", "t1", "a98af0aa046b0fdb", true},
		{"t2", "t1", "68dccba567dafea9", false}, // another account
		{"t1", "t1", other, false},              // another key
		{"t1", "", "68dccba567dafea9", false},   // no PROOF_TENANT
	} {
		if err := proofPin(c.tenant, c.want, c.fp); (err == nil) != c.ok {
			t.Errorf("proofPin(%q, %q, %q) = %v", c.tenant, c.want, c.fp, err)
		}
	}
	if len(other) != 16 {
		t.Fatalf("a fingerprint is 16 hex characters: %q", other)
	}
}

func TestOurOwnCredentialRefusedIsNeverPutDownToTheApp(t *testing.T) {
	for msg, want := range map[string]bool{
		"planque refused the request: planque answered 401: unauthorized": true,
		"the phone's approval: key: 403: device_session_required":         true,
		"the phone's signed reject: <nil> 403: signature_invalid":         true,
		"500: internal": false,
		"planque answered 404: no such catalog entry":         false,
		"listed 4031 items":                                   false,
		"tafs cloud's check refused the Cards: rules_missing": false,
	} {
		if got := ours(errors.New(msg)); got != want {
			t.Errorf("ours(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestAWhyCarriesNoIdKeyOrAddress(t *testing.T) {
	got := scrubWhy("KIFF refused: owner@example.com, grt_BRQVabc1, at https://x.test/a, key sk_test_51Habcdefghijklmnopqrst")
	for _, s := range []string{"owner@", "grt_", "x.test", "51Habc"} {
		if strings.Contains(got, s) {
			t.Errorf("scrubbed why still says %q: %q", s, got)
		}
	}
}
