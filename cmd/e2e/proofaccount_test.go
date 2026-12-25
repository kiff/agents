package main

import (
	"errors"
	"strings"
	"testing"
)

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
