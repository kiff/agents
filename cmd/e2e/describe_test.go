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
	if err := describeReadBack(context.Background(), f, root, "sheets", sheets, &out); err != nil {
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
		if err := describeReadBack(context.Background(), &fakeDescribe{answer: answer}, root, "sheets", sheets, &out); err == nil {
			t.Errorf("%s: held:\n%s", name, out.String())
		}
		if strings.Contains(out.String(), "equal,") {
			t.Errorf("%s: said equal:\n%s", name, out.String())
		}
		if answer.IsError != strings.Contains(out.String(), "sheets: planque refused describe: Couldn't read") {
			t.Errorf("%s: a refusal is said as one, and only a refusal:\n%s", name, out.String())
		}
	}
	if err := describeReadBack(context.Background(), &fakeDescribe{err: errors.New("down")}, root, "sheets", sheets, &out); err == nil {
		t.Error("no answer: held")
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
		for _, held := range []string{"appendRow", "updateRow", "getMessage", "sendMessage", "sendDraft", "send_invoice"} {
			if slices.Contains(a.listed, held) {
				t.Errorf("%s lists %s, which planque holds", n, held)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"billing", "desk", "mail", "sheets"}) {
		t.Errorf("apps %v", names)
	}
}
