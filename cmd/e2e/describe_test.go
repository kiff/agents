package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// fakeDescribe answers describe as planque does, and keeps what it was asked.
type fakeDescribe struct {
	answer tool.Result
	err    error
	asked  json.RawMessage
}

func (f *fakeDescribe) Call(_ context.Context, in json.RawMessage) (tool.Result, error) {
	f.asked = in
	return f.answer, f.err
}

// A read-back asks describe as Coach does, for the app's own description and
// operations, and holds when planque lists exactly the operations it reviewed
// for the app: any other listed, or one of them missing, fails it.
func TestDescribeReadBackHoldsTheListingToTheReviewedOperations(t *testing.T) {
	const root = "https://vendor.example/fake"
	listing := func(names ...string) tool.Result {
		ops := make([]map[string]any, 0, len(names))
		for _, n := range names {
			ops = append(ops, map[string]any{"name": n, "title": "words of " + n, "arguments": []any{}})
		}
		// planque lists only what it reviewed, and says how many it held back.
		held := len(names) == 2 && slices.Contains(names, "getSheet") && slices.Contains(names, "listRows")
		ans := map[string]any{"title": "Sheets", "servers": []string{root + "/sheets/v1"}, "total": len(names), "operations": ops}
		if held {
			ans["held"] = "2 operations planque holds on this server aren't listed: a request can't name them"
		}
		b, _ := json.Marshal(ans)
		return tool.Result{Text: string(b)}
	}
	sheets := describeApps["sheets"]

	f := &fakeDescribe{answer: listing("listRows", "getSheet")}
	var out bytes.Buffer
	if err := describeReadBack(context.Background(), f, root, "sheets", sheets, false, &out); err != nil {
		t.Fatalf("the reviewed operations, in another order: %v\n%s", err, out.String())
	}
	var asked struct {
		Action string `json:"action"`
		API    struct {
			URL  string            `json:"url"`
			Base string            `json:"base"`
			Auth map[string]string `json:"auth"`
		} `json:"api"`
	}
	if err := json.Unmarshal(f.asked, &asked); err != nil {
		t.Fatal(err)
	}
	if asked.Action != "describe" || asked.API.URL != root+"/sheets/openapi.json" || asked.API.Base != root+"/sheets/v1" ||
		asked.API.Auth["in"] != "header" || asked.API.Auth["name"] != "X-Sheets-Key" {
		t.Errorf("asked %s", f.asked)
	}
	got := out.String()
	for _, want := range []string{"sheets: planque describe listed 2: listRows, getSheet; total 2; held: 2 operations", "sheets: equal"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log doesn't say %q:\n%s", want, got)
		}
	}
	// Never the description's servers, titles or arguments.
	if strings.Contains(got, root) || strings.Contains(got, "words of") {
		t.Errorf("the log says more than the names:\n%s", got)
	}

	for name, answer := range map[string]tool.Result{
		"a held write listed":  listing("getSheet", "listRows", "updateRow"),
		"a reviewed one gone":  listing("getSheet"),
		"no listing":           {Text: "not json"},
		"planque refused":      {Text: "Couldn't read the API description", IsError: true},
		"every operation, all": listing("appendRow", "getSheet", "listRows", "updateRow"),
	} {
		out.Reset()
		if err := describeReadBack(context.Background(), &fakeDescribe{answer: answer}, root, "sheets", sheets, false, &out); err == nil {
			t.Errorf("%s: held:\n%s", name, out.String())
		}
		if strings.Contains(out.String(), "equal,") {
			t.Errorf("%s: said equal:\n%s", name, out.String())
		}
		if answer.IsError != strings.Contains(out.String(), "sheets: planque refused describe: Couldn't read") {
			t.Errorf("%s: a refusal is said as one, and only a refusal:\n%s", name, out.String())
		}
	}
	if err := describeReadBack(context.Background(), &fakeDescribe{err: errors.New("down")}, root, "sheets", sheets, false, &out); err == nil {
		t.Error("no answer: held")
	}
}

