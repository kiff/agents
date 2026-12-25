package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool/show"
)

// What the person wrote is their messages and their answers to cards: never what the model wrote, nor a choice they
// didn't take.
func TestWhatThePersonWroteIsTheirsAlone(t *testing.T) {
	msgs := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Read the school's mail."}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: "I'll use Gmail."},
			{Kind: model.ToolUse, Tool: show.Name, CallID: "q", Input: json.RawMessage(`{"type":"questions","questions":[{"options":[{"label":"Yahoo"},{"label":"Outlook"}]}]}`)},
			{Kind: model.ToolUse, Tool: "planque", CallID: "p", Input: json.RawMessage(`{}`)}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q", Result: `{"answer":{"which":{"value":"o"}},"words":"Outlook"}`},
			{Kind: model.ToolResult, CallID: "p", Result: `{"words":"Notion"}`}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, Tool: show.Name, CallID: "c"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c", Result: `{"answer":null,"words":"","wrote":"put it in Trello"}`}}},
	}
	got := wroteIn(msgs)
	for _, theirs := range []string{"school's mail", "Outlook", "Trello"} {
		if !strings.Contains(got, theirs) {
			t.Errorf("%q isn't in what they wrote: %q", theirs, got)
		}
	}
	for _, not := range []string{"Gmail", "Yahoo", "Notion"} {
		if strings.Contains(got, not) {
			t.Errorf("%q counts as theirs: %q", not, got)
		}
	}
}

// What they typed leaves out what they picked: an option's words are the agent's. Their own words on a question are theirs.
func TestWhatThePersonTypedLeavesOutWhatTheyPicked(t *testing.T) {
	msgs := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Take deposits"}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, Tool: show.Name, CallID: "q"}, {Kind: model.ToolUse, Tool: show.Name, CallID: "c"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q", Result: `{"answer":{"day":{"value":"a"},"all":{"own":"410 in all"}},"words":"100 a day · 410 in all"}`},
			{Kind: model.ToolResult, CallID: "c", Result: `{"answer":null,"words":"","wrote":"make it 90"}`}}},
	}
	got := typedIn(msgs)
	if strings.Contains(got, "100") || !strings.Contains(got, "410 in all") || !strings.Contains(got, "make it 90") || !strings.Contains(got, "Take deposits") {
		t.Errorf("typed %q", got)
	}
}
