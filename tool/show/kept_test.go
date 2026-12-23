package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The translated endings, as tafs's Setup definition sends them.
var keptWordsForTest = KeptWords{
	"en": {"connection": "(the connection keeps it)", "kiff": "(KIFF adds it)", "instructions": "(in its instructions)"},
	"fr": {"connection": "(la connexion s'en charge)", "kiff": "(KIFF l'ajoute)", "instructions": "(dans ses instructions)"},
}

const lineRules = `"rules":[{"tool":"append_row","over":"refuse","limits":[{"quantity":"count","window":"calendar_day","limit":50}]},{"tool":"read_rows","over":"refuse"}]`

func shown(t *testing.T, input string) (Component, string) {
	t.Helper()
	r, err := New().WithKeptWords(keptWordsForTest).Call(context.Background(), json.RawMessage(input))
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

// A rules notice's lines are sent with where each is kept, never its ending:
// show writes the text, each line then the definition's ending for its kept in
// the notice's language, and a Card's line with none. The stored component
// carries the lines and the text it drew.
func TestARulesNoticesTextIsWrittenFromItsLines(t *testing.T) {
	c, why := shown(t, `{"type":"notice","id":"rules","tone":"info","title":"Its rules","lang":"en",`+lineRules+`,"lines":[`+
		`{"text":"Adds at most 50 rows a day","kept":"card","tools":["append_row"]},`+
		`{"text":"Writes only to the Leads sheet","kept":"connection","tools":["append_row"]},`+
		`{"text":"Ends each message with its AI disclosure","kept":"kiff","what":"disclosure"},`+
		`{"text":"Skips anyone it already wrote to","kept":"instructions"}]}`)
	if why != "" {
		t.Fatal(why)
	}
	want := "Adds at most 50 rows a day\nWrites only to the Leads sheet (the connection keeps it)\nEnds each message with its AI disclosure (KIFF adds it)\nSkips anyone it already wrote to (in its instructions)"
	if c.Text != want {
		t.Fatalf("text:\n%s\nwant\n%s", c.Text, want)
	}
	if len(c.Lines) != 4 || c.Lines[1].Kept != KeptConnection || c.Lang != "en" {
		t.Fatalf("the lines aren't kept beside the text: %+v", c)
	}
	// In French, French endings.
	c, why = shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"fr",`+lineRules+`,"lines":[{"text":"Lit les lignes","kept":"card","tools":["read_rows"]},{"text":"Saute qui a déjà reçu un message","kept":"instructions"}]}`)
	if why != "" || c.Text != "Lit les lignes\nSaute qui a déjà reçu un message (dans ses instructions)" {
		t.Fatalf("%q %s", c.Text, why)
	}
	// A regional code takes its language's endings and is kept as written, for tafs cloud's gate lines (23 Dec).
	c, why = shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"fr-CA",`+lineRules+`,"lines":[{"text":"Lit les lignes","kept":"card","tools":["read_rows"]},{"text":"Saute qui a déjà reçu un message","kept":"instructions"}]}`)
	if why != "" || c.Text != "Lit les lignes\nSaute qui a déjà reçu un message (dans ses instructions)" || c.Lang != "fr-CA" {
		t.Fatalf("fr-CA: %q %q %s", c.Text, c.Lang, why)
	}
}

