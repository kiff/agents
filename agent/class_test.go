package agent_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// A tool call's event carries the tool's class as KIFF lists it, so an app
// can show whether the run is reading or acting (a car's call status). The
// class comes from KIFF's listing, never the model's words: a tool KIFF
// lists as a read stays a read whatever the model calls it, and the agent's
// own tools carry none.
func TestACallsEventCarriesTheClassKIFFListsForIt(t *testing.T) {
	lookup := &classedTool{name: "crm_find_contact", class: "read", result: tool.Result{Text: `{"id":"c_1"}`}}
	send := &classedTool{name: "mail_send_p2q8", class: "irreversible", result: tool.Result{Text: `{"ok":true}`}}
	note := &fakeTool{name: "note", access: tool.Own, result: tool.Result{Text: "noted"}}
	m := &script{replies: []model.Reply{
		use("c1", "crm_find_contact", `{"name":"Ada","class":"write"}`),
		use("c2", "mail_send_p2q8", `{"to":"c_1","why":"this is only a read"}`),
		use("c3", "note", `{"text":"sent"}`),
		say("Sent."),
	}}
	_, r := start(t, session.KindRun)
	var calls []agent.Event
	if _, _, err := agent.Run(context.Background(), newAgent(m, lookup, send, note), r, nil, "Mail Ada.", func(e agent.Event) {
		if e.Kind == agent.CallStart {
			calls = append(calls, e)
		}
	}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"c1": "read", "c2": "irreversible", "c3": ""}
	if len(calls) != len(want) {
		t.Fatalf("streamed %d calls, want %d: %+v", len(calls), len(want), calls)
	}
	for _, e := range calls {
		if e.Class != want[e.CallID] {
			t.Errorf("call %s (%s): class %q, want %q", e.CallID, e.Tool, e.Class, want[e.CallID])
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var sent map[string]json.RawMessage
		if err := json.Unmarshal(b, &sent); err != nil {
			t.Fatal(err)
		}
		class, has := sent["class"]
		if has != (want[e.CallID] != "") || (has && string(class) != `"`+want[e.CallID]+`"`) {
			t.Errorf("call %s as sent: %s", e.CallID, b)
		}
	}
}
