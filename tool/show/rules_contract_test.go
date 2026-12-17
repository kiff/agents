package show

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The rules notice's shape is published for tafs cloud (testdata/rules-notice.json),
// which pins it and checks its own reader against it: every limit, window and
// pattern here is the one show refuses past, so a change to either breaks a test,
// not an owner's approval.
func TestTheRulesNoticeContractIsShowsOwnShape(t *testing.T) {
	raw, err := os.ReadFile("testdata/rules-notice.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		MaxRules      int      `json:"max_rules"`
		MaxRuleLimits int      `json:"max_rule_limits"`
		MaxRuleTool   int      `json:"max_rule_tool"`
		MaxRuleTitle  int      `json:"max_rule_title"`
		MaxRuleLimit  int64    `json:"max_rule_limit"`
		Agree         string   `json:"agree"`
		Overs         []string `json:"overs"`
		RuleWindows   []string `json:"rule_windows"`
		PerWindows    []string `json:"per_windows"`
		Quantity      string   `json:"quantity"`
		Per           string   `json:"per"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if c.MaxRules != MaxRules || c.MaxRuleLimits != MaxRuleLimits || c.MaxRuleTool != MaxRuleTool || c.MaxRuleTitle != MaxRuleTitle || c.MaxRuleLimit != MaxRuleLimit || c.Agree != Agree {
		t.Errorf("the contract's limits: %+v", c)
	}
	for name, pair := range map[string][2][]string{"overs": {c.Overs, overs}, "rule_windows": {c.RuleWindows, ruleWindows}, "per_windows": {c.PerWindows, perWindows}} {
		if !slices.Equal(pair[0], pair[1]) {
			t.Errorf("%s: the contract has %v, show takes %v", name, pair[0], pair[1])
		}
	}
	if c.Per != perPattern.String() {
		t.Errorf("per: the contract has %q, show takes %q", c.Per, perPattern.String())
	}
	// The quantity is count, or show's sum pattern: the contract's one pattern
	// takes exactly what those two take.
	q := regexp.MustCompile(c.Quantity)
	for _, s := range []string{"count", "sum(amount)", "sum(params.amount)", "sum()", "sum(a b)", "Count", "max(amount)", "count ", "sum(" + strings.Repeat("a", 64) + ")", "sum(" + strings.Repeat("a", 65) + ")"} {
		if want := s == "count" || sumPattern.MatchString(s); q.MatchString(s) != want {
			t.Errorf("quantity %q: the contract says %v, show %v", s, q.MatchString(s), want)
		}
	}
}