func TestARulesNoticesLinesAreRefusedUnlessEachSaysWhereItsKept(t *testing.T) {
	for input, want := range map[string]string{
		`"lang":"en","lines":[{"text":"Skips anyone","kept":""}]`:                                 "kept is one of card, connection, kiff, instructions",
		`"lang":"en","lines":[{"text":"Skips anyone","kept":"memory"}]`:                           "kept is one of",
		`"lang":"en","text":"Its rules","lines":[{"text":"Skips anyone","kept":"instructions"}]`:  "no text of its own",
		`"lang":"de","lines":[{"text":"Skips anyone","kept":"instructions"}]`:                     "lang is the owner's language, one of en, fr",
		`"lines":[{"text":"Skips anyone","kept":"instructions"}]`:                                 "lang is the owner's language",
		`"lang":"en","lines":[{"text":"Writes only to Leads","kept":"connection"}]`:               "a connection line names its tools",
		`"lang":"en","lines":[{"text":"Sends mail","kept":"connection","tools":["send_mail"]}]`:   `"send_mail" isn't a tool of this notice's rules`,
		`"lang":"en","lines":[{"text":"At most 9 sends","kept":"card","tools":["send_mail"]}]`:    `"send_mail" isn't a tool of this notice's rules`,
		`"lang":"en","lines":[{"text":"Asks you past it","kept":"kiff"}]`:                         "KIFF keeps only disclosure, reads_total, held_approval",
		`"lang":"en","lines":[{"text":"Refunds","kept":"kiff","what":"refunds"}]`:                 "KIFF keeps only",
		`"lang":"en","lines":[{"text":"Skips anyone","kept":"instructions","what":"disclosure"}]`: "what is for a kiff line",
		// An ending typed in a line's words, in any language, is refused: show adds it.
		`"lang":"en","lines":[{"text":"Skips anyone (in its instructions)","kept":"card","tools":["append_row"]}]`: `leave out "(in its instructions)"`,
		`"lang":"en","lines":[{"text":"Skips anyone (dans ses instructions)","kept":"instructions"}]`:              `leave out "(dans ses instructions)"`,
		// Plain words on one line: no markup, no break.
		`"lang":"en","lines":[{"text":"<b>Skips</b> anyone","kept":"instructions"}]`: "plain words on one line",
		`"lang":"en","lines":[{"text":"Skips\nanyone","kept":"instructions"}]`:       "plain words on one line",
		`"lang":"en","lines":[{"text":"Skips [anyone](x)","kept":"instructions"}]`:   "plain words on one line",
		`"lang":"en","lines":[{"text":"  ","kept":"instructions"}]`:                  "text is 1 to 300 characters",
	} {
		_, why := shown(t, `{"type":"notice","id":"rules","tone":"info",`+lineRules+`,`+input+`}`)
		if !strings.Contains(why, want) {
			t.Errorf("%s: %q, want %q", input, why, want)
		}
	}
	// Too many lines.
	lines := strings.Repeat(`{"text":"Skips anyone","kept":"instructions"},`, MaxLines+1)
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+lineRules+`,"lines":[`+strings.TrimSuffix(lines, ",")+`]}`); !strings.Contains(why, "at most 32") {
		t.Errorf("33 lines: %q", why)
	}
	// Lines go on a rules notice.
	if _, why := shown(t, `{"type":"notice","id":"n","tone":"info","lang":"en","lines":[{"text":"Skips anyone","kept":"instructions"}]}`); !strings.Contains(why, "lines go on a rules notice") {
		t.Errorf("lines with no rules: %q", why)
	}
}

