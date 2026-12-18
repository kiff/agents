package drafts

import (
	"encoding/json"
	"testing"
)

// A money opening's within, which KIFF's Card carries and tafs cloud's check
// prescribes, is read as KIFF takes it, never refused as an unknown field
// (Setup Eval 50192221996: Coach couldn't send the Cards it was told to).
func TestAMoneyOpeningsWithinIsACardField(t *testing.T) {
	raw := json.RawMessage(`[{"id":"refunds-create_refund-held","grants":[{"action":"create_refund","opens":[{"class":"money","within":true}],"per_action_max":[{"quantity":"sum(amount)","max":500}]}],"aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}],"on_exceed":"owner"}]`)
	cards, why := cardsOf(raw)
	if why != "" {
		t.Fatalf("refused: %s", why)
	}
	if len(cards) != 1 || len(cards[0].Grants) != 1 || len(cards[0].Grants[0].Opens) != 1 || !cards[0].Grants[0].Opens[0].Within {
		t.Fatalf("within not kept: %+v", cards)
	}
	// What's sent to KIFF carries it.
	out, _ := json.Marshal(cards[0].Grants[0].Opens[0])
	if string(out) != `{"class":"money","within":true}` {
		t.Fatalf("sent as %s", out)
	}
}
