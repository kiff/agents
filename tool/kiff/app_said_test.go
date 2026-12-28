package kiff

import (
	"encoding/json"
	"testing"
)

// How an app refused is read from the one form its connection writes, whichever way the call went out, and only a status
// and a code's shape of it: an app's sentence can quote what the call was about.
func TestAnAppsRefusalIsReadFromItsForm(t *testing.T) {
	for in, want := range map[string]struct {
		said     string
		withheld bool
	}{
		`{"refused_by":"app","status":403,"code":"ErrorAccessDenied"}`:                {"403 ErrorAccessDenied", false},
		`{"refused_by":"app","status":400,"code":"FAILED_PRECONDITION","whole":true}`: {"400 FAILED_PRECONDITION", false},
		`{"refused_by":"app","status":404}`:                                           {"404", false},
		`{"refused_by":"app","code":"channel_not_found"}`:                             {"channel_not_found", false},
		`{"refused_by":"app","status":400,"code":"No event of Ana's on the 9th"}`:     {"400", false},
		`{"refused_by":"app","status":7,"code":""}`:                                   {"", false},
		`{"refused_by":"app","status":"403"}`:                                         {"", false},
		`{"refused_by":"connection","code":"answer_withheld","sent":true}`:            {"", true},
		`{"refused_by":"connection","code":"waits_for_approval","sent":false}`:        {"", false},
		`{"status":403,"code":"ErrorAccessDenied"}`:                                   {"", false},
		``: {"", false},
	} {
		if said, withheld := appSaid(json.RawMessage(in)); said != want.said || withheld != want.withheld {
			t.Errorf("%s: %q, withheld %v", in, said, withheld)
		}
	}
}