// A checkout pay's limits are its Card's purchase rule, which KIFF holds and counts: a line keeping one in the taf's
// instructions or by the connection is refused when Coach shows it, before the owner can agree to a limit nothing holds
// (30 Nov, a test purchase: "At most 3 purchases a day (in its instructions)" over the pay's rules with no count).
func TestAPaysLimitIsNeverKeptOffItsCard(t *testing.T) {
	const payRules = `"rules":[{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
		`{"quantity":"count","window":"calendar_day","limit":3,"over":"refuse"}]},{"tool":"browse_open_k3","over":"refuse"}]`
	for name, line := range map[string]string{
		"the count in the instructions":      `{"text":"At most 3 purchases a day","kept":"instructions"}`,
		"the pay's line in the instructions": `{"text":"Buys only stationery","kept":"instructions","tools":["browse_pay_k3"]}`,
		"the pay's line by the connection":   `{"text":"At most 3 purchases a day","kept":"connection","tools":["browse_pay_k3"]}`,
	} {
		_, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+payRules+`,"lines":[`+line+`]}`)
		if !strings.Contains(why, "browse_pay_k3 pays a checkout, so its limits are its Card's purchase rule") {
			t.Errorf("%s: %q", name, why)
		}
	}
	// On the Card, and a line with no figure in the instructions, are shown as before.
	c, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+payRules+`,"lines":[`+
		`{"text":"At most €5 a purchase","kept":"card","tools":["browse_pay_k3"]},`+
		`{"text":"At most 3 purchases a day","kept":"card","tools":["browse_pay_k3"]},`+
		`{"text":"It never enters a card number, a password or a code","kept":"instructions"}]}`)
	if why != "" || !strings.Contains(c.Text, "At most 3 purchases a day\n") {
		t.Errorf("a pay's limit on the Card: %q %q", why, c.Text)
	}
	// A notice with no lines (the rollover) is held to its rules too: every figure its words say is a limit the pay's
	// rules carry, in the Card's units or a hundredth of them, or KIFF's own count. Run 1's notices, as Coach showed them.
	const sayAll = "Every purchase asks you first. EUR only. At most 5 EUR a purchase. At most 15 EUR a day in total. At most 3 purchases a day. " +
		"Opening, reading and checking pages are open; KIFF adds a count of 10,000 a day for them."
	for name, rules := range map[string]string{
		"rules-1: only the count in the data": `"rules":[{"tool":"browse_pay","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":3}]}]`,
		"rules-2: only the sums in the data": `"rules":[{"tool":"browse_pay","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
			`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"}]}]`,
	} {
		_, why := shown(t, `{"type":"notice","id":"rules","tone":"info","text":"`+sayAll+`",`+rules+`}`)
		if !strings.Contains(why, "but no rule carries it: browse_pay pays a checkout") {
			t.Errorf("%s: %q", name, why)
		}
	}
	every := `"rules":[{"tool":"browse_pay","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
		`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":3,"over":"refuse"}]}]`
	if c, why := shown(t, `{"type":"notice","id":"rules","tone":"info","text":"`+sayAll+`",`+every+`}`); why != "" || c.Text != sayAll {
		t.Errorf("every figure in the rules: %q %q", why, c.Text)
	}
	// A definition with no kept words (before its next Upgrade) shows a notice's lines as text: held the same way.
	r, err := New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules","tone":"info","lang":"en",`+
		`"rules":[{"tool":"browse_pay","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":3}]}],`+
		`"lines":[{"text":"At most 5 EUR a purchase","kept":"card","tools":["browse_pay"]}]}`))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "the notice says 5, but no rule carries it") {
		t.Errorf("no kept words: %v %+v", err, r)
	}
	// With no pay in the rules, a figure in the instructions is as before.
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+lineRules+`,"lines":[{"text":"Reads rows","kept":"card","tools":["read_rows"]},{"text":"Writes at most 2 rows a minute","kept":"instructions"}]}`); why != "" {
		t.Errorf("no pay: %q", why)
	}
}

// Until TextOnlyUntil a rules notice may still bring its own text and no
// lines, as before; from then, show refuses it. This test fails once the date
// has passed, so the rollover can't quietly stay: end it, or move the date
// with a reason.
func TestARulesNoticeWithoutLinesIsRefusedOnceTheRolloverEnds(t *testing.T) {
	if !time.Now().Before(TextOnlyUntil) {
		t.Fatalf("the rollover ended on %s: refuse rules notices without lines for good (drop TextOnlyUntil)", TextOnlyUntil.Format(time.DateOnly))
	}
	plain := `{"type":"notice","id":"rules","tone":"info","text":"Adds at most 50 rows a day\nSkips anyone",` + lineRules + `}`
	if _, why := shown(t, plain); why != "" {
		t.Fatalf("during the rollover: %s", why)
	}
	defer func(was func() time.Time) { now = was }(now)
	now = func() time.Time { return TextOnlyUntil }
	if _, why := shown(t, plain); !strings.Contains(why, "a rules notice sends lines") {
		t.Fatalf("after the rollover: %q", why)
	}
	// A notice with no rules is a plain notice, as ever.
	if _, why := shown(t, `{"type":"notice","id":"n","tone":"info","text":"Connected."}`); why != "" {
		t.Fatal(why)
	}
}

