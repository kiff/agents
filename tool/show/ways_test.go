package show

import (
	"encoding/json"
	"strings"
	"testing"
)

// Try 5 (15 Dec): tafs cloud signs no paying Card whose agreed rule doesn't say how the owner pays, so a pay's rule
// carries the ways the owner picked, in their order, as its Card's purchase rule will (KIFF's ways). Without the field
// here the notice was refused as an unknown field, and the owner's answer had nowhere to go.
func TestAPaysRuleCarriesTheWaysTheOwnerPicked(t *testing.T) {
	if s := string(New().Spec().InputSchema); !strings.Contains(s, `"ways":{"type":"array"`) || !json.Valid([]byte(s)) {
		t.Fatal("the rules' schema doesn't offer ways")
	}
	rules := func(tool, ways string) string {
		return `"rules":[{"tool":"` + tool + `","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":500,"over":"refuse"},` +
			`{"quantity":"sum(amount)","window":"calendar_day","limit":1500,"over":"refuse"},{"quantity":"count","window":"calendar_day","limit":6,"over":"refuse"}]` + ways + `}]`
	}
	line := func(text string) string { return `{"text":"` + text + `","kept":"card","tools":["browse_pay_k3"]}` }
	lines := `"lines":[` + strings.Join([]string{line("Buying asks you each time"), line("Up to €5 a purchase"), line("Up to €15 a day"),
		line("6 purchases a day"), line("Pays through the shop's own system, or on its page")}, ",") + `]`
	notice := func(r string) string {
		return `{"type":"notice","id":"rules","tone":"info","lang":"en",` + r + `,` + lines + `}`
	}
	for _, ways := range []string{`["shop_system","card_on_page"]`, `["chrome_ready"]`, `["shop_page","shop_system","card_on_page","chrome_ready"]`} {
		if _, why := shown(t, notice(rules("browse_pay_k3", `,"ways":`+ways))); why != "" {
			t.Errorf("the ways %s: %q", ways, why)
		}
	}
	// A pay's rule without ways is shown as before: tafs cloud's approval check is what asks for them.
	if _, why := shown(t, notice(rules("browse_pay_k3", ""))); why != "" {
		t.Errorf("no ways: %q", why)
	}
	for name, tc := range map[string]struct{ rules, want string }{
		"on another tool":  {`"rules":[{"tool":"browse_open_k3","over":"refuse","ways":["shop_system"]}]`, "ways are a checkout pay's (browse_pay) only"},
		"a way not known":  {rules("browse_pay_k3", `,"ways":["shop_system","card"]`), "a way is shop_system, card_on_page, chrome_ready or shop_page"},
		"a way twice":      {rules("browse_pay_k3", `,"ways":["shop_system","shop_system"]`), "each way once"},
		"none":             {rules("browse_pay_k3", `,"ways":[]`), "at least one way"},
		"not in its words": {rules("browse_pay_k3", `,"ways":["Shop_System"]`), "a way is shop_system, card_on_page, chrome_ready or shop_page"},
	} {
		if _, why := shown(t, notice(tc.rules)); !strings.Contains(why, tc.want) {
			t.Errorf("%s: %q, want %q", name, why, tc.want)
		}
	}
}
