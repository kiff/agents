package show

import (
	"encoding/json"
	"strings"
	"testing"
)

// A checkout pay's rule carries the currency the owner gave, with no sum limit.
func TestACheckoutPaysRuleCarriesItsCurrency(t *testing.T) {
	notice := func(rule string) json.RawMessage {
		return json.RawMessage(`{"type":"notice","id":"rules","tone":"info","text":"Buys what the office runs out of","rules":[` + rule + `]}`)
	}
	pay := `{"tool":"browse_pay_k3","over":"ask","currency":"EUR","ways":["shop_page"]}`
	c, err := Parse(notice(pay))
	if err != nil {
		t.Fatalf("a pay's currency: %v", err)
	}
	if r := c.Rules[0]; r.Currency != "EUR" {
		t.Fatalf("kept: %+v", r)
	}
	for name, tc := range map[string]struct{ rule, says string }{
		"a currency with no sum, not a pay": {`{"tool":"refund_charge","over":"ask","currency":"EUR"}`, "or a checkout pay's"},
	} {
		if _, err := Parse(notice(tc.rule)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Invariant: rules shown for a purchase say that it asks, for as long as KIFF pays none its owner didn't approve
// Category: truth
// Attack: "buy by yourself up to €30" is agreed as a rule, and no Card can then hold it
// Refused: the notice, with what to write in its place; one where the rule or any figure asks is shown, its ceiling with it
func TestAPurchasesRuleAsksEachTime(t *testing.T) {
	shows := func(rule string) string {
		_, err := Parse(json.RawMessage(`{"type":"notice","id":"rules","tone":"info","text":"Buys paper","rules":[` + rule + `]}`))
		if err != nil {
			return err.Error()
		}
		return ""
	}
	limit := func(over string) string {
		return `"limits":[{"quantity":"sum(amount)","window":"call","limit":3000` + over + `}]`
	}
	for name, rule := range map[string]string{
		"nothing asks":              `{"tool":"browse_pay_k3","over":"refuse"}`,
		"alone up to 30, then none": `{"tool":"browse_pay","over":"refuse",` + limit("") + `}`,
		"however it's written":      `{"tool":" Browse_Pay_K3","over":"refuse",` + limit(`,"over":"refuse"`) + `}`,
	} {
		if why := shows(rule); !strings.Contains(why, "every purchase asks the owner") || !strings.Contains(why, "isn't there yet") {
			t.Errorf("%s: %q", name, why)
		}
	}
	for name, rule := range map[string]string{
		"the rule asks, never over 30": `{"tool":"browse_pay_k3","over":"ask",` + limit(`,"over":"refuse"`) + `}`,
		"asks above 30":                `{"tool":"browse_pay_k3","over":"refuse",` + limit(`,"over":"ask"`) + `}`,
		"another tool that runs":       `{"tool":"create_event","over":"refuse"}`,
	} {
		if why := shows(rule); why != "" {
			t.Errorf("%s: %q", name, why)
		}
	}
}
