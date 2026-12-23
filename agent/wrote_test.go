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
