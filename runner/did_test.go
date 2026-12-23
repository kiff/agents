package runner_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
)

// heard is everything the last request to the model holds.
func (f *fixture) heard() string {
	reqs := f.model.requests()
	var b strings.Builder
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, bl := range m.Blocks {
			b.WriteString(bl.Text + "\n")
		}
	}
	return b.String()
}

// ask has who ask the taf in a chat of their own, and gives what the taf heard.
func (f *fixture) ask(who run.Requester, one bool) string {
	f.t.Helper()
	f.clock.add(time.Minute)
	f.model.add(say("Yes, it's in."))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Requester: who, OnePerson: one, Input: "Is the museum trip in?"}))
	return f.heard()
}

const trip = `{"title":"Museum trip"}`

// A trip was held, approved and added in the taf's own run. Asked in a chat minutes later, the taf said it had no record of
// it, and offered to add it again.
func TestAChatHearsWhatTheTafDidInItsOtherRuns(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", trip), say("Waiting for your approval."))
	r := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Requester: ana, Input: "Run now. My sister's name is Rosa."})
	f.pause(r)
	if got := f.ask(ana, false); !strings.Contains(got, runner.DidNote) || !strings.Contains(got, trip) || !strings.Contains(got, agent.OutcomeHeld) {
		t.Fatalf("while it waits: %q", got)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "added"}}}, nil
	}
	f.model.add(say("It's in."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	got := f.ask(ana, false)
	if !strings.Contains(got, trip+" → "+agent.OutcomeDone) || strings.Contains(got, agent.OutcomeHeld) || strings.Count(got, trip) != 1 {
		t.Fatalf("once, as it ended: %q", got)
	}
	// Another person who may use the taf hears that it was done and how it ended: not what was in it, nor who said what.
	other := f.ask(bo, false)
	if !strings.Contains(other, "stripe_refund → "+agent.OutcomeDone+"; "+runner.DidOthers) || strings.Contains(other, "Museum") && !strings.Contains(other, "museum trip in?") {
		t.Fatalf("to another person: %q", other)
	}
	for _, heard := range []string{got, other} {
		if strings.Contains(heard, "Rosa") {
			t.Fatalf("another chat's words: %q", heard)
		}
	}
	// One person's account or not, a person's run is theirs.
	if other := f.ask(bo, true); strings.Contains(other, trip) {
		t.Fatalf("another person's details: %q", other)
	}
}

// What a schedule's run held came from a source this service can't say who may read: told whole on one person's own account
// alone.
func TestWhatNobodyAskedForIsToldWholeOnOnePersonsAccount(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", trip), say("Added."))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "check the mail"}))
	if got := f.ask(ana, true); !strings.Contains(got, trip+" → "+agent.OutcomeDone) {
		t.Fatalf("one person's own: %q", got)
	}
	if got := f.ask(ana, false); strings.Contains(got, trip) || !strings.Contains(got, agent.OutcomeDone+"; "+runner.DidOthers) {
		t.Fatalf("shared, or not said: %q", got)
	}
}

// Nothing of it where nothing was done outside, for a run nobody asks in, or a trial's.
func TestATafThatDidNothingElsewhereSaysNothingOfIt(t *testing.T) {
	f := newFixture(t)
	if got := f.ask(ana, true); strings.Contains(got, runner.DidNote) || strings.Contains(got, runner.DidUnreadNote) {
		t.Fatalf("nothing done: %q", got)
	}
	f = newFixture(t, use("c1", "stripe_refund", trip), say("Added."), say("Checked."))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByEval, Input: "try"}))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "check"}))
	if got := f.heard(); strings.Contains(got, trip) {
		t.Fatalf("a job heard it: %q", got)
	}
	if got := f.ask(ana, true); strings.Contains(got, trip) {
		t.Fatalf("an eval's act: %q", got)
	}
}

// The newest are heard, at most DidActs, and it's said that there may be more. A record that can't be read is said too: it
// never reads as nothing done.
func TestTheTafsRecordIsBoundedAndSaysWhatItCantSee(t *testing.T) {
	f := newFixture(t)
	for range runner.DidActs + 2 {
		f.model.add(use("c1", "stripe_refund", trip), say("Added."))
		f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "check the mail"}))
	}
	if got := f.ask(ana, true); strings.Count(got, trip) != runner.DidActs || !strings.Contains(got, runner.DidMore) {
		t.Fatalf("%d acts: %q", strings.Count(got, trip), got)
	}
	f.r.Runs = unlisted{f.r.Runs}
	if got := f.ask(ana, true); !strings.Contains(got, runner.DidUnreadNote) {
		t.Fatalf("unread: %q", got)
	}
}

type unlisted struct{ run.Runs }

func (unlisted) List(context.Context, string, string, int) ([]run.Run, error) {
	return nil, errors.New("down")
}

// look is a tool that only reads.
type look struct{ *gatewayTool }

func (look) Access() tool.Access { return tool.Read }

// A taf ran, and its app refused the look it needed. Asked "did you do it?" a minute later, it said it hadn't tried.
func TestAChatHearsOfARunThatOnlyLooked(t *testing.T) {
	const refusal, today = "The key may not list charges", `{"since":"today"}`
	f := newFixture(t, use("c1", "stripe_list", today), say("Stripe refused it."))
	list := &gatewayTool{name: "stripe_list", result: tool.Result{Text: refusal, IsError: true}}
	f.extra = []tool.Tool{look{list}}
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "today's payments"}))
	got := f.ask(ana, true)
	if !strings.Contains(got, "you ran (your schedule), and it ended. Its record has no change. Looks that went through: 0. Looks that didn't: ") ||
		!strings.Contains(got, today+" → "+agent.OutcomeFailed) || !strings.Contains(got, refusal) {
		t.Fatalf("a look that was refused: %q", got)
	}
	// On an account with more people in it: that it ran and what came of it, and nothing of what it asked or was told.
	if got := f.ask(ana, false); !strings.Contains(got, "stripe_list → "+agent.OutcomeFailed+"; "+runner.DidOthers) || strings.Contains(got, refusal) || strings.Contains(got, today) {
		t.Fatalf("shared: %q", got)
	}

	// A person's own run is theirs: another hears nothing of what it looked at.
	f.model.add(use("c1", "stripe_list", `{"about":"Rosa"}`), say("Refused."))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Requester: ana, Input: "Run now."}))
	if got := f.ask(ana, false); !strings.Contains(got, "(this person asked)") || !strings.Contains(got, `"Rosa"`) {
		t.Fatalf("their own: %q", got)
	}
	if got := f.ask(bo, true); strings.Contains(got, "this person asked") || strings.Contains(got, "Rosa") {
		t.Fatalf("another person's: %q", got)
	}
}

// A job that only looks may run every hour: it's heard of a few times, and what was done before it is still there.
func TestLooksNeverCrowdOutWhatWasDone(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", trip), say("Added."))
	f.extra = []tool.Tool{look{&gatewayTool{name: "stripe_list", result: tool.Result{Text: "none"}}}}
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "check the mail"}))
	for range runner.DidActs + 2 {
		f.model.add(use("c1", "stripe_list", `{}`), say("Nothing new."))
		f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "look"}))
	}
	got := f.ask(ana, true)
	if strings.Count(got, "Looks that went through: 1") != runner.DidLooks || !strings.Contains(got, trip+" → "+agent.OutcomeDone) || !strings.Contains(got, runner.DidMore) {
		t.Fatalf("%d looks: %q", strings.Count(got, "Looks that went through: 1"), got)
	}
}
