package agent_test

import (
	"context"
	"encoding/json"
	"strings"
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

// hears says what it's told the person answered.
type hears struct{ fakeTool }

func (*hears) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	picks, known := tool.PickedFrom(ctx)
	b, _ := json.Marshal(map[string]any{"typed": tool.TypedFrom(ctx), "picked": picks, "known": known, "before": tool.EarlierFrom(ctx, "hears")})
	return tool.Result{Text: string(b)}, nil
}

// A tool hears what the person typed and picked in this chat, what they typed just now included, no approval's yes, and what it
// answered before itself.
func TestAToolHearsWhatThePersonAnswered(t *testing.T) {
	block := func(id, card, result string) []model.Message {
		return []model.Message{{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: id, Tool: "show", Input: json.RawMessage(card)}}},
			{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: id, Result: result}}}}
	}
	history := []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Buy my books", Theirs: model.Theirs{Wrote: "Buy my books"}}}}}
	history = append(history, block("q", `{"questions":[{"id":"pages","tools":["browse_open"],"options":[{"value":"go","each_call":"runs"},{"value":"each","each_call":"asks"}]}]}`, `{"answer":{"pages":{"value":"each"}},"words":"Yes, at every page"}`)...)
	history = append(history, block("a", `{}`, `{"answer":"approved","words":"Approved"}`)...)
	m := &script{replies: []model.Reply{sideBySide(model.Block{Kind: model.ToolUse, CallID: "h", Tool: "hears", Input: json.RawMessage(`{}`)}),
		sideBySide(model.Block{Kind: model.ToolUse, CallID: "h2", Tool: "hears", Input: json.RawMessage(`{}`)}), say("Done.")}}
	_, rec := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), newAgent(m, &hears{fakeTool{name: "hears", access: tool.Own}}), rec, history, "Up to 30 euros", func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	last := m.reqs[len(m.reqs)-1].Messages
	got := last[len(last)-1].Blocks[0].Result
	for _, theirs := range []string{"Buy my books", "Up to 30 euros", `"Tools":["browse_open"],"EachCall":"asks"`, `"known":true`, `"before":["{`} {
		if !strings.Contains(got, theirs) {
			t.Errorf("it doesn't hear %q: %q", theirs, got)
		}
	}
	if strings.Contains(got, "Approved") || strings.Contains(got, "every page") {
		t.Errorf("it hears a yes to a whole card, or a pick's words: %q", got)
	}
}

// changesFrom says which change the notice it read stands for.
type changesFrom struct{ draftsFrom }

func (*changesFrom) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	n, _, err := tool.NoticeFrom(ctx)
	return tool.Result{Text: "change " + string(n.Change)}, err
}

// The change that a notice's rules come from reaches its draft as it was shown.
func TestANoticesChangeReachesItsDraft(t *testing.T) {
	const change = `{"agent":"agt_1","from":"before","away":[{"tool":"find_charge"}]}`
	m := &script{replies: []model.Reply{sideBySide(
		model.Block{Kind: model.ToolUse, CallID: "s", Tool: "show", Input: json.RawMessage(`{"type":"notice","id":"a","rules":[],"change":` + change + `}`)},
		model.Block{Kind: model.ToolUse, CallID: "d", Tool: "kiff_draft", Input: json.RawMessage(`{}`)}), say("Done.")}}
	_, rec := start(t, session.KindRun)
	drafts := &changesFrom{draftsFrom{fakeTool{name: "kiff_draft", access: tool.Own}}}
	if _, _, err := agent.Run(context.Background(), newAgent(m, &slowShow{fakeTool{name: "show", access: tool.Own}}, drafts), rec, nil, "Stop looking up charges.", func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	last := m.reqs[len(m.reqs)-1].Messages
	got := ""
	for _, b := range last[len(last)-1].Blocks {
		got += b.Result
	}
	if !strings.Contains(got, "change "+change) {
		t.Errorf("the draft read %q", got)
	}
}
