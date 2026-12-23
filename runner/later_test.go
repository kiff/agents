package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// lapse has r's held call end unanswered and r go on, and gives what it was sent after its results.
func (f *fixture) lapse(r run.Run) string {
	f.t.Helper()
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "expired", IsError: true}}}, nil
	}
	f.model.add(say("It wasn't sent."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		f.t.Fatal(err)
	}
	reqs := f.model.requests()
	msgs := reqs[len(reqs)-1].Messages
	last := msgs[len(msgs)-1].Blocks
	return last[len(last)-1].Text
}

// A run whose held call lapsed goes on with what the person said meanwhile: their words, their answer on a card and the
// agent's, in the order said, with none of the other run's calls or cards.
func TestARunThatWakesHearsWhatWasSaidMeanwhile(t *testing.T) {
	f := newFixture(t, say("Hello."), use("c1", "stripe_refund", `{}`), say("Waiting for your approval."),
		use("s1", "show", whichCard), say("Which one?"), say("A new one, then."))
	f.extra = append(f.extra, show.New())
	before := f.execute(f.start(server.Start{Input: "Good morning."}))
	f.clock.add(time.Minute)
	r := f.start(server.Start{Session: before.Session, Input: "Put the school's dates in my calendar."})
	f.pause(r)
	f.clock.add(time.Minute)
	next := f.start(server.Start{Session: r.Session, Input: "I'd rather have a new one. Leave the one I have."})
	waits, err := f.r.Execute(ctx, "t1", next.ID, nil)
	if err != nil || waits.Status != run.Paused {
		t.Fatalf("ran to %s, %v; want paused on the card", waits.Status, err)
	}
	answered, _ := show.Answer(show.Component{Type: "confirm", ID: "which", Options: []show.Option{{Value: "live", Label: "Live"}, {Value: "test", Label: "Test mode"}}}, json.RawMessage(`"test"`))
	result, _ := json.Marshal(answered)
	if _, err := run.AnswerCard(ctx, f.runs, "t1", next.ID, waits.Requirements[0].CallID, result, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if got, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("the card's run: %s, %v", got.Status, err)
	}
	got, at := f.lapse(r), 0
	for _, said := range []string{runner.LaterNote, "Them: I'd rather have a new one. Leave the one I have.", "Which one?", "Test mode", "A new one, then."} {
		i := strings.Index(got[at:], said)
		if i < 0 {
			t.Fatalf("the woken run doesn't read %q, in its place: %q", said, got)
		}
		at += i + len(said)
	}
	if strings.Contains(got, "[shown]") || strings.Contains(got, "Put the school's dates") || strings.Contains(got, "Good morning.") {
		t.Fatalf("more than what was said meanwhile: %q", got)
	}
}

// With nobody writing meanwhile there's nothing to hear, and a job's next run is no chat. A long chat keeps its newest words.
func TestAWokenRunHearsAChatAloneAndItsNewestWords(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	if got := f.lapse(r); strings.Contains(got, runner.LaterNote) {
		t.Fatalf("a quiet chat: %q", got)
	}

	f = newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."), say("Done."))
	r = f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "refund order 42"})
	f.pause(r)
	f.clock.add(time.Minute)
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Session: r.Session, Input: "reconcile"}))
	if got := f.lapse(r); strings.Contains(got, "reconcile") {
		t.Fatalf("a job read its next run: %q", got)
	}

	f = newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	d := registrytest.Definition("t1", "rae")
	d.History, d.HistoryTokens = 50, 200
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	r = f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	for i := range 6 {
		f.clock.add(time.Minute)
		f.model.add(say(fmt.Sprintf("noted %d", i)))
		f.execute(f.start(server.Start{Session: r.Session, Input: fmt.Sprintf("message %d%s", i, strings.Repeat(" and more", 15))}))
	}
	if got := f.lapse(r); !strings.Contains(got, "message 5") || strings.Contains(got, "message 0") {
		t.Fatalf("not the newest within the bound: %q", got)
	}
}