func TestADefinitionsKeptWordsHaveEveryEndingInEachLanguage(t *testing.T) {
	if err := CheckKeptWords(keptWordsForTest); err != nil {
		t.Fatal(err)
	}
	for name, kw := range map[string]KeptWords{
		"a missing ending":   {"de": {"connection": "(die Verbindung sorgt dafür)", "kiff": "(KIFF fügt das hinzu)"}},
		"an empty ending":    {"de": {"connection": "(x)", "kiff": " ", "instructions": "(x)"}},
		"a card ending":      {"de": {"connection": "(x)", "kiff": "(x)", "instructions": "(x)", "card": "(x)"}},
		"not a code":         {"deu": {"connection": "(x)", "kiff": "(x)", "instructions": "(x)"}},
		"two lines":          {"de": {"connection": "(x)\n(y)", "kiff": "(x)", "instructions": "(x)"}},
		"too long an ending": {"de": {"connection": "(" + strings.Repeat("x", MaxKeptWords) + ")", "kiff": "(x)", "instructions": "(x)"}},
	} {
		if CheckKeptWords(kw) == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// A definition with no kept words (one written before them, until its next
// Upgrade) is never offered lines or lang. A notice sent with them anyway is
// shown in the form that definition takes, never refused: refused, the owner
// read "your OK" with no card, and the confirm agreeing to it went unmade
// (Eval 44452262404). Its own text when it has one, else its lines' words, one
// a line and with no endings; lines and lang go. The text form shows as ever.
func TestADefinitionWithoutKeptWordsTakesTheNoticesOwnText(t *testing.T) {
	plain := New()
	schema := string(plain.Spec().InputSchema)
	if strings.Contains(schema, `"lines"`) || strings.Contains(schema, `"lang"`) {
		t.Fatal("lines or lang offered to a definition with no kept words")
	}
	if !json.Valid(plain.Spec().InputSchema) {
		t.Fatal("the schema without lines isn't JSON")
	}
	with := New().WithKeptWords(keptWordsForTest)
	if s := string(with.Spec().InputSchema); !strings.Contains(s, `"lines"`) || !strings.Contains(s, `"lang"`) || !json.Valid(with.Spec().InputSchema) {
		t.Fatal("lines and lang not offered with kept words")
	}
	call := func(input string) (Component, string) {
		r, err := plain.Call(context.Background(), json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError {
			return Component{}, r.Text
		}
		var c Component
		if err := json.Unmarshal(r.Component, &c); err != nil {
			t.Fatal(err)
		}
		return c, ""
	}
	// Lines and no text: the lines' words are its text, one a line, with no endings.
	c, why := call(`{"type":"notice","id":"rules","tone":"info","lang":"en",` + lineRules + `,"lines":[{"text":"Adds at most 50 rows a day","kept":"card","tools":["append_row"]},{"text":" Skips anyone ","kept":"instructions"}]}`)
	if why != "" {
		t.Fatalf("lines without kept words, refused: %q", why)
	}
	if c.Text != "Adds at most 50 rows a day\nSkips anyone" || c.Lines != nil || c.Lang != "en" || len(c.Rules) != 2 {
		t.Fatalf("shown as %q, lines %v, lang %q, %d rules", c.Text, c.Lines, c.Lang, len(c.Rules))
	}
	// Its own text and lines: the lines go under its text, one a row, never dropped (5 Dec: the owner read a lead-in
	// alone over two rules' Agree).
	c, why = call(`{"type":"notice","id":"rules","tone":"info","text":"Inbox summaries' rules.","lang":"en",` + lineRules + `,"lines":[{"text":"Adds at most 50 rows a day","kept":"card","tools":["append_row"]},{"text":"Skips anyone","kept":"instructions"}]}`)
	if why != "" || c.Text != "Inbox summaries' rules.\nAdds at most 50 rows a day\nSkips anyone" || c.Lines != nil || c.Lang != "en" {
		t.Fatalf("own text with lines: %q, %q, lines %v", why, c.Text, c.Lines)
	}
	// A lead-in alone over two rules: refused, with what to fix, so no Agree comes under rules not drawn.
	if _, why := call(`{"type":"notice","id":"rules","tone":"info","text":"Inbox summaries' rules.",` + lineRules + `}`); !strings.Contains(why, "a row for each rule") {
		t.Fatalf("a lead-in alone: %q", why)
	}
	// rules: [] is a taf with no tools: one row is enough.
	if _, why := call(`{"type":"notice","id":"rules","tone":"info","text":"No app: it only answers from its door.","rules":[]}`); why != "" {
		t.Fatalf("rules: []: %q", why)
	}
	// A line is still a line: markup or an empty one is refused, with what to fix.
	if _, why := call(`{"type":"notice","id":"rules","tone":"info",` + lineRules + `,"lines":[{"text":"**Adds** rows","kept":"card","tools":["append_row"]}]}`); !strings.Contains(why, "line 1: plain words on one line, no markup") {
		t.Fatalf("markup in a line: %q", why)
	}
	if _, why := call(`{"type":"notice","id":"rules","tone":"info",` + lineRules + `,"lines":[{"text":"  ","kept":"instructions"}]}`); !strings.Contains(why, "line 1: text is 1 to") {
		t.Fatalf("an empty line: %q", why)
	}
	if c, why := call(`{"type":"notice","id":"rules","tone":"info","text":"Adds at most 50 rows a day\nSkips anyone",` + lineRules + `}`); why != "" || c.Text != "Adds at most 50 rows a day\nSkips anyone" {
		t.Fatalf("the text form: %q %q", why, c.Text)
	}
}

// A taf with no tools (a door that answers mail by itself) has rules to agree
// all the same: its notice's words. Its rules are [], kept as [] when it's
// recorded, so the confirm agreeing to it names a rules notice, never nothing
// (30 Nov: an Agree under a notice with no rules named none, and the apps
// offer no Agree that names nothing). With lines, it's refused: lines go with
// rules to keep.
func TestATafWithNoToolsHasARulesNoticeToAgree(t *testing.T) {
	r, err := New().WithKeptWords(keptWordsForTest).Call(context.Background(), json.RawMessage(
		`{"type":"notice","id":"rules","tone":"info","text":"It answers each new mail by itself, at most 20 a day.","rules":[]}`))
	if err != nil || r.IsError {
		t.Fatalf("%v %s", err, r.Text)
	}
	if !strings.Contains(string(r.Component), `"rules":[]`) {
		t.Fatalf("recorded without its empty rules: %s", r.Component)
	}
	// A notice with no rules at all is recorded with none, as before.
	r, _ = New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"n","tone":"info","text":"Asking planque."}`))
	if strings.Contains(string(r.Component), `"rules"`) {
		t.Fatalf("a plain notice recorded with rules: %s", r.Component)
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en","rules":[],"lines":[{"text":"Answers each new mail","kept":"instructions"}]}`); !strings.Contains(why, "lines go on a rules notice, with its rules") {
		t.Fatalf("lines on a notice with no rules: %q", why)
	}
}

// A pay's notice writes every limit its Card will hold, a change's notice too: the owner agrees to the purchase rule by
// its words (3 Dec, run 1's Card revision: "The Card's limits don't change", with no figure, reached Agree). A limit
// of 0 is the rule's mode, said in words.
func TestAPaysNoticeWritesEachOfItsLimits(t *testing.T) {
	const payRules = `"rules":[{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
		`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":6,"over":"refuse"}]}]`
	notice := func(lines ...string) string {
		return `{"type":"notice","id":"rules","tone":"info","lang":"en",` + payRules + `,"lines":[` + strings.Join(lines, ",") + `]}`
	}
	line := func(text string) string { return `{"text":"` + text + `","kept":"card","tools":["browse_pay_k3"]}` }
	// Run 1's revision as Coach showed it: no figure at all.
	if _, why := shown(t, notice(line("The Card's limits don't change"), line("Buying asks you each time"))); !strings.Contains(why, "no Card line naming browse_pay_k3 says browse_pay_k3's limit sum(amount), 500 (call)") {
		t.Errorf("no figure: %q", why)
	}
	// One left out.
	if _, why := shown(t, notice(line("Up to €5 a purchase"), line("Up to €15 a day"))); !strings.Contains(why, "limit count, 6 (calendar_day)") {
		t.Errorf("the count left out: %q", why)
	}
	// Every one written, in any of the ways a figure is written, is shown.
	if _, why := shown(t, notice(line("Up to 5,00 € a purchase"), line("Up to €15 a day"), line("6 purchases a day"))); why != "" {
		t.Errorf("every limit written: %q", why)
	}
	// A count of 5 never writes a limit of €5: an amount is written as money, a count as a number.
	five := `"rules":[{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
		`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":5,"over":"refuse"}]}]`
	fiveNotice := func(lines ...string) string {
		return `{"type":"notice","id":"rules","tone":"info","lang":"en",` + five + `,"lines":[` + strings.Join(lines, ",") + `]}`
	}
	if _, why := shown(t, fiveNotice(line("Up to €15 a day"), line("5 purchases a day"))); !strings.Contains(why, "limit sum(amount), 500 (call), written as money") {
		t.Errorf("€5 written only by the count's 5: %q", why)
	}
	if _, why := shown(t, fiveNotice(line("Up to €5 a purchase"), line("Up to €15 a day"), line("At most €5 purchases a day"))); !strings.Contains(why, "limit count, 5 (calendar_day), written as a plain number") {
		t.Errorf("the count written only as €5: %q", why)
	}
	if _, why := shown(t, fiveNotice(line("Up to €5 a purchase"), line("Up to 15 EUR a day"), line("5 purchases a day"))); why != "" {
		t.Errorf("€5 and 5 purchases, each as itself: %q", why)
	}
	// A limit is written on a Card line naming the pay, never only on another tool's line or the instructions'.
	other := `{"text":"6 purchases a day","kept":"card","tools":["browse_open_k3"]}`
	twoTools := strings.Replace(payRules, `]}]`, `]},{"tool":"browse_open_k3","over":"refuse"}]`, 1)
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+twoTools+`,"lines":[`+line("Up to €5 a purchase")+`,`+line("Up to €15 a day")+`,`+other+`]}`); !strings.Contains(why, "no Card line naming browse_pay_k3 says browse_pay_k3's limit count, 6") {
		t.Errorf("the count on another tool's line: %q", why)
	}
	// A count of 0 is said in words.
	zero := `"rules":[{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":0}]}]`
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+zero+`,"lines":[`+line("Every purchase asks you, up to €5 each")+`]}`); why != "" {
		t.Errorf("a count of 0: %q", why)
	}
}

