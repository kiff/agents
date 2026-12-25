package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// shown is what show drew for input, or why it refused it.
func shown(t *testing.T, input string) (Component, string) {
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

// A rules notice says the job, whatever numbers stand in it, and carries its rules as data. An invoice's number, a year or a
// street was once taken for a limit nobody had set (23 Dec: "Invoice 2026-117"), since the limits were looked for in the
// words. They're KIFF's lines now, on the approval, so nothing here reads the words, a pay's least of all.
func TestARulesNoticeSaysTheJobInTheOwnersWords(t *testing.T) {
	const job = "Findet die Mail „Invoice 2026-117“ und sagt dir, wie die Datei heißt."
	for name, rules := range map[string]string{
		"a look, with no limit": `{"tool":"query_emails","over":"refuse"}`,
		"a pay and its address": `{"tool":"browse_pay_k3","over":"ask","currency":"EUR","ways":["shop_page"],"limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"}],` +
			`"deliver_to":{"line1":"12 rue des Lilas","postal_code":"75011","city":"Paris","country":"FR"}}`,
		"two rules, one line":           `{"tool":"query_emails","over":"refuse"},{"tool":"add_row","over":"ask"}`,
		"none, for a taf with no tools": ``,
	} {
		c, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"de","text":"`+job+`","rules":[`+rules+`]}`)
		if why != "" || c.Text != job || c.Lang != "de" {
			t.Errorf("%s: %q, drawn %q in %q", name, why, c.Text, c.Lang)
		}
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","rules":[{"tool":"query_emails","over":"refuse"}]}`); !strings.Contains(why, "text") {
		t.Errorf("a notice that says no job: %q", why)
	}
	if _, why := shown(t, `{"type":"notice","id":"rules","tone":"info","lang":"German","text":"Reads mail","rules":[]}`); !strings.Contains(why, "a tafs language code") {
		t.Errorf("a language that's no code: %q", why)
	}
}

// Rules' words in the notice are refused, with what to send in their place: a chat that showed them so before may do it again.
func TestARulesNoticeCarriesNoLines(t *testing.T) {
	for name, input := range map[string]string{
		"on a rule":     `{"type":"notice","id":"rules","tone":"info","text":"Reads mail","rules":[{"tool":"query_emails","over":"refuse","line":"Reads your mail"}]}`,
		"on the notice": `{"type":"notice","id":"rules","tone":"info","lines":[{"text":"Reads your mail","kept":"card"}],"rules":[{"tool":"query_emails","over":"refuse"}]}`,
	} {
		if _, why := shown(t, input); !strings.Contains(why, "leave out line and lines, and say in text what the taf will do") {
			t.Errorf("%s: %q", name, why)
		}
	}
	spec := New().Spec()
	if s := string(spec.InputSchema); !json.Valid(spec.InputSchema) || strings.Contains(s, `"line":`) || strings.Contains(s, `"lines":`) {
		t.Error("show still offers the rules' lines")
	}
	for _, says := range []string{"text says in a sentence or two what the taf will do", "each limit are KIFF's lines, which the owner reads on the approval after it, so the text gives none of them"} {
		if !strings.Contains(spec.Description, says) {
			t.Errorf("show doesn't say %q", says)
		}
	}
}

// An Agree that already waits on somebody's screen is still read, and answered: only a new one isn't shown.
func TestAnAgreeAlreadyShownIsStillRead(t *testing.T) {
	const waiting = `{"type":"confirm","id":"c1","text":"Agree to these rules?","options":[{"value":"agree","label":"Agree"},{"value":"change","label":"Change something"}],"agrees":"rules"}`
	if c, err := Parse(json.RawMessage(waiting)); err != nil || c.Agrees != "rules" {
		t.Fatalf("one that waits: %v, %+v", err, c)
	}
	if _, why := shown(t, waiting); why != agreesNoMore {
		t.Errorf("a new one: %q", why)
	}
}

// A rules notice says what its taf is for, and it's kept as it was said; any other card, and a notice with no rules, says none.
func TestARulesNoticeSaysTheJob(t *testing.T) {
	c, err := Parse(json.RawMessage(`{"type":"notice","id":"n","tone":"info","text":"It follows up","rules":[],"job":"follow up on a customer's late deliveries"}`))
	if err != nil || c.Job != "follow up on a customer's late deliveries" {
		t.Errorf("%q %v", c.Job, err)
	}
	for _, bad := range []string{`{"type":"notice","id":"n","tone":"info","text":"Hello","job":"late deliveries"}`, `{"type":"confirm","id":"c","text":"Go?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}],"job":"late deliveries"}`} {
		if _, err := Parse(json.RawMessage(bad)); err == nil || !strings.Contains(err.Error(), "job") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
