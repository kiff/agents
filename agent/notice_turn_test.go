package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// slowShow shows what it's given, some time after the turn's other calls have gone, or refuses it.
type slowShow struct{ fakeTool }

func (*slowShow) Shows() bool { return true }
func (s *slowShow) Call(_ context.Context, input json.RawMessage) (tool.Result, error) {
	time.Sleep(30 * time.Millisecond)
	var c struct{ Refuse bool }
	if _ = json.Unmarshal(input, &c); c.Refuse {
		return tool.Result{Text: "too long", IsError: true}, nil
	}
	return tool.Result{Text: "shown", Component: input}, nil
}

// draftsFrom says which notice it read, and its first rule.
type draftsFrom struct{ fakeTool }

func (*draftsFrom) ReadsNotice(json.RawMessage) bool { return true }
func (*draftsFrom) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	n, _, err := tool.NoticeFrom(ctx)
	if err != nil || n.ID == "" {
		return tool.Result{Text: "none"}, err
	}
	return tool.Result{Text: n.ID + " " + string(n.Rules[0])}, nil
}

// wrapped is a tool inside another, as the runner wraps one whose call wasn't approved.
type wrapped struct{ tool.Tool }

func (w wrapped) Unwrap() tool.Tool { return w.Tool }

// Invariant: a draft made in the same breath as its notice is made from that notice
// Category: truth
// Attack: the calls of a turn go side by side, so the draft reads the chat before the notice stands there: it's refused for
// no notice, or made from the rules of the one before
// Refused: the draft waits for its turn's cards, wherever it stands among them; one whose show was refused is no notice
func TestADraftWaitsForTheNoticeOfItsOwnTurn(t *testing.T) {
	call := func(id, name, input string) model.Block {
		return model.Block{Kind: model.ToolUse, CallID: id, Tool: name, Input: json.RawMessage(input)}
	}
	const runs, asks = `{"type":"notice","id":"a","rules":[{"each_call":"runs"}]}`, `{"type":"notice","id":"a","rules":[{"each_call":"asks"}]}`
	draft := call("d", "kiff_draft", `{}`)
	for name, c := range map[string]struct {
		before []model.Block
		turn   []model.Block
		read   string
	}{
		"its first notice":          {nil, []model.Block{call("s", "show", runs), draft}, `a {"each_call":"runs"}`},
		"written before the notice": {nil, []model.Block{draft, call("s", "show", runs)}, `a {"each_call":"runs"}`},
		"shown again, changed":      {[]model.Block{call("s0", "show", runs)}, []model.Block{call("s", "show", asks), draft}, `a {"each_call":"asks"}`},
		"shown again, refused":      {[]model.Block{call("s0", "show", runs)}, []model.Block{call("s", "show", `{"id":"a","refuse":true}`), draft}, "none"},
		"nothing shown":             {nil, []model.Block{draft}, "none"},
	} {
		m := &script{}
		if c.before != nil {
			m.replies = append(m.replies, sideBySide(c.before...))
		}
		m.replies = append(m.replies, sideBySide(c.turn...), say("Done."))
		_, rec := start(t, session.KindRun)
		show := &slowShow{fakeTool{name: "show", access: tool.Own}}
		if _, _, err := agent.Run(context.Background(), newAgent(m, show, wrapped{&draftsFrom{fakeTool{name: "kiff_draft", access: tool.Own}}}), rec, nil, "Take my deposits.", func(agent.Event) {}); err != nil {
			t.Fatal(name, err)
		}
		last, got := m.reqs[len(m.reqs)-1].Messages, ""
		for _, b := range last[len(last)-1].Blocks {
			if b.CallID == "d" {
				got = b.Result
			}
		}
		if got != c.read {
			t.Errorf("%s: read %q, want %q", name, got, c.read)
		}
	}
}
