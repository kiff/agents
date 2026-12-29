package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// longList answers a list of some app's records, look after look, each as long as one result may be.
type longList struct {
	name, list string // the tool, and the field its records stand in
	record     func(i int) string
	each, all  int
	looks      []int // where each look began
}

func (l *longList) Spec() model.ToolSpec {
	return model.ToolSpec{Name: l.name, InputSchema: json.RawMessage(`{"type":"object","properties":{"after":{"type":"integer"}}}`)}
}
func (l *longList) Access() tool.Access { return tool.Read }
func (l *longList) Gateway() bool       { return false }
func (l *longList) Call(_ context.Context, in json.RawMessage) (tool.Result, error) {
	var at struct{ After int }
	if err := json.Unmarshal(in, &at); err != nil {
		return tool.Result{}, err
	}
	l.looks = append(l.looks, at.After)
	var rows []string
	for i := at.After; i < min(at.After+l.each, l.all); i++ {
		rows = append(rows, l.record(i))
	}
	return tool.Result{Text: fmt.Sprintf(`{%q:[%s],"more":%t}`, l.list, strings.Join(rows, ","), at.After+l.each < l.all)}, nil
}

func looks(l *longList, n int, beside func(i int) []model.Block) []model.Reply {
	var out []model.Reply
	for i := range n {
		r := use(fmt.Sprintf("c%d", i), l.name, fmt.Sprintf(`{"after":%d}`, i*l.each))
		if beside != nil {
			r.Blocks = append(beside(i), r.Blocks...)
		}
		out = append(out, r)
	}
	return out
}

func shopPayments() *longList {
	return &longList{name: "list_payments", list: "data", each: 38, all: 114, record: func(i int) string {
		return fmt.Sprintf(`{"id":"pay_%04d","amount":%d,"about":%q}`, i, 100+i, strings.Repeat("p", 760))
	}}
}

func mailbox() *longList {
	return &longList{name: "search_mail", list: "messages", each: 15, all: 45, record: func(i int) string {
		return fmt.Sprintf(`{"mail":"mail_%04d","subject":"%d chairs","body":%q}`, i, i, strings.Repeat("m", 2000))
	}}
}

// viewOf is the text of a request's messages.
func viewOf(req model.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		for _, bl := range m.Blocks {
			b.WriteString(bl.Text + bl.Result + "\n")
		}
	}
	return b.String()
}

// A list that takes three looks is whole before the model when it answers, whatever app it's from.
func TestAListOfThreeLooksIsWholeAtItsAnswer(t *testing.T) {
	for _, l := range []*longList{shopPayments(), mailbox()} {
		t.Run(l.name, func(t *testing.T) {
			m := &script{replies: append(looks(l, 3, nil), say("All of them."))}
			a := newAgent(m, l)
			_, r := start(t, session.KindRun)
			out, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil)
			if err != nil || out.Stop != agent.Answered || len(l.looks) != 3 {
				t.Fatalf("outcome %+v, %v, looks %v", out, err, l.looks)
			}
			view := viewOf(m.reqs[3])
			for i := range l.all {
				if !strings.Contains(view, l.record(i)) {
					t.Fatalf("record %d isn't there at the answer", i)
				}
			}
		})
	}
}

// Nothing that a run has read goes before the model was told of it in the turn before, and what it wrote then stays, as text
// or as a progress note, whose block the provider drops.
func TestNothingReadIsClearedUntold(t *testing.T) {
	for _, as := range []model.BlockKind{model.Text, model.Thinking} {
		t.Run(fmt.Sprint(as), func(t *testing.T) {
			l := mailbox()
			l.all = 15 * 9
			m := &script{replies: append(looks(l, 9, func(i int) []model.Block {
				return []model.Block{{Kind: as, Text: fmt.Sprintf("note before look %d:\nchairs", i), Signature: "s"}}
			}), say("All of them."))}
			a := newAgent(m, l)
			a.Thinking, a.MaxCost = model.ThinkingUpdates, 100_000_000
			_, r := start(t, session.KindRun)
			out, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil)
			if err != nil || out.Stop != agent.Answered {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			gone, told, noted := 0, 0, 0
			for n, req := range m.reqs {
				for i, msg := range req.Messages {
					for _, b := range msg.Blocks {
						if b.Kind != model.ToolResult || !strings.HasPrefix(b.Result, "[cleared: ") {
							continue
						}
						before := viewOf(model.Request{Messages: m.reqs[n-1].Messages[i:]})
						if strings.HasPrefix(before, "[cleared: ") {
							continue // it went earlier
						}
						gone++
						if !strings.Contains(before, "every tool result you have read so far") {
							t.Fatalf("request %d: %s went and the model wasn't told", n, b.CallID)
						}
					}
				}
				last := req.Messages[len(req.Messages)-1].Blocks
				if strings.Contains(last[len(last)-1].Text, "every tool result you have read so far") {
					told = n
				} else if told > 0 && n == told+1 {
					for _, b := range req.Messages[len(req.Messages)-2].Blocks {
						if b.Kind == model.Text && b.Text == fmt.Sprintf("note before look %d:\nchairs", told) {
							noted++
						}
					}
				}
			}
			if gone < 5 || noted == 0 {
				t.Fatalf("%d results went, %d notes stayed: nothing was tried", gone, noted)
			}
		})
	}
}

// What the model writes down for itself when it's told is no message: whoever watches the chat isn't shown it. An answer in
// that turn is, once.
func TestANoteForItselfIsntShown(t *testing.T) {
	for _, more := range []bool{false, true} { // whether the turn that was told reads on
		l := mailbox()
		l.all = 15 * 9
		n := 5
		if more {
			n = 6
		}
		m := &script{replies: append(looks(l, n, func(i int) []model.Block {
			return []model.Block{{Kind: model.Text, Text: fmt.Sprintf("note %d", i)}}
		}), say("All of them."))}
		a := newAgent(m, l)
		a.MaxCost = 100_000_000
		_, r := start(t, session.KindRun)
		var shown []string
		if _, _, err := agent.Run(context.Background(), a, r, nil, "Go.", func(e agent.Event) {
			if e.Kind == agent.TextDelta {
				shown = append(shown, e.Text)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if b := m.reqs[5].Messages[len(m.reqs[5].Messages)-1].Blocks; !strings.Contains(b[len(b)-1].Text, "every tool result you have read so far") {
			t.Fatal("the model wasn't told before its sixth turn")
		}
		// "note 5" is what it wrote when told; the ones before came as any note does.
		if want := []string{"note 0", "note 1", "note 2", "note 3", "note 4", "All of them."}; !slices.Equal(shown, want) {
			t.Fatalf("reads on %t: shown %q, want %q", more, shown, want)
		}
	}
}
