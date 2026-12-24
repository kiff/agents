package show_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

// Invariant: a true card is shown, whatever its words
// Category: truth
// Attack: a list of phrases of ours refuses "it changes nothing" of a job that only reads, and the person is asked for a yes
// to rules they were never shown
// Refused: nothing, for its words: what a tool does is on the approval beside it, from the Card's terms
func TestACardIsNeverRefusedForItsWords(t *testing.T) {
	for _, in := range []string{
		`{"type":"notice","id":"rules","tone":"info","text":"It reads your new mail and changes nothing.","rules":[{"tool":"read_mail","over":"ask","title":"Read mail of shop 1"}]}`,
		`{"type":"notice","id":"n1","tone":"info","title":"Read-only","text":"Ele lê o seu correio e não altera nada."}`,
		`{"type":"questions","id":"q1","text":"Before I connect:","questions":[{"id":"a","text":"Read only?","options":[{"value":"y","label":"Somente leitura"},{"value":"n","label":"No"}]}]}`,
		`{"type":"steps","id":"p1","steps":[{"label":"Connect Google Sheets, read-only","status":"active"}]}`,
	} {
		if r, err := show.New().Call(context.Background(), json.RawMessage(in)); err != nil || r.IsError || r.Component == nil {
			t.Errorf("%s\n%s %v", in, r.Text, err)
		}
	}
}

// A rule nothing in the run's record can answer is a list of phrases: it's read, whatever is in it, and left aside.
func TestAListOfPhrasesIsReadAndLeftAside(t *testing.T) {
	claim := show.Wording{Patterns: []string{"noted"}, UnlessDone: []string{"memory:write"}, Fix: "write it first"}
	rules := []show.Wording{{Patterns: []string{`read only(\s+\pL+)?`}, UnlessNext: []string{"the"}, Fix: "say the job"}, claim, {Patterns: []string{"("}}}
	if err := show.CheckWording(rules); err != nil {
		t.Fatal(err)
	}
	if got := show.Claims(rules); len(got) != 1 || got[0].Patterns[0] != "noted" {
		t.Errorf("held to %+v", got)
	}
}

// A definition's rules are bounded and must compile.
func TestWordingRulesAreChecked(t *testing.T) {
	done := []string{"memory:write"}
	ok := []show.Wording{{Patterns: []string{"noted"}, UnlessDone: done, Fix: "write it first"}}
	if err := show.CheckWording(ok); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]show.Wording{
		{{Patterns: nil, UnlessDone: done, Fix: "x"}},
		{{Patterns: []string{"("}, UnlessDone: done, Fix: "x"}},
		{{Patterns: []string{" "}, UnlessDone: done, Fix: "x"}},
		{{Patterns: []string{"noted"}, UnlessDone: done, Fix: ""}},
		{{Patterns: []string{"noted"}, UnlessDone: done, Fix: strings.Repeat("x", show.MaxWordingFix+1)}},
	} {
		if show.CheckWording(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestUnbackedReplacesOnlyTheClaimsSentences(t *testing.T) {
	rules := []show.Wording{{Patterns: []string{`noted`}, UnlessDone: []string{"memory:write"}, Instead: "I didn't save that.", Fix: "write it first."}}
	for in, want := range map[string]string{
		"Row added. Noted for next time.":           "Row added. I didn't save that.",
		"Noted. Noted again!\nBye.":                 "I didn't save that.\nBye.",
		"Noted the tab。次へ。":                         "I didn't save that.次へ。",
		"All good.":                                 "All good.",
		"Row added.\n\nI've noted the tab. Thanks.": "Row added.\n\nI didn't save that. Thanks.",
	} {
		got, why := show.Unbacked(in, rules, nil)
		if got != want || (want != in) != (why != "") {
			t.Errorf("%q: %q (%q), want %q", in, got, why, want)
		}
	}
	if got, why := show.Unbacked("Noted.", rules, map[string]bool{"memory:write": true}); got != "Noted." || why != "" {
		t.Errorf("a backed claim: %q %q", got, why)
	}
	if why := show.SaidAfter("Noted.", rules, map[string]bool{"memory": true}); why == "" {
		t.Error("a memory call that isn't a write backs nothing")
	}
}

func TestUnlessDoneAndInsteadAreChecked(t *testing.T) {
	for _, w := range []show.Wording{
		{Patterns: []string{"x"}, Instead: "no", Fix: "f"},
		{Patterns: []string{"x"}, UnlessDone: []string{""}, Fix: "f"},
		{Patterns: []string{"x"}, UnlessDone: []string{"a:b:c"}, Fix: "f"},
		{Patterns: []string{"x"}, UnlessDone: []string{"memory:write"}, Instead: " ", Fix: "f"},
	} {
		if show.CheckWording([]show.Wording{w}) == nil {
			t.Errorf("%+v passed", w)
		}
	}
	if err := show.CheckWording([]show.Wording{{Patterns: []string{"x"}, UnlessDone: []string{"memory:write", "drive_upload"}, Instead: "no", Fix: "f"}}); err != nil {
		t.Error(err)
	}
}
