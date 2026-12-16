package run_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
)

// racing is a run store where another write to the run lands between a
// claim's read and its write, once: the approval's answer recorded on the
// run in the same instant its continue claims it (try 6, 16 Dec: both
// continues lost, and the run waited for the next sweep).
type racing struct {
	run.Runs
	raced bool
}

func (s *racing) Put(ctx context.Context, old, next run.Run) error {
	if !s.raced && next.Status == run.Running {
		s.raced = true
		cur, err := s.Runs.Get(ctx, old.Tenant, old.ID)
		if err != nil {
			return err
		}
		if _, err := run.Change(ctx, s.Runs, cur, time.Now(), func(n *run.Run) error { n.Said = "answer recorded"; return nil }); err != nil {
			return err
		}
	}
	return s.Runs.Put(ctx, old, next)
}

// A claim that loses its write to a change that isn't a claim reads the run
// again and takes it: nobody else claimed it, so nothing else would run it
// until the sweep.
func TestAClaimThatLosesToAnotherWriteTriesAgain(t *testing.T) {
	ctx := context.Background()
	base := memory.NewRuns()
	r := run.New("t1", "buyer", "s1", run.ByOwner, "buy one blue pen", time.Now())
	if err := base.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	runs := &racing{Runs: base}
	got, err := run.Claim(ctx, runs, "t1", r.ID, "i1", time.Now().Add(time.Minute), time.Now())
	if err != nil {
		t.Fatalf("the claim lost to a write that wasn't a claim: %v", err)
	}
	if got.Status != run.Running || got.Claim != "i1" || got.Said != "answer recorded" {
		t.Fatalf("claimed %+v, want RUNNING under i1 with the other write kept", got)
	}
}

// Two invocations racing for one run: one claims it, and the other stops,
// as before. Trying again never takes a run another invocation holds.
func TestOfTwoClaimsOneWinsAndTheOtherStops(t *testing.T) {
	ctx := context.Background()
	runs := memory.NewRuns()
	r := run.New("t1", "buyer", "s1", run.ByOwner, "go", time.Now())
	if err := runs.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Claim(ctx, runs, "t1", r.ID, "i1", time.Now().Add(time.Minute), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Claim(ctx, runs, "t1", r.ID, "i2", time.Now().Add(time.Minute), time.Now()); !errors.Is(err, run.ErrTransition) {
		t.Fatalf("a second claim: err = %v, want ErrTransition", err)
	}
	if got, _ := runs.Get(ctx, "t1", r.ID); got.Claim != "i1" {
		t.Fatalf("claim %q, want i1's kept", got.Claim)
	}
}
