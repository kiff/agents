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

// goesOn is the text the model reads last as a run goes on after its owner's answer, and the run's outcome: a job
// whose first call, a look, is held and answered so, and whose second makes a page.
func goesOn(t *testing.T, answer string, res tool.Result) (last string, out agent.Outcome) {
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

// A held call may be a job's first step. What the taf reads last after its yes says that the run goes on, before it
// says how to tell what was done; and the look it was given a yes for isn't named as a check from before the ask.
func TestARunIsToldThatItGoesOnAfterItsYes(t *testing.T) {
	last, out := goesOn(t, "approved", tool.Result{Text: `{"notebooks":["Class 5"]}`, State: "allowed"})
	on, tell := strings.Index(last, "The run goes on from here"), strings.Index(last, "tell them what was done")
	if on < 0 || tell < on || !strings.Contains(last, "when you're done, tell them") {
		t.Errorf("after its yes the run reads last: %q", last)
	}
	if !strings.HasSuffix(last, "\n- [called] asked to look up: notes_list {} → "+agent.OutcomeApproved) {
		t.Errorf("the approved look's line: %q", last)
	}
	if out.Text != "The page is made." || out.Stop != agent.Answered {
		t.Errorf("the run ended %q, %q", out.Stop, out.Text)
	}
}

// After a no, going on isn't trying again: the note leaves the refusal's own words in force.
func TestARunToldNoIsNotSentOn(t *testing.T) {
	last, _ := goesOn(t, "refused", tool.Result{Text: "Refused.", IsError: true, State: tool.StateRefused})
	if !strings.Contains(last, "if it has one and nothing above says to wait") {
		t.Errorf("after a no the run reads last: %q", last)
	}
	if !strings.Contains(last, "asked to look up: notes_list {} → ") || strings.Contains(last, "→ done") {
		t.Errorf("the refused look's line: %q", last)
	}
}

// A look that nobody was asked about, made before the call that waited, keeps its name: the note's line about it asks
// for no word on it.
func TestALookNotAskedAboutKeepsItsName(t *testing.T) {
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	look := lookupTool()
	look.access, look.gateway = tool.Read, true
	m := &script{replies: []model.Reply{use("c1", "stripe_get", `{"charge":"ch_big"}`), use("c2", "stripe_refund", `{"charge":"ch_big"}`), say("Waiting for you."), say("Refunded ch_big.")}}
	a := newAgent(m, look, heldRefund())
	stored, s := paused(t, store, rec, a)
	r, err := rec.Resume(context.Background(), s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := agent.Continue(member(), a, r, nil, stored, approved(), nil); err != nil {
		t.Fatal(err)
	}
	msgs := m.reqs[3].Messages
	blocks := msgs[len(msgs)-1].Blocks
	last := blocks[len(blocks)-1].Text
	if !strings.Contains(last, "[called] looked up: stripe_get ") || strings.Contains(last, "asked to look up: ") {
		t.Errorf("the look before the call that waited: %q", last)
	}
}
