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
		noAnswer string
	}{
		`{"refused_by":"app","status":403,"code":"ErrorAccessDenied"}`:                {"403 ErrorAccessDenied", ""},
		`{"refused_by":"app","status":400,"code":"FAILED_PRECONDITION","whole":true}`: {"400 FAILED_PRECONDITION", ""},
		`{"refused_by":"app","status":404}`:                                           {"404", ""},
		`{"refused_by":"app","code":"channel_not_found"}`:                             {"channel_not_found", ""},
		`{"refused_by":"app","status":400,"code":"No event of Ana's on the 9th"}`:     {"400", ""},
		`{"refused_by":"app","status":7,"code":""}`:                                   {"", ""},
		`{"refused_by":"app","status":"403"}`:                                         {"", ""},
		`{"refused_by":"connection","code":"answer_withheld","sent":true}`:            {"", "answer_withheld"},
		`{"refused_by":"connection","code":"Waits, for Ana","sent":true}`:             {"", ""},
		`{"status":403,"code":"ErrorAccessDenied"}`:                                   {"", ""},
		``: {"", ""},
	} {
		if said, noAnswer := appSaid(json.RawMessage(in)); said != want.said || noAnswer != want.noAnswer {
			t.Errorf("%s: %q, no answer %q", in, said, noAnswer)
		}
	}
}
