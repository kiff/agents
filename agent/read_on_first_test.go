package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// pagedInbox lists mails: all of them in one answer too long to read whole, or, asked for a page, the few of that page.
type pagedInbox struct{ classedTool }

func (p *pagedInbox) Call(ctx context.Context, in json.RawMessage) (tool.Result, error) {
	r, err := p.classedTool.Call(ctx, in)
	r.Text = "mails: " + strings.Repeat("a line of a mail. ", 40)
	if strings.Contains(string(in), "page") {
		r.Text = "mails: the last two"
	}
	return r, err
}

func inbox() *pagedInbox {
	return &pagedInbox{classedTool{name: "list_mails", class: "read", readOnly: true, result: tool.Result{State: tool.StateForwarded}}}
}

// cutting is keeping, with an answer's room small enough for the inbox's whole list to be cut.
func cutting(m model.Model, tools ...tool.Tool) agent.Agent {
	a := keeping(m, tools...)
	a.MaxToolResult = 256
	return a
}

// readBy is what the model read for the call id.
func readBy(m *script, id string) string {
	for _, req := range m.reqs {
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if b.Kind == model.ToolResult && b.CallID == id {
					return b.Result
				}
			}
		}
	}
	return ""
}

// A call that reaches somebody isn't kept on an answer the model has only part of: it comes back once, unmade, with why.
// Made again it's kept as any other, whether the run read on or judged that the rest can't change it.
func TestACallThatReachesSomebodyWaitsOnceForACutAnswersRest(t *testing.T) {
	const write = `{"text":"The dates."}`
	for name, c := range map[string]struct {
		replies []model.Reply
		told    []string // the calls told to read on
		made    string   // the call made at the run's end
	}{
		"it reads on, then writes": {[]model.Reply{use("c1", "list_mails", `{}`), use("c2", "chat_post_k3f9", write), use("c3", "list_mails", `{"page":2}`), use("c4", "chat_post_k3f9", write), say("Done.")}, []string{"c2"}, "c4"},
		"it judges the rest away":  {[]model.Reply{use("c1", "list_mails", `{}`), use("c2", "chat_post_k3f9", write), use("c3", "chat_post_k3f9", write), say("Done.")}, []string{"c2"}, "c3"},
		"it had read on already":   {[]model.Reply{use("c1", "list_mails", `{}`), use("c2", "list_mails", `{"page":2}`), use("c3", "chat_post_k3f9", write), say("Done.")}, nil, "c3"},
		"nothing was cut":          {[]model.Reply{use("c1", "list_mails", `{"page":2}`), use("c2", "chat_post_k3f9", write), say("Done.")}, nil, "c2"},
	} {
		t.Run(name, func(t *testing.T) {
			p := post()
			m := &script{replies: c.replies}
			_, r := start(t, session.KindRun)
			out, _, err := agent.Run(door(), cutting(m, p, inbox()), r, nil, "Write me the dates.", nil)
			if err != nil || out.Stop != agent.Answered {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			var told []string
			for i := 1; i <= 4; i++ {
				if id := fmt.Sprintf("c%d", i); readBy(m, id) == agent.ReadOnFirst {
					told = append(told, id)
				}
			}
			if !equal(told, c.told) {
				t.Errorf("told to read on: %v", told)
			}
			if holds, ids := p.made(); len(ids) != 1 || ids[0] != c.made+agent.KeptSuffix || holds[0] {
				t.Errorf("made %v, held %v", ids, holds)
			}
		})
	}
}

// Two of them in one turn both come back, and both go the next time.
func TestTwoCallsInOneTurnBothWaitForTheRest(t *testing.T) {
	p := post()
	m := &script{replies: []model.Reply{use("c1", "list_mails", `{}`),
		uses("c2", "chat_post_k3f9", "c3", "chat_post_k3f9"),
		uses("c4", "chat_post_k3f9", "c5", "chat_post_k3f9"), say("Done.")}}
	_, r := start(t, session.KindRun)
	if _, _, err := agent.Run(door(), cutting(m, p, inbox()), r, nil, "Write both.", nil); err != nil {
		t.Fatal(err)
	}
	if readBy(m, "c2") != agent.ReadOnFirst || readBy(m, "c3") != agent.ReadOnFirst {
		t.Errorf("read %q and %q", readBy(m, "c2"), readBy(m, "c3"))
	}
	if _, ids := p.made(); !equal(ids, []string{"c4" + agent.KeptSuffix, "c5" + agent.KeptSuffix}) {
		t.Errorf("made %v", ids)
	}
}

// Nothing waits for the rest where a person watches, or for a call that reaches nobody: it can be done again.
func TestOnlyAKeptCallWaitsForTheRest(t *testing.T) {
	for name, c := range map[string]struct {
		ctx context.Context
		to  *classedTool
	}{
		"a member's run":   {member(), post()},
		"a call to no one": {door(), &classedTool{name: "add_row", class: "write", result: sent}},
	} {
		t.Run(name, func(t *testing.T) {
			m := &script{replies: []model.Reply{use("c1", "list_mails", `{}`), use("c2", c.to.name, `{"text":"x"}`), say("Done.")}}
			_, r := start(t, session.KindRun)
			if _, _, err := agent.Run(c.ctx, cutting(m, c.to, inbox()), r, nil, "Go.", nil); err != nil {
				t.Fatal(err)
			}
			if _, ids := c.to.made(); !equal(ids, []string{"c2"}) {
				t.Errorf("made %v", ids)
			}
		})
	}
}
