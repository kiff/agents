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

// A pay's rule written as its own line is held to its figures as any notice's
// text is (payFiguresHeld): a line whose figure isn't the rule's, or that says
// none, is refused, so the purchase rule's money guard holds on this path too.
func TestARulesLineIsHeldToItsPaysFigures(t *testing.T) {
	notice := func(line string) string {
		return `{"type":"notice","id":"rules","tone":"info","rules":[` +
			`{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":3}],"line":"` + line + `"},` +
			`{"tool":"browse_read","over":"refuse","line":"Reads the shop's pages: KIFF adds it"}]}`
	}
	if _, why := shownPlain(t, notice("Up to 3 purchases a day, at most 5 EUR a purchase, each asked first")); why != "" {
		t.Fatalf("the pay's own figures: %s", why)
	}
	for name, line := range map[string]string{
		"an amount that isn't the rule's": "Up to 3 purchases a day, at most 50 EUR a purchase, each asked first",
		"a count that isn't the rule's":   "Up to 30 purchases a day, at most 5 EUR a purchase, each asked first",
		"no figure at all":                "Buys from the shop, each purchase asked first",
	} {
		if _, why := shownPlain(t, notice(line)); why == "" {
			t.Errorf("%s: shown", name)
		}
	}
	// lang goes with lines, never with rule lines.
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+fourRuleLines+`}`); !strings.Contains(why, "lang goes with lines") {
		t.Errorf("lang with rule lines: %q", why)
	}
	// The rows are held to the notice's whole length.
	long := strings.Repeat("a", MaxLine)
	rules := make([]string, 0, MaxText/MaxLine+2)
	for i := 0; i < MaxText/MaxLine+2; i++ {
		rules = append(rules, `{"tool":"read_`+string(rune('a'+i%26))+strings.Repeat("x", i/26)+`","over":"refuse","line":"`+long+`"}`)
	}
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","rules":[`+strings.Join(rules, ",")+`]}`); !strings.Contains(why, "more than") {
		t.Errorf("rows past the notice's length: %q", why)
	}
}
