package drafts_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// Each figure that KIFF put on no Card, as KIFF's own code answers it (testdata/kiff-on-no-card.json): the model hears of it
// before any approval, and whether it goes from the notice or counts once its rule is mended. Where every figure is on the Card
// nothing is said of any. The notice so mended has its approval.
func TestAFigureOnNoCardIsSaidBeforeAnyApproval(t *testing.T) {
	b, err := os.ReadFile("testdata/kiff-on-no-card.json")
	if err != nil {
		t.Fatal(err)
	}
	var kiff struct {
		Cases []struct {
			Case string          `json:"case"`
			Asks json.RawMessage `json:"asks_anyway"`
			Off  json.RawMessage `json:"on_no_card"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &kiff); err != nil {
		t.Fatal(err)
	}
	const (
		each, week = ": sum(total), window each", "; sum(total), window rolling_7d"
		goes       = "A rule that says each_call asks shows none of them: take each out"
		stays      = "A rule that you mend as said above, so that its tool runs, keeps them"
	)
	want := map[string]string{
		"KIFF pays no purchase alone here":    "\n- pay" + each + week + "\n",
		"the total is missing":                "\n- pay" + each + "\n",
		"one figure refuses":                  "\n- pay" + each + week + "\n",
		"its owner wants each purchase asked": "\n- pay" + each + week + "\n",
		"up to a figure, inside a total":      "",
		"a look that KIFF always asks about":  "\n- read_charge: count, window calendar_day\n",
	}
	if len(kiff.Cases) != len(want) {
		t.Fatalf("%d cases, want %d", len(kiff.Cases), len(want))
	}
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Shop", Title: "Shop", Status: "connected",
		Tools: []tool.GrantTool{{Tool: "pay", Name: "pay"}, {Tool: "read_charge", Name: "read_charge"}}}}}
	const draft = `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x"`
	for _, c := range kiff.Cases {
		t.Run(c.Case, func(t *testing.T) {
			said, ok := want[c.Case]
			if !ok {
				t.Fatal("nobody says what is heard of it")
			}
			tl, _ := kiffSays(t, shop, 201, draft+`,"asks_anyway":`+string(c.Asks)+`,"on_no_card":`+string(c.Off)+`}`)
			r, err := tl.Call(answers(`[{"tool":"pay","each_call":"runs"},{"tool":"read_charge","each_call":"runs"}]`), json.RawMessage(submitNotice))
			if err != nil || r.IsError {
				t.Fatalf("%+v %v", r, err)
			}
			if said == "" {
				if strings.Contains(r.Text, "on no Card") || !strings.Contains(r.Text, "approval {") {
					t.Errorf("every figure is on the Card: %s", r.Text)
				}
				return
			}
			if strings.Contains(r.Text, "approval {") || !strings.Contains(r.Text, "Show no approval yet.") || !strings.Contains(r.Text, `show notice "rules-1" again`) {
				t.Errorf("an approval before the notice says it: %s", r.Text)
			}
			if !strings.Contains(r.Text, said) || !strings.Contains(r.Text, goes) || !strings.Contains(r.Text, stays) {
				t.Errorf("want %q and what becomes of it: %s", said, r.Text)
			}
			// Said to run, and it asks: KIFF's reason. Said to ask by its owner: no word that it surprises them.
			if surprised := strings.Contains(r.Text, "though the notice says that they run"); surprised != (string(c.Asks) != "null") {
				t.Errorf("KIFF's reason said: %v, asks_anyway %s: %s", surprised, c.Asks, r.Text)
			}
			mended, _ := kiffSays(t, shop, 201, draft+`}`)
			if r, err := mended.Call(answers(`[{"tool":"pay","each_call":"asks"},{"tool":"read_charge","each_call":"asks"}]`, r.Text), json.RawMessage(submitNotice)); err != nil || r.IsError || !strings.Contains(r.Text, "approval {") {
				t.Errorf("mended as it was told, no way on: %s %v", r.Text, err)
			}
		})
	}
}
