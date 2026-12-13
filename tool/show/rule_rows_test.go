package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// shownPlain is show as Coach's definition has it today: no kept_words.
func shownPlain(t *testing.T, input string) (Component, string) {
	t.Helper()
	r, err := New().Call(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		return Component{}, r.Text
	}
	var c Component
	if err := json.Unmarshal(r.Component, &c); err != nil {
		t.Fatalf("%v: %s", err, r.Text)
	}
	return c, ""
}

// The Eval's case: four rules. Written by show from each rule's own line, the
// notice has four rows, however Coach would have joined them.
const fourRuleLines = `"rules":[` +
	`{"tool":"list_contacts","over":"refuse","line":"Reads your contact list: KIFF adds it"},` +
	`{"tool":"draft_intro","over":"refuse","limits":[{"quantity":"count","window":"calendar_day","limit":10}],"line":"Drafts up to 10 introductions a day"},` +
	`{"tool":"send_intro","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":5}],"line":"Sends up to 5 a day, each asked first"},` +
	`{"tool":"read_replies","over":"refuse","line":"Reads replies: KIFF adds it"}]`

func TestARulesNoticeIsWrittenFromEachRulesOwnLine(t *testing.T) {
	for name, call := range map[string]func(*testing.T, string) (Component, string){"no kept_words": shownPlain, "kept_words": shown} {
		c, why := call(t, `{"type":"notice","id":"rules","tone":"info",`+fourRuleLines+`}`)
		if why != "" {
			t.Fatalf("%s: %s", name, why)
		}
		rows := strings.Split(c.Text, "\n")
		if len(rows) != 4 || rows[0] != "Reads your contact list: KIFF adds it" || rows[3] != "Reads replies: KIFF adds it" {
			t.Errorf("%s: rows %q", name, rows)
		}
	}
}

func TestARulesLinesAreAllOrNoneAndTheNoticeHasNoTextOfItsOwn(t *testing.T) {
	partial := `"rules":[{"tool":"append_row","over":"refuse","line":"Adds up to 50 rows a day"},{"tool":"read_rows","over":"refuse"}]`
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info",`+partial+`}`); !strings.Contains(why, "every rule carries its line") {
		t.Errorf("one rule without its line: %q", why)
	}
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","text":"Four rules on one line",`+fourRuleLines+`}`); !strings.Contains(why, "no text of its own") {
		t.Errorf("rule lines with a text: %q", why)
	}
	twoRows := `"rules":[{"tool":"append_row","over":"refuse","line":"Adds up to 50 rows a day\nSkips anyone"},{"tool":"read_rows","over":"refuse","line":"Reads rows: KIFF adds it"}]`
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info",`+twoRows+`}`); !strings.Contains(why, "one line, no markup") {
		t.Errorf("a line break inside a rule's line: %q", why)
	}
	long := strings.Repeat("a", MaxLine+1)
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","rules":[{"tool":"read_rows","over":"refuse","line":"`+long+`"}]}`); !strings.Contains(why, "1 to") {
		t.Errorf("a line too long: %q", why)
	}
}

// Once the text-only rollover ends, a notice whose rules carry their lines is
// still shown: it isn't text-only, show writes it.
func TestRuleLinesOutliveTheTextOnlyRollover(t *testing.T) {
	defer func(was func() time.Time) { now = was }(now)
	now = func() time.Time { return TextOnlyUntil.Add(time.Hour) }
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info",`+fourRuleLines+`}`); why != "" {
		t.Fatal(why)
	}
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","text":"Reads your contacts\nDrafts 10 a day",`+lineRules+`}`); !strings.Contains(why, "a rules notice sends lines") {
		t.Fatalf("a text-only notice after the rollover: %q", why)
	}
}

// The schema offers each rule its line, and stays JSON.
func TestTheSchemaOffersEachRuleItsLine(t *testing.T) {
	s := string(New().Spec().InputSchema)
	if !json.Valid([]byte(s)) || !strings.Contains(s, `"line":{"type":"string"`) {
		t.Fatal("the rules' schema doesn't offer line")
	}
}
