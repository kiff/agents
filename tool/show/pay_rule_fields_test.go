package show

import (
	"encoding/json"
	"strings"
	"testing"
)

// A checkout pay's rule carries the currency the owner gave, with no sum limit.
func TestACheckoutPaysRuleCarriesItsCurrency(t *testing.T) {
	notice := func(rule string) json.RawMessage {
		return json.RawMessage(`{"type":"notice","id":"rules","tone":"info","rules":[` + rule + `]}`)
	}
	pay := `{"tool":"browse_pay_k3","over":"ask","currency":"EUR","ways":["shop_page"],"line":"Buys stationery and office supplies, each asked first"}`
	c, err := Parse(notice(pay))
	if err != nil {
		t.Fatalf("a pay's currency: %v", err)
	}
	if r := c.Rules[0]; r.Currency != "EUR" {
		t.Fatalf("kept: %+v", r)
	}
	for name, tc := range map[string]struct{ rule, says string }{
		"a currency with no sum, not a pay": {`{"tool":"refund_charge","over":"ask","currency":"EUR","line":"Refunds, each asked first"}`, "or a checkout pay's"},
	} {
		if _, err := Parse(notice(tc.rule)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