// A pay's rule carries the delivery address its Card's purchase rule will (KIFF's deliver_to), and the notice writes it
// as the owner gave it: its numbers are the address's, not figures no rule carries. Run 1's revision, with the address.
func TestAPaysRuleCarriesItsDeliveryAddress(t *testing.T) {
	if s := string(New().Spec().InputSchema); !strings.Contains(s, `"deliver_to":{"type":"object"`) || !json.Valid([]byte(s)) {
		t.Fatal("the rules' schema doesn't offer deliver_to")
	}
	const lyon = `"deliver_to":{"line1":"12 rue des Lilas","postal_code":"69003","city":"Lyon","country":"FR"}`
	rules := func(addr string) string {
		return `"rules":[{"tool":"browse_pay_k3","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
			`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":6,"over":"refuse"}]` + addr + `}]`
	}
	line := func(text string) string { return `{"text":"` + text + `","kept":"card","tools":["browse_pay_k3"]}` }
	lines := `"lines":[` + strings.Join([]string{line("Buying asks you each time"), line("Up to €5 a purchase"), line("Up to €15 a day"),
		line("6 purchases a day"), line("Only stationery shops"), line("Delivered only to 12 rue des Lilas, 69003 Lyon, France")}, ",") + `]`
	c, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+lyon)+`,`+lines+`}`)
	if why != "" || !strings.Contains(c.Text, "Delivered only to 12 rue des Lilas, 69003 Lyon, France") {
		t.Fatalf("run 1's revision with its address: %q %q", why, c.Text)
	}
	// Without the address in the rule, its numbers are figures no rule carries.
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules("")+`,`+lines+`}`); !strings.Contains(why, "the notice says 12, but no rule carries it") {
		t.Errorf("the address only in words: %q", why)
	}
	// The notice writes the address as given, and its numbers are cut before any figure is read; each of these was
	// shown before.
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"an address never written": {[]string{line("Up to €5 a purchase"), line("Up to €15 a day"), line("6 purchases a day"), line("Delivered to your address in Lyon, France")},
			`its line1, "12 rue des Lilas", isn't in the words`},
		"another address": {[]string{line("Up to €5 a purchase"), line("Up to €15 a day"), line("6 purchases a day"), line("Delivered only to 12 avenue Foch, 69003 Lyon")},
			`its line1, "12 rue des Lilas", isn't in the words`},
		"a false figure equal to the street's": {[]string{line("Up to €5 a purchase"), line("Up to €15 a day"), line("6 purchases a day"), line("At most 12 purchases an hour"),
			line("Delivered only to 12 rue des Lilas, 69003 Lyon")}, "the notice says 12, but no rule carries it"},
		"a wrong limit the street holds": {[]string{line("Up to €12 a purchase"), line("Up to €15 a day"), line("6 purchases a day"), line("Delivered only to 12 rue des Lilas, 69003 Lyon")},
			"the notice says 12, but no rule carries it"},
	} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+lyon)+`,"lines":[`+strings.Join(tc.lines, ",")+`]}`); !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, want %q", name, why, tc.want)
		}
	}
	// A figure is held only by a limit of its own unit, and a second address's number by nothing.
	for _, extra := range []string{"At most 5 purchases an hour", "At most 15 purchases an hour", "At most €6 an hour", "Or to 5 rue Foch, Lyon"} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+lyon)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
			line("6 purchases a day"), line("Delivered only to 12 rue des Lilas, 69003 Lyon"), line(extra)}, ",")+`]}`); !strings.Contains(why, "but no rule carries it") {
			t.Errorf("%s: %q", extra, why)
		}
	}
	// A field is its own words: never inside a longer word or number.
	for _, where := range []string{"Delivered only to 12 rue des Lilas, 69003 Lyonnes", "Delivered only to 112 rue des Lilas, 69003 Lyon", "Delivered only to 12 rue des Lilas, 690031 Lyon"} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+lyon)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
			line("6 purchases a day"), line(where)}, ",")+`]}`); !strings.Contains(why, "isn't in the words of a line naming browse_pay_k3") {
			t.Errorf("%s: %q", where, why)
		}
	}
	// A postcode that's an ordinary figure: cut only on the line that writes the address, so the same number elsewhere is a
	// figure like any other.
	sydney := `"deliver_to":{"line1":"1 George Street","postal_code":"2000","city":"Sydney","country":"AU"}`
	for _, extra := range []string{"Up to €2000 a week", "At most 2000 purchases a month"} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+sydney)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
			line("6 purchases a day"), line("Delivered only to 1 George Street, 2000 Sydney"), line(extra)}, ",")+`]}`); !strings.Contains(why, "the notice says 2000, but no rule carries it") {
			t.Errorf("%s: %q", extra, why)
		}
	}
	// On the address's own line too: each field is cut once, where the address writes it.
	for _, tail := range []string{", and at most 2000 purchases a month", ", up to 2000 EUR a week", ", up to EUR 2000 a week", ", up to €2000 a week"} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+sydney)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
			line("6 purchases a day"), line("Delivered only to 1 George Street, 2000 Sydney" + tail)}, ",")+`]}`); !strings.Contains(why, "the notice says 2000, but no rule carries it") {
			t.Errorf("%s: %q", tail, why)
		}
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+sydney)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
		line("6 purchases a day"), line("Delivered only to 1 George Street, 2000 Sydney")}, ",")+`]}`); why != "" {
		t.Errorf("Sydney, written right: %q", why)
	}
	// A limit never written, with a number of the street standing in for it: 6 rue des Lilas, and no 6 a day.
	six := strings.Replace(lyon, "12 rue", "6 rue", 1)
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+six)+`,"lines":[`+strings.Join([]string{line("Up to €5 a purchase"), line("Up to €15 a day"),
		line("Delivered only to 6 rue des Lilas, 69003 Lyon")}, ",")+`]}`); !strings.Contains(why, "limit count, 6 (calendar_day)") {
		t.Errorf("the street's 6 for 6 a day: %q", why)
	}
	// Its case and spaces as the notice writes them, its name and second line too when given.
	named := `"deliver_to":{"name":"Atelier Rae","line1":"12 rue des Lilas","line2":"Bât. B","postal_code":"69003","city":"Lyon","country":"FR"}`
	full := []string{line("Up to €5 a purchase"), line("Up to €15 a day"), line("6 purchases a day")}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+named)+`,"lines":[`+strings.Join(append(full, line("Delivered only to Atelier Rae, 12 Rue des  Lilas, Bât. B, 69003 LYON")), ",")+`]}`); why != "" {
		t.Errorf("the full address, its case and spaces as written: %q", why)
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+rules(","+named)+`,"lines":[`+strings.Join(append(full, line("Delivered only to 12 rue des Lilas, 69003 Lyon")), ",")+`]}`); !strings.Contains(why, `its line2, "Bât. B"`) {
		t.Errorf("its second line left out: %q", why)
	}
	for name, tc := range map[string]struct{ rules, want string }{
		"no postcode":      {rules(`,"deliver_to":{"line1":"12 rue des Lilas","city":"Lyon","country":"FR"}`), "deliver_to.postal_code is required"},
		"a country's name": {rules(`,"deliver_to":{"line1":"12 rue des Lilas","postal_code":"69003","city":"Lyon","country":"France"}`), "two-letter code"},
		"on another tool":  {`"rules":[{"tool":"browse_open_k3","over":"refuse",` + lyon + `}]`, "a checkout pay's (browse_pay) only"},
		"two lines in one": {rules(`,"deliver_to":{"line1":"12 rue des Lilas\nBât. B","postal_code":"69003","city":"Lyon","country":"FR"}`), "deliver_to.line1 is one line"},
	} {
		if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+tc.rules+`,"lines":[`+line("x")+`]}`); !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, want %q", name, why, tc.want)
		}
	}
}

