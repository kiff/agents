package show

import (
	"encoding/json"
	"strings"
	"testing"
)

// A checkout pay's rule holds every answer its Card is built from: the
// currency the owner gave, with no sum limit, and the kinds of shop, as the
// merchant category names KIFF's purchase rule holds.
func TestACheckoutPaysRuleCarriesItsCurrencyAndCategories(t *testing.T) {
	notice := func(rule string) json.RawMessage {
		return json.RawMessage(`{"type":"notice","id":"rules","tone":"info","rules":[` + rule + `]}`)
	}
	pay := `{"tool":"browse_pay_k3","over":"ask","currency":"EUR","categories":["stationery_stores_office_and_school_supply_stores","book_stores"],"ways":["shop_page"],"line":"Buys stationery and office supplies, each asked first"}`
	c, err := Parse(notice(pay))
	if err != nil {
		t.Fatalf("a pay's currency and categories: %v", err)
	}
	if r := c.Rules[0]; r.Currency != "EUR" || len(r.Categories) != 2 || r.Categories[1] != "book_stores" {
		t.Fatalf("kept: %+v", r)
	}
	for name, tc := range map[string]struct{ rule, says string }{
		"categories on another tool":        {`{"tool":"refund_charge","over":"ask","categories":["book_stores"],"line":"Refunds, each asked first"}`, "a checkout pay's (browse_pay) only"},
		"a currency with no sum, not a pay": {`{"tool":"refund_charge","over":"ask","currency":"EUR","line":"Refunds, each asked first"}`, "or a checkout pay's"},
		"no category":                       {`{"tool":"browse_pay_k3","over":"ask","categories":[],"line":"Buys, each asked first"}`, "at least one"},
		"21 categories":                     {`{"tool":"browse_pay_k3","over":"ask","categories":["a1","a2","a3","a4","a5","a6","a7","a8","a9","a10","a11","a12","a13","a14","a15","a16","a17","a18","a19","a20","a21"],"line":"Buys, each asked first"}`, "at most 20"},
		"a category twice":                  {`{"tool":"browse_pay_k3","over":"ask","categories":["book_stores","book_stores"],"line":"Buys books, each asked first"}`, "once"},
		"the owner's words, not a name":     {`{"tool":"browse_pay_k3","over":"ask","categories":["office supplies"],"line":"Buys office supplies, each asked first"}`, "merchant category's name"},
	} {
		if _, err := Parse(notice(tc.rule)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
