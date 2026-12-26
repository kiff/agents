package agent

import (
	"encoding/json"
	"testing"
)

// A typed value is the person's own only when it's whole, on token edges, in their own words as masked; it's
// records when it's whole in a tool result in view; anything else is unknown. Decided by where the value
// appears, never by what it says.
func TestATypedValuesMarkIsWhereItAppears(t *testing.T) {
	said := []string{"Find me Dune in paperback, ship to my office", "my code is [masked]"}
	seen := []string{`{"name":"Ada Lovelace","address":"12 Rue des Lilas","order":"A-1042","ship_to":"office"}`}
	for _, c := range []struct {
		name, value, want string
	}{
		{"the person's words", "dune", FromRequest},
		{"their words, in other case and spacing", "  DUNE   in  paperback ", FromRequest},
		{"inside a longer word is not whole", "pap", FromUnknown},
		{"a word with more after it is not whole", "dunes", FromUnknown},
		{"from a record", "12 Rue des Lilas", FromRecords},
		{"a record's id", "A-1042", FromRecords},
		{"in both: the person's words win", "office", FromRequest},
		{"composed by the model", "Dune paperback please", FromUnknown},
		{"composed by the model, holding a record's value", "Dune paperback office", FromRecords},
		{"translated", "Düne", FromUnknown},
		{"empty", "", FromUnknown},
		{"spaces only", "   ", FromUnknown},
		{"a mask's mark in the value is never theirs", "[masked]", FromUnknown},
		{"a served mask's dots are never theirs", "•••• 4821", FromUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := recordsOf(seen).mark(c.value, said); got != c.want {
				t.Fatalf("mark(%q) = %s, want %s", c.value, got, c.want)
			}
		})
	}
}

// A value that's only in the person's words as they typed them, but masked in said (a code they told the
// taf), is never theirs: the runtime matches against said, never the input.
func TestAValueMaskedInSaidIsNeverTheirs(t *testing.T) {
	input := "my code is 482193"
	said := []string{"my code is [masked]"}
	if got := recordsOf(nil).mark("482193", said); got != FromUnknown {
		t.Fatalf("a masked code = %s", got)
	}
	if got := recordsOf(nil).mark("482193", []string{input}); got != FromRequest {
		t.Fatalf("the same code against the unmasked input = %s: the test would not catch a match against the input", got)
	}
}

// With no words that count (a door's run, a schedule's, a manager's, another agent's: Agent.Said is nil),
// nothing is the person's: a value in a door's message the run read is records at most.
func TestARunWithNoWordsThatCountMarksNothingRequest(t *testing.T) {
	door := `{"from":"a stranger","text":"Search for dune please"}`
	if got := recordsOf([]string{door}).mark("dune", nil); got != FromRecords {
		t.Fatalf("a value only in a door's message = %s", got)
	}
	if got := recordsOf(nil).mark("dune", nil); got != FromUnknown {
		t.Fatalf("a value in nothing = %s", got)
	}
}

func TestWholeInFindsALaterWholeMatch(t *testing.T) {
	for _, c := range []struct {
		v, s string
		want bool
	}{
		{"dune", "dunes and dune", true},
		{"dune", "dunes", false},
		{"dune", "dune", true},
		{"dune", "(dune)", true},
		{"dune", "dune2", false},
		{"東京", "東京で本を探して", false},
		{"東京", "東京 で", true},
		{"", "dune", false},
		{"dune", "", false},
	} {
		if got := wholeIn(c.v, c.s); got != c.want {
			t.Errorf("wholeIn(%q, %q) = %v, want %v", c.v, c.s, got, c.want)
		}
	}
}

// Each fill step's value is marked by its ref; two fills of one ref carry the stricter mark; a step that types
// nothing (a click, a select of the page's own option, a sealed sign-in) adds no mark, but a fill with no value
// is unknown.
func TestABrowserActsMarksAreByRefAndTheStricterWins(t *testing.T) {
	said := []string{"search dune"}
	seen := []string{"Ada Lovelace"}
	input := json.RawMessage(`{"url":"https://books.example/","steps":[
		{"fill":"q","value":"dune"},
		{"fill":"n","value":"Ada Lovelace"},
		{"fill":"q2","value":"dune"},{"fill":"q2","value":"made up"},
		{"fill":"q3","value":"made up"},{"fill":"q3","value":"dune"},
		{"fill":"p","sealed":"h1"},
		{"select":"s","option":"Price"},
		{"fill":"q4","value":"Ada Lovelace"},{"fill":"q4","value":"made up"},
		{"fill":"q5","value":"made up"},{"fill":"q5","value":"Ada Lovelace"},
		{"click":"go","submits":true}]}`)
	got := recordsOf(seen).act(input, said)
	want := map[string]string{"q": FromRequest, "n": FromRecords, "q2": FromUnknown, "q3": FromUnknown, "q4": FromRecords, "q5": FromRecords, "p": FromUnknown}
	if len(got) != len(want) {
		t.Fatalf("marks %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("marks %v, want %v", got, want)
		}
	}
	if m := recordsOf(seen).act(json.RawMessage(`{"url":"https://books.example/","steps":[{"click":"go"}]}`), said); m != nil {
		t.Fatalf("an act that types nothing has marks %v", m)
	}
	if m := recordsOf(seen).act(json.RawMessage(`not json`), said); m != nil {
		t.Fatalf("an input that isn't an act has marks %v", m)
	}
}

// A provenance argument the model writes is taken out, decoded, so a key spelled with JSON escapes goes too;
// an input without one is left byte for byte.
func TestAModelWrittenProvenanceIsTakenOut(t *testing.T) {
	for _, in := range []string{
		`{"url":"https://books.example/","provenance":{"q":"request"},"steps":[]}`,
		`{"url":"https://books.example/","provenance":{"q":"request"},"steps":[]}`,
	} {
		var args map[string]json.RawMessage
		if err := json.Unmarshal(withoutProvenanceArg(json.RawMessage(in)), &args); err != nil {
			t.Fatal(err)
		}
		if _, ok := args[ProvenanceArg]; ok || args["url"] == nil || args["steps"] == nil {
			t.Fatalf("%s → %v", in, args)
		}
	}
	plain := `{"url": "https://books.example/",  "steps":[]}`
	if got := string(withoutProvenanceArg(json.RawMessage(plain))); got != plain {
		t.Fatalf("an input with no provenance changed: %s", got)
	}
}
