package show

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A money rule's currency put on one of its limits is refused with where it
// goes, so one retry fixes it (Setup Eval 50168392323); on its rule, it parses.
func TestALimitsCurrencyIsSentToItsRule(t *testing.T) {
	onLimit := `{"type":"notice","id":"rules","tone":"info","rules":[{"tool":"refund_payment","over":"ask","limits":[{"quantity":"sum(amount)","window":"calendar_day","limit":5000,"currency":"EUR"}]}]}`
	_, err := Parse(json.RawMessage(onLimit))
	if err == nil || !strings.Contains(err.Error(), `put "currency" on its rule`) {
		t.Fatalf("currency on a limit: %v", err)
	}
	onRule := `{"type":"notice","id":"rules","tone":"info","rules":[{"tool":"refund_payment","over":"ask","currency":"EUR","limits":[{"quantity":"sum(amount)","window":"calendar_day","limit":5000}],"line":"Refunds up to 50 EUR a day, each asked first"}]}`
	if _, err := Parse(json.RawMessage(onRule)); err != nil {
		t.Fatalf("currency on its rule: %v", err)
	}
	// Any other unknown field keeps the decoder's own words.
	other := `{"type":"notice","id":"rules","tone":"info","rules":[{"tool":"refund_payment","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":5,"cap":1}]}]}`
	if _, err := Parse(json.RawMessage(other)); err == nil || strings.Contains(err.Error(), "currency") {
		t.Fatalf("another unknown field: %v", err)
	}
}

// A currency anywhere else a rule's would go, the notice itself, one of its
// lines or a rule's delivery address, is refused with the same hint, naming
// where it sat (Setup Eval 50259639093: four rounds of the decoder's bare
// "unknown field currency", never moved); and the notice moved to its rule
// parses with its lines.
func TestACurrencyAnywhereButItsRuleIsSentToItsRule(t *testing.T) {
	rule := `{"tool":"refund_payment","over":"ask","limits":[{"quantity":"sum(amount)","window":"calendar_day","limit":5000}]%s}`
	notice := func(top, ruleExtra, lines string) string {
		return `{"type":"notice","id":"rules","tone":"info"` + top + `,"rules":[` + fmt.Sprintf(rule, ruleExtra) + `]` + lines + `}`
	}
	for _, c := range []struct{ name, input, where string }{
		{"on the notice", notice(`,"currency":"EUR"`, "", ""), "the notice"},
		{"on a line", notice("", "", `,"lines":[{"text":"Refunds up to 50 EUR a day","kept":"card","tools":["refund_payment"],"currency":"EUR"}]`), "a line"},
		{"on a delivery address", notice("", `,"deliver_to":{"line1":"1 rue A","postal_code":"75001","city":"Paris","country":"FR","currency":"EUR"}`, ""), "a delivery address"},
	} {
		_, err := Parse(json.RawMessage(c.input))
		if err == nil || !strings.HasPrefix(err.Error(), c.where+` takes no currency: put "currency" on its rule, beside "tool"`) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	moved := notice("", `,"currency":"EUR"`, `,"lines":[{"text":"Refunds up to 50 EUR a day, each asked first","kept":"card","tools":["refund_payment"]}]`)
	if _, err := Parse(json.RawMessage(moved)); err != nil {
		t.Fatalf("currency on its rule, with lines: %v", err)
	}
	// A stray shape in one place never hides a currency in another: lines
	// that aren't a list, beside a limit's currency.
	stray := `{"type":"notice","id":"rules","tone":"info","lines":"Refunds","rules":[{"tool":"refund_payment","over":"ask","limits":[{"quantity":"sum(amount)","window":"calendar_day","limit":5000,"currency":"EUR"}]}]}`
	if _, err := Parse(json.RawMessage(stray)); err == nil || !strings.HasPrefix(err.Error(), "a limit takes no currency") {
		t.Fatalf("a stray shape beside a limit's currency: %v", err)
	}
	// A card with no rules gets the decoder's own words: there's no rule to send it to.
	onConfirm := `{"type":"confirm","id":"c1","text":"Agree?","agrees":"rules","currency":"EUR"}`
	if _, err := Parse(json.RawMessage(onConfirm)); err == nil || strings.Contains(err.Error(), "on its rule") {
		t.Fatalf("a currency on a confirm: %v", err)
	}
	plain := `{"type":"notice","id":"n1","tone":"info","text":"Asking.","currency":"EUR"}`
	if _, err := Parse(json.RawMessage(plain)); err == nil || strings.Contains(err.Error(), "on its rule") {
		t.Fatalf("a currency on a notice with no rules: %v", err)
	}
}
