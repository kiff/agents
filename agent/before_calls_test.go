package agent_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// Words written beside a tool call are marked, and stay marked once the run ended and its calls are gone: the agent's own
// tools leave no Called event, so nothing else on the record says a call followed. What it says at the end, or as it waits
// for its owner, isn't marked.
func TestWordsWrittenBesideACallSayTheyAre(t *testing.T) {
	beside := func(text, card string) model.Reply {
		r := say(text)
		r.Blocks = append(r.Blocks, model.Block{Kind: model.ToolUse, CallID: "c1", Tool: show.Name, Input: json.RawMessage(card)})
		r.Stop = model.CallTools
		return r
	}
	for name, c := range map[string]struct{ card, last string }{
		"it answers":         {`{"type":"notice","id":"n","tone":"info","text":"Nothing was set up."}`, "What would you change?"},
		"it waits on a card": {`{"type":"confirm","id":"c","text":"Go on?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}]}`, "Say yes and I'll go on."},
	} {
		m := &script{replies: []model.Reply{beside("The tool's name must be the catalog's.", c.card), say(c.last)}}
		store, r := start(t, session.KindChat)
		a := newAgent(m)
		a.Tools = []tool.Tool{show.New()}
		if _, _, err := agent.Run(context.Background(), a, r, nil, "No, not that one.", nil); err != nil {
			t.Fatal(name, err)
		}
		if err := r.End(context.Background()); err != nil {
			t.Fatal(name, err)
		}
		_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
		if err != nil {
			t.Fatal(name, err)
		}
		said := map[string]bool{}
		for _, e := range events {
			switch e.Kind {
			case session.ToolCall, session.Called:
				t.Fatalf("%s: a call is on the record of a run that ended, so this holds nothing: %s", name, e.Kind)
			case session.AgentMessage:
				var b agent.TextBody
				if err := json.Unmarshal(e.Body, &b); err != nil {
					t.Fatal(name, err)
				}
				said[b.Text] = b.BeforeCalls
			}
		}
		if note, ok := said["The tool's name must be the catalog's."]; !ok || !note || said[c.last] || len(said) != 2 {
			t.Errorf("%s: words, and whether they came with a call: %v", name, said)
		}
	}
}
