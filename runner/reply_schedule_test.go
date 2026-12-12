package runner_test

import (
	"context"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool/show"
)

// A question in a run a schedule started waits until that schedule's next
// firing, as the job says (the owner's 8b), not a fixed day: a weekly job's
// waits the week. Unanswered by then, the run stops, saying the next run
// took over, and no model turn goes on without the answer.
func TestAScheduledTafsQuestionWaitsUntilTheJobsNextRun(t *testing.T) {
	f := newFixture(t, use("s1", "show", sizeQuestion), say("Which size did you mean?"), say("I'll guess Medium."))
	f.extra = append(f.extra, show.New(show.AskOwner))
	next := f.clock.now().Add(7 * 24 * time.Hour)
	var asked []string
	f.r.NextFiring = func(_ context.Context, tenant, agent, schedule string, after time.Time) time.Time {
		asked = append(asked, tenant+"/"+agent+"/"+schedule)
		return next
	}
	r := f.start(server.Start{Tenant: "t1", Agent: "rae", Input: "Order the jacket.", Trigger: run.BySchedule, Source: "weekly"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || len(got.Requirements) != 1 {
		t.Fatalf("ran to %s with %+v, %v; want paused on the question", got.Status, got.Requirements, err)
	}
	if q := got.Requirements[0]; !q.Reply || !q.UntilNextRun || !q.Expires.Equal(next) {
		t.Fatalf("waits on %+v; want a question until the job's next run %s", q, next)
	}
	if len(asked) != 1 || asked[0] != "t1/rae/weekly" {
		t.Fatalf("asked the next firing of %v; want t1/rae/weekly once", asked)
	}
	turns := len(f.model.requests())

	// Past a day it still waits: the job said a week.
	f.clock.add(run.ReplyWait + time.Hour)
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err == nil {
		t.Fatal("a scheduled question was continued a day in, before the job's next run")
	}
	f.clock.add(next.Sub(f.clock.now()))
	got, err = f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Cancelled || got.Error != runner.FailedNoReplyNextRun {
		t.Fatalf("at the next run the question ended the run %s (%q), %v; want CANCELLED, the next run took over", got.Status, got.Error, err)
	}
	if n := len(f.model.requests()); n != turns {
		t.Fatalf("%d model turns after the question lapsed; want none", n-turns)
	}
}

// A schedule whose next firing isn't known (off, removed, never again, or
// not later than now), a run started any other way, or no NextFiring: the
// question keeps run.ReplyWait and the day's words.
func TestAQuestionKeepsADayWhenTheJobsNextRunIsntKnown(t *testing.T) {
	for name, c := range map[string]struct {
		start server.Start
		next  func(now time.Time) time.Time
		set   bool
	}{
		"schedule off or gone":  {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "gone"}, func(time.Time) time.Time { return time.Time{} }, true},
		"next firing not later": {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "daily"}, func(now time.Time) time.Time { return now }, true},
		"started by its owner":  {server.Start{Requester: ana}, func(now time.Time) time.Time { return now.Add(time.Hour) }, true},
		// An event's run names its event as Source: only the trigger keeps it from the schedule's wait.
		"started by an event": {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByEvent, Source: "evt_1"}, func(now time.Time) time.Time { return now.Add(time.Hour) }, true},
		"no NextFiring":       {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "daily"}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, use("s1", "show", sizeQuestion), say("Which size did you mean?"), say("I'll guess Medium."))
			f.extra = append(f.extra, show.New(show.AskOwner))
			if c.set {
				f.r.NextFiring = func(_ context.Context, _, _, _ string, after time.Time) time.Time { return c.next(after) }
			}
			c.start.Input = "Order the jacket."
			r := f.start(c.start)
			got, err := f.r.Execute(ctx, "t1", r.ID, nil)
			if err != nil || got.Status != run.Paused || len(got.Requirements) != 1 {
				t.Fatalf("ran to %s, %v; want paused on the question", got.Status, err)
			}
			if q := got.Requirements[0]; q.UntilNextRun || !q.Expires.Equal(f.clock.now().Add(run.ReplyWait)) {
				t.Fatalf("waits on %+v; want a question for run.ReplyWait", q)
			}
			f.clock.add(run.ReplyWait + time.Second)
			got, err = f.r.Execute(ctx, "t1", r.ID, nil)
			if err != nil || got.Error != runner.FailedNoReply {
				t.Fatalf("lapsed with %q, %v; want the day's words", got.Error, err)
			}
		})
	}
}

// A card that isn't a question keeps its week in a scheduled run too: only a
// question waits for the job's next run.
func TestAScheduledCardThatIsntAQuestionKeepsItsWeek(t *testing.T) {
	f := newFixture(t, use("s1", "show", whichCard), say("Pick one on the card."), say("I'll ask again later."))
	f.extra = append(f.extra, show.New())
	f.r.NextFiring = func(_ context.Context, _, _, _ string, after time.Time) time.Time { return after.Add(time.Hour) }
	r := f.start(server.Start{Tenant: "t1", Agent: "rae", Input: "Connect my Stripe.", Trigger: run.BySchedule, Source: "hourly"})
	got, _ := f.r.Execute(ctx, "t1", r.ID, nil)
	if q := got.Requirements[0]; q.Reply || q.UntilNextRun || !q.Expires.Equal(f.clock.now().Add(run.CardWait)) {
		t.Fatalf("a card waits on %+v; want run.CardWait", q)
	}
}
