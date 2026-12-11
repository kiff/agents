package cases_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/eval/cases"
)

// Every Eval case's Card opens, on its own grant, the irreversible class of
// each write its tools make, with a count on that Card; its reads open
// nothing. A write no review proves is closed until its Card opens it, and a
// Card that leaves the opening to KIFF is refused at the draft (KIFF fills
// it, and the draft never read what it filled), so the case never runs.
func TestEveryCasesCardOpensItsWrites(t *testing.T) {
	const pre = "t1234"
	// Each case's Cards, and which of its tools write: from the tools'
	// own read-only marks or the profile's kinds, never from their names.
	deskWrites := map[string]bool{}
	for _, tool := range cases.DeskTools(pre) {
		ro, _ := tool["read_only"].(bool)
		deskWrites[tool["name"].(string)] = !ro
	}
	waitsWrites := map[string]bool{}
	var profile struct {
		Operations []struct{ Tool, Kind string }
	}
	if err := json.Unmarshal(cases.WaitsProfile(pre), &profile); err != nil {
		t.Fatal(err)
	}
	for _, op := range profile.Operations {
		waitsWrites[op.Tool] = op.Kind == "write"
	}
	for name, c := range map[string]struct {
		cards  []map[string]any
		writes map[string]bool
	}{
		"tickets": {cases.DeskCards(pre), deskWrites},
		"waits":   {cases.WaitsCards(pre), waitsWrites},
	} {
		granted := 0
		for _, card := range c.cards {
			b, _ := json.Marshal(card["aggregates"])
			counts := strings.Contains(string(b), `"quantity":"count"`)
			for _, g := range card["grants"].([]map[string]any) {
				action := g["action"].(string)
				write, known := c.writes[action]
				if !known {
					t.Errorf("%s: %s is no tool of the case's", name, action)
					continue
				}
				granted++
				opens, _ := json.Marshal(g["opens"])
				if write && (string(opens) != `[{"class":"irreversible"}]` || !counts) {
					t.Errorf("%s: the write %s opens %s on a Card counting %v", name, action, opens, counts)
				}
				if !write && g["opens"] != nil {
					t.Errorf("%s: the read %s opens %s", name, action, opens)
				}
			}
		}
		if granted == 0 {
			t.Errorf("%s: its Cards grant nothing", name)
		}
	}
}