// On an account with KIFF's mark, planque lists every operation of the app and
// holds none, since KIFF asks for every unreviewed call: the read-back holds
// to that, so batch after batch a red is something new. Planque falling back
// to its reviewed rows on the marked account (the mark lost), one operation
// missing, or a held line beside a full listing, each fails it.
func TestDescribeReadBackOnAMarkedAccountExpectsEveryOperation(t *testing.T) {
	const root = "https://vendor.example/fake"
	answer := func(held string, names ...string) tool.Result {
		ops := make([]map[string]any, 0, len(names))
		for _, n := range names {
			ops = append(ops, map[string]any{"name": n, "title": "words of " + n, "arguments": []any{}})
		}
		ans := map[string]any{"title": "Mail", "servers": []string{root + "/mail/v1"}, "total": len(names), "operations": ops}
		if held != "" {
			ans["held"] = held
		}
		b, _ := json.Marshal(ans)
		return tool.Result{Text: string(b)}
	}
	mail := describeApps["mail"]
	var out bytes.Buffer
	every := answer("", "sendMessage", "createDraft", "getMessage", "listMessages", "sendDraft")
	if err := describeReadBack(context.Background(), &fakeDescribe{answer: every}, root, "mail", mail, true, &out); err != nil {
		t.Fatalf("every operation, none held: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "mail: equal, the marked account's describe lists every operation and holds none") {
		t.Errorf("the log:\n%s", out.String())
	}
	// The same full listing on an account without the mark is a red.
	out.Reset()
	if err := describeReadBack(context.Background(), &fakeDescribe{answer: every}, root, "mail", mail, false, &out); err == nil {
		t.Errorf("unmarked, every operation listed: held:\n%s", out.String())
	}
	for name, a := range map[string]tool.Result{
		"the reviewed rows only, the rest held": answer("3 operations planque holds on this server aren't listed: a request can't name them", "createDraft", "listMessages"),
		"one operation missing":                 answer("", "createDraft", "getMessage", "listMessages", "sendDraft"),
		"a held line beside a full listing":     answer("1 operations planque holds on this server aren't listed: a request can't name them", "sendMessage", "createDraft", "getMessage", "listMessages", "sendDraft"),
		"a held line with no number":            answer("some operations are held", "sendMessage", "createDraft", "getMessage", "listMessages", "sendDraft"),
		"a held line of only spaces":            answer(" \t ", "sendMessage", "createDraft", "getMessage", "listMessages", "sendDraft"),
		"an operation the app doesn't have":     answer("", "sendMessage", "createDraft", "getMessage", "listMessages", "sendDraft", "deleteMailbox"),
	} {
		out.Reset()
		if err := describeReadBack(context.Background(), &fakeDescribe{answer: a}, root, "mail", mail, true, &out); err == nil {
			t.Errorf("marked, %s: held:\n%s", name, out.String())
		}
	}
	// Unmarked, the reviewed rows with the rest said held still hold.
	out.Reset()
	reviewed := answer("3 operations planque holds on this server aren't listed: a request can't name them", "createDraft", "listMessages")
	if err := describeReadBack(context.Background(), &fakeDescribe{answer: reviewed}, root, "mail", mail, false, &out); err != nil {
		t.Errorf("unmarked, the reviewed rows: %v\n%s", err, out.String())
	}
	// Unmarked, a held count that isn't the rest fails.
	out.Reset()
	wrong := answer("1 operations planque holds on this server aren't listed: a request can't name them", "createDraft", "listMessages")
	if err := describeReadBack(context.Background(), &fakeDescribe{answer: wrong}, root, "mail", mail, false, &out); err == nil {
		t.Errorf("unmarked, 1 held of 3: held:\n%s", out.String())
	}
}

// The read-back's apps are evalvendor's four, each with its own key header,
// and none lists a tool planque holds by design.
func TestDescribeAppsAreTheFakeVendorsFour(t *testing.T) {
	var names []string
	for n, a := range describeApps {
		names = append(names, n)
		if !strings.HasPrefix(a.header, "X-") || !strings.HasSuffix(a.header, "-Key") || len(a.listed) == 0 {
			t.Errorf("%s: %+v", n, a)
		}
		// Every reviewed operation is one the app describes.
		for _, r := range a.listed {
			if !slices.Contains(a.all, r) {
				t.Errorf("%s reviews %s, which it doesn't describe", n, r)
			}
		}
		for _, held := range []string{"appendRow", "updateRow", "getMessage", "sendMessage", "sendDraft", "send_invoice", "deleteTicket"} {
			if slices.Contains(a.listed, held) {
				t.Errorf("%s lists %s, which planque holds", n, held)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"billing", "desk", "mail", "sheets"}) {
		t.Errorf("apps %v", names)
	}
	// The fake desk describes its delete (kiff/planque#943), with no reviewed row: on a marked account it's listed
	// with the rest, and nowhere else.
	if d := describeApps["desk"]; !slices.Contains(d.all, "deleteTicket") || slices.Contains(d.listed, "deleteTicket") {
		t.Errorf("the desk's delete: every operation %v, reviewed %v", d.all, d.listed)
	}
}

// The workflow's E2E_ACCOUNT_MARKED reaches -describe through run, which
// returns for -describe before most of its setup: the read-back says which
// it holds to before anything else, on and off.
func TestDescribeReadsTheMarkFromTheEnvironment(t *testing.T) {
	for _, c := range []struct{ marked, want string }{{"1", "on"}, {"", "off"}, {"0", "off"}} {
		var out bytes.Buffer
		env := func(k string) string {
			if k == "E2E_ACCOUNT_MARKED" {
				return c.marked
			}
			return ""
		}
		_ = run(context.Background(), []string{"-describe", "sheets"}, &redacting{w: &out}, env)
		if want := "sheets: KIFF's mark on the test account: " + c.want; !strings.Contains(out.String(), want) {
			t.Errorf("E2E_ACCOUNT_MARKED=%q: the log doesn't say %q:\n%s", c.marked, want, out.String())
		}
	}
}
