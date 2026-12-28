package agent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// toldAfter is the text the model reads last as a run goes on after its owner's answer, and the run's outcome: a job
// whose first call, a look, is held and answered so, and whose second makes a page.
func toldAfter(t *testing.T, answer string, res tool.Result) (last string, out agent.Outcome) {
	t.Helper()
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	look := &fakeTool{name: "notes_list", access: tool.Read, gateway: true, result: tool.Result{Text: "Held for the owner.", IsError: true,
		State: tool.StateHeld, Hold: &tool.Hold{Operation: "op-1", Exception: "exc_1", Expires: holdExpires}}}
	page := &fakeTool{name: "notes_page", access: tool.Write, gateway: true, result: tool.Result{Text: "made", State: "allowed"}}
	m := &script{replies: []model.Reply{use("c1", "notes_list", `{}`), say("Waiting for your yes."), use("c2", "notes_page", `{"title":"Week 1"}`), say("The page is made.")}}
	a := newAgent(m, look, page)
	stored, s := paused(t, store, rec, a)
	stored.Requirements[0].Answer = answer
	r, err := rec.Resume(context.Background(), s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err = agent.Continue(member(), a, r, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "notes_list", Result: res}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	msgs := m.reqs[2].Messages
	blocks := msgs[len(msgs)-1].Blocks
	return blocks[len(blocks)-1].Text, out
}

// A held call may be a job's first step. What the run reads last after its yes says that it goes on, and the look that it
// was given a yes for stands there as approved and made.
func TestARunIsToldThatItGoesOnAfterItsYes(t *testing.T) {
	last, out := toldAfter(t, "approved", tool.Result{Text: `{"notebooks":["Class 5"]}`, State: "allowed"})
	if want := agent.RecordNote + "\n- [called] looked up: notes_list {} → " + agent.OutcomeApproved; last != want {
		t.Errorf("after its yes the run reads last: %q, want %q", last, want)
	}
	if !strings.Contains(agent.RecordNote, "Your run goes on from here.") {
		t.Errorf("the note doesn't say that the run goes on: %q", agent.RecordNote)
	}
	if out.Text != "The page is made." || out.Stop != agent.Answered {
		t.Errorf("the run ended %q, %q", out.Stop, out.Text)
	}
}

// The note says what's so, and orders no answer: "tell them what was done", read last after a yes, ended jobs that had
// only begun.
func TestTheRecordsNoteOrdersNoAnswer(t *testing.T) {
	for _, order := range []string{"tell them", "Say what", "Never say", "a word in your answer", "in your rules' words"} {
		if strings.Contains(agent.EventNote, order) {
			t.Errorf("the note says how to answer: %q", order)
		}
	}
}

// After a no the call stands there as the owner's no.
func TestARunToldNoReadsTheNo(t *testing.T) {
	last, _ := toldAfter(t, "refused", tool.Result{Text: "Refused.", IsError: true, State: tool.StateRefused})
	if want := "looked up: notes_list {} → " + agent.OutcomeDeclined; !strings.HasSuffix(last, want) {
		t.Errorf("after a no the run reads last: %q, want its end %q", last, want)
	}
}
