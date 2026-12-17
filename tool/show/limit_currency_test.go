package show

import (
	"encoding/json"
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
