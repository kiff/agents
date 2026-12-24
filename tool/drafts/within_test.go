package drafts

import (
	"encoding/json"
	"strings"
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

// The tool says which openings are the model's to write: KIFF fills none of
// them, and refuses every call of a class nobody opened, or asks at each one
// where a money opening doesn't say within.
func TestTheDraftsToolSaysWhichOpeningsToWrite(t *testing.T) {
	said := string((&Tool{}).Spec().InputSchema)
	for _, w := range []string{
		`without it KIFF refuses every call of that class`,
		`[{class: \"money\", within: true}] where its agreed rule has figures, so a call inside them runs by itself`,
		`[{class: \"money\"}] where each call asks`,
		`on a tool that deletes, [{class: \"delete\"}]`,
		`on a tool whose class KIFF doesn't know, [{class: \"irreversible\"}], and each of its calls asks the owner`,
	} {
		if !strings.Contains(said, w) {
			t.Errorf("the drafts tool doesn't say %q", w)
		}
	}
}

// The agreed rules carry an answer per figure, a Card one answer for all of
// them (on_exceed). Put inside a grant, a per_action_max or a total, it's
// refused with where it was and how two Cards say it (a Setup Eval run wrote
// it there four times); on the Card, it's taken.
func TestOnExceedGoesOnTheCardNeverInALimit(t *testing.T) {
	for where, raw := range map[string]string{
		"a grant":          `[{"id":"held","domain":"gateway","grants":[{"action":"create_refund","on_exceed":"owner"}],"aggregates":[]}]`,
		"a per_action_max": `[{"id":"held","domain":"gateway","grants":[{"action":"create_refund","per_action_max":[{"quantity":"sum(amount)","max":500,"on_exceed":"owner"}]}],"aggregates":[]}]`,
		"a total":          `[{"id":"held","domain":"gateway","grants":[{"action":"create_refund"}],"aggregates":[{"quantity":"sum(amount)","limit":5000,"window":"calendar_day","on_exceed":"refuse"}]}]`,
	} {
		_, why := cardsOf(json.RawMessage(raw))
		if !strings.Contains(why, "on_exceed is in "+where+` of Card "held"`) || !strings.Contains(why, "two Cards on the action") {
			t.Errorf("%s: %q", where, why)
		}
	}
	cards, why := cardsOf(json.RawMessage(`[{"id":"held","domain":"gateway","on_exceed":"owner","grants":[{"action":"create_refund","per_action_max":[{"quantity":"sum(amount)","max":500}]}],"aggregates":[]}]`))
	if why != "" || len(cards) != 1 || cards[0].OnExceed != "owner" {
		t.Errorf("on the Card: %q %+v", why, cards)
	}
	if _, why := cardsOf(json.RawMessage(`[{"id":"held","grants":[],"aggregates":[],"over":"ask"}]`)); !strings.Contains(why, `unknown field "over"`) {
		t.Errorf("another unknown field keeps KIFF's words: %q", why)
	}
}

// KIFF refuses a purchase over a figure of its rule (kiff/cloud's PurchaseRule), and takes no Card that buys without asking,
// since it pays no purchase its owner didn't approve: the tool says both before Coach drafts one.
func TestTheDraftsToolNeverPromisesAnAskPastAPurchasesFigure(t *testing.T) {
	said := string((&Tool{}).Spec().InputSchema)
	if !strings.Contains(said, `KIFF refuses a purchase over one of these figures and never asks`) {
		t.Error("the drafts tool doesn't say what happens past a purchase's figure")
	}
	if strings.Contains(said, "within_limits") || !strings.Contains(said, "it pays none they didn't approve") {
		t.Error("the drafts tool offers a Card that buys without asking, which KIFF refuses")
	}
	if strings.Contains(said, `holds the rest for the owner`) {
		t.Error("the drafts tool says a purchase over a limit is held, and KIFF refuses it")
	}
}
