package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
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

// A choice between tools that go by themselves and tools that ask is the person's only where the question named the tools and
// offered both ways: by the value they picked, and never by its words. No yes to a whole card is one, no way that stood alone,
// none on a card that was refused, and no answer a service gave.
func TestAPickIsAChoiceOnlyWhereBothWaysWereOffered(t *testing.T) {
	const both = `[{"value":"go","label":"Open pages by itself","each_call":"runs"},{"value":"each","label":"Ask me at each page","each_call":"asks"}]`
	question := func(tools, options string) string {
		return `{"type":"questions","id":"q","text":"Pages","questions":[{"id":"pages","text":"Pages?"` + tools + `,"options":` + options + `}]}`
	}
	const names = `,"tools":["browse_open","browse_read"]`
	const picked = `{"answer":{"pages":{"value":"each"}},"words":"Ask me at each page"}`
	chose := func(way string) []tool.Picked {
		return []tool.Picked{{Tools: []string{"browse_open", "browse_read"}, EachCall: way}}
	}
	for name, c := range map[string]struct {
		card, answer string
		failed       bool
		want         []tool.Picked
	}{
		"both offered":             {question(names, both), picked, false, chose("asks")},
		"both offered, it runs":    {question(names, both), `{"answer":{"pages":{"value":"go"}},"words":"Open pages by itself"}`, false, chose("runs")},
		"one way and a no":         {question(names, `[{"value":"each","label":"Yes, ask me before each page","each_call":"asks"},{"value":"no","label":"No, don't set it up"}]`), picked, false, nil},
		"both the same way":        {question(names, `[{"value":"each","label":"At each page","each_call":"asks"},{"value":"all","label":"At every step","each_call":"asks"}]`), picked, false, nil},
		"no tool named":            {question("", both), picked, false, nil},
		"their own words":          {question(names, both), `{"answer":{"pages":{"own":"ask me before each page"}},"words":"ask me before each page"}`, false, nil},
		"another question's value": {question(names, both), `{"answer":{"figure":{"value":"each"}},"words":"Each"}`, false, nil},
		"a card that was refused":  {question(names, both), picked, true, nil},
		"a service's answer":       {question(names, both), `{"answer":{"pages":{"value":"each"}},"words":"","answered_by":"tafs"}`, false, nil},
		"a yes to a whole card":    {`{"type":"confirm","id":"c","text":"Pages?","options":[{"value":"each","label":"Ask me"},{"value":"no","label":"No"}]}`, `{"answer":"each","words":"Ask me"}`, false, nil},
	} {
		msgs := []model.Message{{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, Tool: show.Name, CallID: "q", Input: json.RawMessage(c.card)}}},
			{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q", Result: c.answer, IsError: c.failed}}}}
		if got := pickedIn(msgs); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// What a tool answered before in the chat is that tool's own, in the order it came, and never one of its refusals.
func TestWhatAToolAnsweredBeforeIsItsOwn(t *testing.T) {
	call := func(name, id, result string, failed bool) []model.Message {
		return []model.Message{{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, Tool: name, CallID: id}}},
			{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: id, Result: result, IsError: failed}}}}
	}
	var msgs []model.Message
	for _, m := range [][]model.Message{call("kiff_draft", "1", "first", false), call("other", "2", "not its own", false), call("kiff_draft", "3", "refused", true), call("kiff_draft", "4", "second", false)} {
		msgs = append(msgs, m...)
	}
	if got := earlierIn(msgs, "kiff_draft"); !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Errorf("%q", got)
	}
}
