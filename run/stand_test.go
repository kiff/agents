package run_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
)

// paused is a run paused on reqs, stored.
func paused(t *testing.T, runs run.Runs, now time.Time, reqs ...run.Requirement) run.Run {
	t.Helper()
	r := run.New("t1", "payouts", "s1", run.ByOwner, "Connect my shop", now)
	r.Status, r.Paused, r.Requirements = run.Paused, &run.Turn{}, reqs
	r.Requester = run.Requester{Kind: run.ByMember, ID: "ana"}
	if err := runs.Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

func card(id string, reply bool, now time.Time) run.Requirement {
	return run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"` + id + `"}`), Kind: run.KindCard, Reply: reply, Expires: now.Add(run.CardWait)}
}

// A message written while a run waits only on its person's cards is kept as the run's own to answer, the cards stand
// unanswered, and the run may be claimed for that message. The same key again is that message, kept once; another text
// under it is a conflict. A run that waits on a taf's question, or on a held call too, doesn't stand: ErrNotOpen.
func TestAMessageWhileACardWaitsStandsIt(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	runs := memory.NewRuns()
	r := paused(t, runs, now, card("c1", false, now), card("c2", false, now))
	if r.Woken(now) {
		t.Fatal("a run with no message is woken")
	}
	if _, err := run.Claim(ctx, runs, "t1", r.ID, "claim-0", now.Add(time.Minute), now); !errors.Is(err, run.ErrNotReady) {
		t.Fatalf("a run on open cards was claimed: %v", err)
	}
	next, repeat, err := run.Stand(ctx, runs, "t1", r.ID, "is it done?", "k1", ana, now)
	if err != nil || repeat {
		t.Fatal(repeat, err)
	}
	for _, q := range next.Requirements {
		if !q.Stands(now) || !q.Answered.IsZero() {
			t.Errorf("card %s: %+v", q.CallID, q)
		}
	}
	if len(next.Steering) != 1 || !next.Steering[0].Woke || !next.Woken(now) {
		t.Fatalf("the message isn't the run's to answer: %+v", next.Steering)
	}
	if again, repeat, err := run.Stand(ctx, runs, "t1", r.ID, "is it done?", "k1", ana, now); err != nil || !repeat || len(again.Steering) != 1 {
		t.Errorf("sent again: %v %v, %d messages", repeat, err, len(again.Steering))
	}
	if _, _, err := run.Stand(ctx, runs, "t1", r.ID, "something else", "k1", ana, now); !errors.Is(err, run.ErrDedupConflict) {
		t.Errorf("another text under the key: %v", err)
	}
	if _, err := run.Claim(ctx, runs, "t1", r.ID, "claim-1", now.Add(time.Minute), now); err != nil {
		t.Errorf("a woken run wasn't claimed: %v", err)
	}

	question := paused(t, runs, now, card("q1", true, now))
	if _, _, err := run.Stand(ctx, runs, "t1", question.ID, "the live one", "k2", ana, now); !errors.Is(err, run.ErrNotOpen) {
		t.Errorf("a taf's question stood: %v", err)
	}
	held := paused(t, runs, now, card("c3", false, now), run.Requirement{CallID: "h1", Tool: "stripe_refund", Operation: "op1", Exception: "exc_1", Expires: now.Add(time.Hour)})
	if _, _, err := run.Stand(ctx, runs, "t1", held.ID, "is it done?", "k3", ana, now); !errors.Is(err, run.ErrNotOpen) {
		t.Errorf("a card beside a held call stood: %v", err)
	}
}

// A card that stands is answered while its run answers the message, and kept; a card that doesn't stand isn't answered
// while the run works, and an answered card stands no more.
func TestACardThatStandsIsAnsweredWhileItsRunWorks(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	runs := memory.NewRuns()
	r := paused(t, runs, now, card("c1", false, now))
	if _, _, err := run.Stand(ctx, runs, "t1", r.ID, "is it done?", "", run.Requester{Kind: run.ByMember, ID: "ana"}, now); err != nil {
		t.Fatal(err)
	}
	working, err := run.Claim(ctx, runs, "t1", r.ID, "claim-1", now.Add(time.Minute), now)
	if err != nil || working.Status != run.Running {
		t.Fatalf("claimed: %+v %v", working.Status, err)
	}
	next, err := run.AnswerCardKeyed(ctx, runs, "t1", r.ID, "c1", json.RawMessage(`{"answer":"y"}`), "", now)
	if err != nil || next.Requirements[0].Answered.IsZero() || next.Requirements[0].Stands(now) {
		t.Fatalf("the standing card wasn't answered: %+v %v", next.Requirements[0], err)
	}

	other := paused(t, runs, now, card("c2", false, now))
	if _, err := run.Change(ctx, runs, other, now, func(n *run.Run) error { n.Status = run.Running; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := run.AnswerCardKeyed(ctx, runs, "t1", other.ID, "c2", json.RawMessage(`{"answer":"y"}`), "", now); !errors.Is(err, run.ErrNotOpen) {
		t.Errorf("a card that doesn't stand was answered while its run worked: %v", err)
	}
}

// A run woken by its person's message, whose hand-off was lost, goes on from the sweep once the message has waited past
// ResolvedGrace, while its cards still stand; one with no message waits for its cards as before.
func TestTheSweepGoesOnWithAWokenRun(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	runs := memory.NewRunsAt(func() time.Time { return now })
	woken := paused(t, runs, now, card("c1", false, now))
	quiet := paused(t, runs, now, card("c2", false, now))
	if _, _, err := run.Stand(ctx, runs, "t1", woken.ID, "is it done?", "", run.Requester{Kind: run.ByMember, ID: "ana"}, now); err != nil {
		t.Fatal(err)
	}
	got, _ := runs.Get(ctx, "t1", woken.ID)
	if due := got.Due(); due.IsZero() || due.After(now.Add(run.ResolvedGrace)) {
		t.Fatalf("a woken run is due at %v", due)
	}
	var continued []string
	sw := run.Sweeper{Runs: runs, Continue: func(_ context.Context, _, id string) error { continued = append(continued, id); return nil }}
	if _, err := sw.Sweep(ctx, now.Add(run.ResolvedGrace+time.Second), 10); err != nil {
		t.Fatal(err)
	}
	if len(continued) != 1 || continued[0] != woken.ID {
		t.Errorf("the sweep went on with %v; want the woken run alone (%s, not %s)", continued, woken.ID, quiet.ID)
	}
	if got, _ := runs.Get(ctx, "t1", woken.ID); got.Status != run.Paused || !got.Requirements[0].Stands(now) {
		t.Errorf("the sweep changed the woken run: %s, %+v", got.Status, got.Requirements[0])
	}
}

// A card that stands is taken back while its run works, and can't be answered after that; a card answered first stays
// answered, and the take-back says so; a run that isn't working takes nothing back.
func TestACardTakenBackCantBeAnswered(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	runs := memory.NewRuns()
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	r := paused(t, runs, now, card("c1", false, now), card("c2", false, now))
	if _, err := run.TakeBack(ctx, runs, "t1", r.ID, "c1", now); !errors.Is(err, run.ErrNotOpen) {
		t.Errorf("a paused run's card was taken back: %v", err)
	}
	if _, _, err := run.Stand(ctx, runs, "t1", r.ID, "use the other one", "", ana, now); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Claim(ctx, runs, "t1", r.ID, "claim-1", now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	next, err := run.TakeBack(ctx, runs, "t1", r.ID, "c1", now)
	if err != nil || next.Requirements[0].TakenBack.IsZero() || !next.Requirements[0].Resolved(now) || next.Requirements[0].Stands(now) {
		t.Fatalf("taken back: %+v %v", next.Requirements[0], err)
	}
	if _, err := run.AnswerCardKeyed(ctx, runs, "t1", r.ID, "c1", json.RawMessage(`{"answer":"y"}`), "", now); !errors.Is(err, run.ErrNotOpen) {
		t.Errorf("a card taken back was answered: %v", err)
	}
	if _, err := run.AnswerCardKeyed(ctx, runs, "t1", r.ID, "c2", json.RawMessage(`{"answer":"y"}`), "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := run.TakeBack(ctx, runs, "t1", r.ID, "c2", now); !errors.Is(err, run.ErrAnsweredFirst) {
		t.Errorf("a card answered first: %v", err)
	}
	if got, _ := runs.Get(ctx, "t1", r.ID); got.Requirements[1].Answered.IsZero() || !got.Requirements[1].TakenBack.IsZero() {
		t.Errorf("the yes that came first: %+v", got.Requirements[1])
	}
}