// show's description offers a rules notice's lines only when its schema does: told to send lines its schema didn't
// offer, a Coach sent a lead-in beside them (5 Dec).
func TestTheDescriptionOffersLinesOnlyWithKeptWords(t *testing.T) {
	plain := New().Spec().Description
	if strings.Contains(plain, "lines:[") || !strings.Contains(plain, "a row for each rule") {
		t.Fatalf("no kept words: %q", plain)
	}
	kept := New().WithKeptWords(KeptWords{"en": {KeptConnection: "(the connection keeps it)", KeptKIFF: "(KIFF adds it)", KeptInstructions: "(in its instructions)"}}).Spec().Description
	if !strings.Contains(kept, "lines:[{text, kept, tools?, what?}]} with no text") {
		t.Fatalf("kept words: %q", kept)
	}
}

// With kept words too, each rule gets its own row: one card line naming both tools is one row for two rules, refused
// with what to fix, so no Agree comes under a rule without its row.
func TestKeptLinesGiveEachRuleARow(t *testing.T) {
	_, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+lineRules+`,"lines":[{"text":"Adds and reads rows","kept":"card","tools":["append_row","read_rows"]}]}`)
	if !strings.Contains(why, "a row for each rule") {
		t.Fatalf("one line for two rules: %q", why)
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"en",`+lineRules+`,"lines":[{"text":"Adds at most 50 rows a day","kept":"card","tools":["append_row"]},{"text":"Reads rows","kept":"card","tools":["read_rows"]}]}`); why != "" {
		t.Fatalf("a line a rule: %q", why)
	}
}
