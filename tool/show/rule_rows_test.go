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
	// A text of its own beside the rules' lines is set aside, never drawn: the rows are the lines (next test).
	if c, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","text":"Four rules on one line",`+fourRuleLines+`}`); why != "" || strings.Contains(c.Text, "Four rules on one line") {
		t.Errorf("rule lines with a text: %q, drawn %q", why, c.Text)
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
	// A notice says the language it's written in, with rule lines too: tafs writes its gate lines in it (23 Dec, English
	// gate lines inside German rules). A code that isn't one is refused.
	if c, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","lang":"de",`+fourRuleLines+`}`); why != "" || c.Lang != "de" {
		t.Errorf("lang with rule lines: %q, kept %q", why, c.Lang)
	}
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","lang":"German",`+fourRuleLines+`}`); !strings.Contains(why, "a tafs language code") {
		t.Errorf("lang not a code: %q", why)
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

// Eval 49471342987's intros-hold: Coach sent the rules notice with a text of
// its own beside its rules' lines, and the confirm agreeing to it in the same
// batch. show refused the notice, so the confirm was refused unshown, a failed
// step the owner saw, though every rule had its line. Now the notice is drawn
// from the lines alone, the text set aside and never shown, and show says so,
// so Coach sends none the next time.
func TestARulesNoticeSentWithItsOwnTextIsDrawnFromItsLinesAlone(t *testing.T) {
	for name, input := range map[string]string{
		"a summary":           `{"type":"notice","id":"rules","tone":"info","title":"The rules","text":"Here are the rules for your taf",` + fourRuleLines + `}`,
		"a figure of its own": `{"type":"notice","id":"rules","tone":"info","text":"Up to 99 introductions a day",` + fourRuleLines + `}`,
	} {
		r, err := New().Call(context.Background(), json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError {
			t.Fatalf("%s: refused: %s", name, r.Text)
		}
		var c Component
		if err := json.Unmarshal(r.Component, &c); err != nil {
			t.Fatal(err)
		}
		if rows := strings.Split(c.Text, "\n"); len(rows) != 4 || rows[0] != "Reads your contact list: KIFF adds it" || rows[1] != "Drafts up to 10 introductions a day" {
			t.Errorf("%s: drawn %q", name, c.Text)
		}
		if strings.Contains(string(r.Component), "99") || strings.Contains(string(r.Component), "Here are the rules") {
			t.Errorf("%s: the text sent was drawn: %s", name, r.Component)
		}
		if !strings.HasSuffix(r.Text, SetAsideNote) {
			t.Errorf("%s: show didn't say it set the text aside: %q", name, r.Text)
		}
	}
	// Sent as asked, with no text, show answers as before.
	r, err := New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules","tone":"info",`+fourRuleLines+`}`))
	if err != nil || r.IsError || r.Text != "shown: notice rules" {
		t.Fatalf("no text: %v %q", err, r.Text)
	}
	// The rules' own checks still hold with a text beside them: one rule without its line is refused.
	partial := `"rules":[{"tool":"append_row","over":"refuse","line":"Adds up to 50 rows a day"},{"tool":"read_rows","over":"refuse"}]`
	if _, why := shownPlain(t, `{"type":"notice","id":"rules","tone":"info","text":"Two rules",`+partial+`}`); !strings.Contains(why, "every rule carries its line") {
		t.Errorf("one rule without its line, with a text: %q", why)
	}
}

// show's own description agrees with the rules' schema: with a line on every
// rule, a rules notice sends no text. It told Coach to write the text out, and
// Coach sent one beside its rules' lines (Eval 49471342987's intros-hold).
func TestTheDescriptionSaysARulesNoticeWithLinesSendsNoText(t *testing.T) {
	d := New().Spec().Description
	if !strings.Contains(d, "a rules notice {tone, title?, rules}: with a line on every rule, no text") {
		t.Fatalf("the description doesn't say a notice with rule lines sends no text: %q", d)
	}
	if strings.Contains(d, "rules notice {tone, title?, rules, text}") {
		t.Fatal("the description still asks a rules notice for its text")
	}
}
