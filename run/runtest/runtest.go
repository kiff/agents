// Package runtest checks that a run.Runs keeps the promises the run package
// makes. Every store runs the same checks:
//
//	func TestRuns(t *testing.T) {
//		runtest.Run(t, func(t *testing.T, now func() time.Time) run.Runs { return newRuns(t, now) })
//	}
//
// newRuns gets each check's own clock, which is the store's clock for what has
// expired, and its own t, to clean up after the check.
package runtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
)

// Run runs every check, each against a fresh store from newRuns.
func Run(t *testing.T, newRuns func(t *testing.T, now func() time.Time) run.Runs) {
	checks := []struct {
		name string
		fn   func(*testing.T, run.Runs, *clock)
	}{
		{"CreateAndGet", createAndGet},
		{"TheTransitionTableHolds", theTransitionTableHolds},
		{"OneClaimWins", oneClaimWins},
		{"AStaleWriteIsRefused", aStaleWriteIsRefused},
		{"NoWriteAfterTheLease", noWriteAfterTheLease},
		{"ACancelKeepsTheClaimantsSave", aCancelKeepsTheClaimantsSave},
		{"ASaveAfterAnotherClaimIsRefused", aSaveAfterAnotherClaimIsRefused},
		{"ARunCancelledWhileHeldEndsOnceResolved", aRunCancelledWhileHeldEndsOnceResolved},
		{"ASaveGivesUpOnARunThatKeepsChanging", aSaveGivesUpOnARunThatKeepsChanging},
		{"APausedRunContinuesWhenResolved", aPausedRunContinuesWhenResolved},
		{"ABigPausedTurnIsKept", aBigPausedTurnIsKept},
		{"AnActingTurnIsKeptBesideThePausedOne", anActingTurnIsKeptBesideThePausedOne},
		{"ACrashedRunIsCarriedOnFromItsActingTurn", aCrashedRunIsCarriedOnFromItsActingTurn},
		{"ARunThatWentOnFromAPauseIsCarriedOnFromIt", aRunThatWentOnFromAPauseIsCarriedOnFromIt},
		{"SweepMarksWhatIsDue", sweepMarksWhatIsDue},
		{"SweepLeavesWhatMovedOn", sweepLeavesWhatMovedOn},
		{"SweepContinuesAResolvedPausedRun", sweepContinuesAResolvedPausedRun},
		{"PausedRunsNeverHoldUpCrashRecovery", pausedRunsNeverHoldUpCrashRecovery},
		{"TheSweepAsksForAnAnswerNobodyBrought", theSweepAsksForAnAnswerNobodyBrought},
		{"TheSweepAsksKIFFForItsOwnAnswersAlone", theSweepAsksKIFFForItsOwnAnswersAlone},
		{"AKIFFThatsDownIsAskedAFewTimesASweep", aKIFFThatsDownIsAskedAFewTimesASweep},
		{"TwoRunsOnOneHoldEachGetItsAnswer", twoRunsOnOneHoldEachGetItsAnswer},
		{"ARunKIFFRefusesToBeAskedAboutIsAskedAboutOnce", aRunKIFFRefusesToBeAskedAboutIsAskedAboutOnce},
		{"ARunPausedBeforeItWasAskedForIsAskedFor", aRunPausedBeforeItWasAskedForIsAskedFor},
		{"AGiveUpNeverEndsAContinuedRun", aGiveUpNeverEndsAContinuedRun},
		{"AContinuedRunThatCrashesIsSwept", aContinuedRunThatCrashesIsSwept},
		{"AFinishedRunKeepsNoTurn", aFinishedRunKeepsNoTurn},
		{"AnEditInPlaceIsStored", anEditInPlaceIsStored},
		{"ASweepNeverEndsAJustClaimedRun", aSweepNeverEndsAJustClaimedRun},
		{"SweptRunsExpireAndCancelsHold", sweptRunsExpireAndCancelsHold},
		{"ListNewestFirst", listNewestFirst},
		{"ListBySource", listBySource},
		{"OperatorsListAcrossTenants", operatorsListAcrossTenants},
		{"TenantsListTheirPaused", tenantsListTheirPaused},
		{"ARunIsFoundByItsHold", aRunIsFoundByItsHold},
		{"AnAnswerIsRecordedOnce", anAnswerIsRecordedOnce},
		{"OneAnswerEndsEachWaitOnItsQuestion", oneAnswerEndsEachWaitOnItsQuestion},
		{"AnAnswerOutlivesTheRunsEnd", anAnswerOutlivesTheRunsEnd},
		{"ARunPausedTwiceKeepsBothHolds", aRunPausedTwiceKeepsBothHolds},
		{"WhatARunIsNeverChanges", whatARunIsNeverChanges},
		{"EndedRunsExpire", endedRunsExpire},
		{"TenantsAreApart", tenantsAreApart},
		{"DeleteAgentLeavesNothing", deleteAgentLeavesNothing},
		{"ActiveRunsAreCounted", activeRunsAreCounted},
		{"AChatHasOneRunOfItsPersonsMessages", aChatHasOneRun},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			clock := start()
			c.fn(t, newRuns(t, clock.now), clock)
		})
	}
}

var ctx = context.Background()

// clock is a time that moves only when told. It starts at the real time, so
// a database that expires items by itself never sees a TTL already past.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }
func start() *clock                  { return &clock{t: time.Now().UTC().Truncate(time.Second)} }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// created stores a new PENDING run of agent for tenant.
func created(t *testing.T, s run.Runs, c *clock, tenant, agent string) run.Run {
	t.Helper()
	r := run.New(tenant, agent, "s1", run.ByOwner, "refund order 12", c.now())
	check(t, s.Create(ctx, r))
	return r
}

func get(t *testing.T, s run.Runs, r run.Run) run.Run {
	t.Helper()
	got, err := s.Get(ctx, r.Tenant, r.ID)
	check(t, err)
	return got
}

// Of messages at once in a chat, one is stored and the others are told; the next is stored over the run it read, and never
// over one it didn't. A chat is one tenant's, a run's plain Create leaves it alone, and a deleted run leaves no trace of it.
func aChatHasOneRun(t *testing.T, s run.Runs, c *clock) {
	chatRun := func(tenant, session, want string) {
		t.Helper()
		if got, err := s.ChatRun(ctx, tenant, session); err != nil || got != want {
			t.Fatalf("%s's %s has run %q, %v; want %q", tenant, session, got, err, want)
		}
	}
	message := func() run.Run { return run.New("t1", "refunds", "s1", run.ByOwner, "go", c.now()) }
	created(t, s, c, "t1", "refunds")
	chatRun("t1", "s1", "")
	runs := make([]run.Run, 5)
	errs := make([]error, len(runs))
	var all sync.WaitGroup
	for i := range runs {
		runs[i] = message()
		all.Go(func() { errs[i] = s.CreateInChat(ctx, runs[i], "") })
	}
	all.Wait()
	first := -1
	for i, err := range errs {
		_, gerr := s.Get(ctx, "t1", runs[i].ID)
		switch {
		case err == nil && first < 0 && gerr == nil:
			first = i
		case !errors.Is(err, run.ErrChatRun) || !errors.Is(gerr, run.ErrNotFound):
			t.Fatalf("message %d: %v, and its run read: %v; one is stored, the others told and not stored", i, err, gerr)
		}
	}
	if first < 0 {
		t.Fatal("none was stored")
	}
	chatRun("t1", "s1", runs[first].ID)
	chatRun("t2", "s1", "")
	chatRun("t1", "s2", "")
	next := message()
	if err := s.CreateInChat(ctx, next, "another"); !errors.Is(err, run.ErrChatRun) {
		t.Fatalf("over a run it didn't read: %v", err)
	}
	check(t, s.CreateInChat(ctx, next, runs[first].ID))
	chatRun("t1", "s1", next.ID)
	if err := s.CreateInChat(ctx, next, next.ID); !errors.Is(err, run.ErrExists) {
		t.Fatalf("the same run again: %v", err)
	}
	check(t, s.Delete(ctx, "t1", runs[first].ID))
	chatRun("t1", "s1", next.ID) // a later message's stays
	check(t, s.Delete(ctx, "t1", next.ID))
	chatRun("t1", "s1", "")
}

// claimed is a run claimed by invocation "i1", whose deadline is 15 minutes on.
func claimed(t *testing.T, s run.Runs, c *clock) run.Run {
	t.Helper()
	r := created(t, s, c, "t1", "refunds")
	got, err := run.Claim(ctx, s, "t1", r.ID, "i1", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	return got
}

func set(status run.Status) func(*run.Run) error {
	return func(n *run.Run) error { n.Status = status; return nil }
}

func createAndGet(t *testing.T, s run.Runs, c *clock) {
	r := created(t, s, c, "t1", "refunds")
	if got := get(t, s, r); !reflect.DeepEqual(got, r) {
		t.Fatalf("got %+v\nwant %+v", got, r)
	}
	if err := s.Create(ctx, r); !errors.Is(err, run.ErrExists) {
		t.Fatalf("creating it again: err = %v, want ErrExists", err)
	}
	if _, err := s.Get(ctx, "t1", "missing"); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("a missing run: err = %v, want ErrNotFound", err)
	}
}

// Every move in a run's life goes through, and none other does: the final
// statuses go nowhere.
func theTransitionTableHolds(t *testing.T, s run.Runs, c *clock) {
	all := []run.Status{run.Pending, run.Running, run.Paused, run.Completed, run.Error, run.Cancelled}
	allowed := map[[2]run.Status]bool{
		{run.Pending, run.Running}: true, {run.Pending, run.Cancelled}: true, {run.Pending, run.Error}: true,
		{run.Running, run.Completed}: true, {run.Running, run.Error}: true, {run.Running, run.Cancelled}: true, {run.Running, run.Paused}: true,
		{run.Paused, run.Running}: true, {run.Paused, run.Cancelled}: true,
		{run.Pending, run.Pending}: true, {run.Running, run.Running}: true, {run.Paused, run.Paused}: true,
	}
	for _, from := range all {
		for _, to := range all {
			r := created(t, s, c, "t1", "refunds")
			if from != run.Pending { // put it in from first, straight on the store
				next := r
				next.Status, next.Version = from, r.Version+1
				check(t, s.Put(ctx, r, next))
				r = next
			}
			_, err := run.Change(ctx, s, r, c.now(), set(to))
			stored := get(t, s, r).Status
			switch {
			case allowed[[2]run.Status{from, to}] && (err != nil || stored != to):
				t.Errorf("%s → %s: err = %v, stored %s", from, to, err, stored)
			case !allowed[[2]run.Status{from, to}] && (!errors.Is(err, run.ErrTransition) || stored != from):
				t.Errorf("%s → %s went through: err = %v, stored %s", from, to, err, stored)
			}
		}
	}
}

// Two invocations claim one run at once: exactly one gets it.
func oneClaimWins(t *testing.T, s run.Runs, c *clock) {
	r := created(t, s, c, "t1", "refunds")
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			_, err := run.Claim(ctx, s, "t1", r.ID, string(rune('a'+i)), c.now().Add(time.Minute), c.now())
			errs <- err
		}()
	}
	won := 0
	for range n {
		switch err := <-errs; {
		case err == nil:
			won++
		case errors.Is(err, run.ErrConflict), errors.Is(err, run.ErrTransition):
		default:
			t.Errorf("a losing claim: %v", err)
		}
	}
	got := get(t, s, r)
	if won != 1 || got.Status != run.Running || got.Claim == "" || got.Version != 2 {
		t.Fatalf("%d claims won; stored %+v", won, got)
	}
	if want := c.now().Add(time.Minute + run.LeaseGrace); !got.Lease.Equal(want) {
		t.Fatalf("lease %v, want %v: a minute past the invocation's deadline", got.Lease, want)
	}
}

// A write from a run as read before another change is refused, and stores
// nothing.
func aStaleWriteIsRefused(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	if _, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := run.Change(ctx, s, r, c.now(), set(run.Completed)) // r is the run as it was before the cancel
	if !errors.Is(err, run.ErrConflict) {
		t.Fatalf("stale write: err = %v, want ErrConflict", err)
	}
	if got := get(t, s, r); got.Status != run.Running || !got.Cancel || got.Version != r.Version+1 {
		t.Fatalf("stored %+v", got)
	}
}

// The invocation that claimed a run writes only while its lease lasts; once
// it ran out, or once the sweep marked the run, nothing it writes lands.
func noWriteAfterTheLease(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { n.Cost = 100; return nil })
	check(t, err)
	if r.Claim != "i1" || r.Cost != 100 {
		t.Fatalf("saved %+v", r)
	}
	c.add(16*time.Minute + run.LeaseGrace)
	if _, err := run.Save(ctx, s, r, c.now(), set(run.Completed)); !errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("write after the lease: err = %v, want ErrLeaseLost", err)
	}
	if n, err := (run.Sweeper{Runs: s}).Sweep(ctx, c.now(), 10); err != nil || n != 1 {
		t.Fatalf("sweep marked %d, err = %v", n, err)
	}
	r.Lease = c.now().Add(time.Hour) // a clock gone wrong: the store still refuses
	if _, err := run.Save(ctx, s, r, c.now(), set(run.Completed)); !errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("write after the sweep: err = %v, want ErrLeaseLost", err)
	}
	if got := get(t, s, r); got.Status != run.Error || got.Claim != "" || !got.Lease.IsZero() || !strings.Contains(got.Error, "lease") {
		t.Fatalf("stored %+v", got)
	}
}

// A cancel set while the claimant works doesn't cost the claimant its save:
// Save reads the run again, keeps the cancel, writes the claimant's change,
// and hands back a run that shows the cancel.
func aCancelKeepsTheClaimantsSave(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	if _, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
		t.Fatal(err)
	}
	applied := 0
	saved, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { applied++; n.Cost += 100; return nil })
	check(t, err)
	if !saved.Cancel || saved.Cost != 100 || saved.Status != run.Running || saved.Claim != "i1" {
		t.Fatalf("saved %+v", saved)
	}
	if applied != 2 {
		t.Fatalf("change ran %d times, want once on the stale run and once on the stored one", applied)
	}
	if got := get(t, s, r); !reflect.DeepEqual(got, saved) {
		t.Fatalf("stored %+v\nreturned %+v", got, saved)
	}
	done, err := run.Save(ctx, s, saved, c.now(), set(run.Cancelled))
	check(t, err)
	if done.Status != run.Cancelled || done.Cost != 100 {
		t.Fatalf("ended %+v", done)
	}
}

// A run cancelled while KIFF holds one of its calls pauses, Cancel set, and
// waits for KIFF. Once KIFF has resolved it, it is claimed again, still asked
// to stop, so its claimant records the outcomes and ends it CANCELLED. A
// pending run asked to stop is never claimed.
func aRunCancelledWhileHeldEndsOnceResolved(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	if _, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
		t.Fatal(err)
	}
	paused, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { // from the stale copy
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund"}}
		return nil
	})
	check(t, err)
	if paused.Status != run.Paused || !paused.Cancel || paused.Claim != "" {
		t.Fatalf("paused %+v, want PAUSED, Cancel set", paused)
	}
	if _, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(15*time.Minute), c.now()); !errors.Is(err, run.ErrNotReady) {
		t.Fatalf("claiming it before KIFF answered: err = %v, want ErrNotReady", err)
	}
	_, err = run.Change(ctx, s, paused, c.now(), func(n *run.Run) error { n.Requirements[0].Answered = c.now(); return nil })
	check(t, err)
	again, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	if again.Status != run.Running || !again.Cancel || again.Claim != "i2" {
		t.Fatalf("claimed %+v, want RUNNING, still asked to stop", again)
	}
	done, err := run.Save(ctx, s, again, c.now(), set(run.Cancelled))
	check(t, err)
	if done.Status != run.Cancelled {
		t.Fatalf("ended %+v", done)
	}

	pending := created(t, s, c, "t1", "refunds")
	pending, err = run.Change(ctx, s, pending, c.now(), func(n *run.Run) error { n.Cancel = true; return nil })
	check(t, err)
	if _, err := run.Claim(ctx, s, "t1", pending.ID, "i3", c.now().Add(time.Minute), c.now()); !errors.Is(err, run.ErrCancelled) {
		t.Fatalf("claiming a pending run asked to stop: err = %v, want ErrCancelled", err)
	}
}

// A run that paused and was claimed by another invocation is no longer the
// first claimant's: its stale save writes nothing.
func aSaveAfterAnotherClaimIsRefused(t *testing.T, s run.Runs, c *clock) {
	first := claimed(t, s, c)
	paused, err := run.Save(ctx, s, first, c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Answered: c.now()}}
		return nil
	})
	check(t, err)
	second, err := run.Claim(ctx, s, "t1", paused.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	if _, err := run.Save(ctx, s, first, c.now(), func(n *run.Run) error { n.Cost = 999; return nil }); !errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("the first claimant's stale save: err = %v, want ErrLeaseLost", err)
	}
	if got := get(t, s, first); got.Claim != "i2" || got.Cost != 0 || got.Version != second.Version {
		t.Fatalf("stored %+v", got)
	}
}

// churning is a store whose run changes under every write: each Put first
// bumps the stored run, as a busy server might.
type churning struct {
	run.Runs
	puts int
}

func (c *churning) Put(cx context.Context, prev, next run.Run) error {
	c.puts++
	stored, err := c.Runs.Get(cx, prev.Tenant, prev.ID)
	if err != nil {
		return err
	}
	bumped := stored
	bumped.Version++
	bumped.Output = fmt.Sprintf("bump %d", c.puts)
	if err := c.Runs.Put(cx, stored, bumped); err != nil {
		return err
	}
	return c.Runs.Put(cx, prev, next)
}

// Save gives up on a run that changes under every write, rather than trying
// forever, and says it was a conflict, not a lost lease.
func aSaveGivesUpOnARunThatKeepsChanging(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	busy := &churning{Runs: s}
	_, err := run.Save(ctx, busy, r, c.now(), func(n *run.Run) error { n.Cost = 1; return nil })
	if !errors.Is(err, run.ErrConflict) || errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if busy.puts != run.SaveTries {
		t.Fatalf("%d writes, want %d", busy.puts, run.SaveTries)
	}
}

// A paused run is claimed again, under the same ID, once KIFF has resolved
// every requirement: answered, or expired.
func aPausedRunContinuesWhenResolved(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	held := []run.Requirement{
		{CallID: "c1", Tool: "stripe_refund", Input: json.RawMessage(`{"charge":"ch_1"}`), Operation: "op_1", Expires: c.now().Add(10 * time.Minute)},
		{CallID: "c2", Tool: "stripe_refund", Input: json.RawMessage(`{"charge":"ch_2"}`), Operation: "op_2", Expires: c.now().Add(time.Hour)},
	}
	turn := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "stripe_refund"}}}}
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Status, n.Requirements, n.Paused = run.Paused, held, turn
		return nil
	})
	check(t, err)
	if got := get(t, s, r); got.Status != run.Paused || got.Claim != "" || len(got.Requirements) != 2 || !reflect.DeepEqual(got.Paused, turn) {
		t.Fatalf("paused: %+v", got)
	}
	if _, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Minute), c.now()); !errors.Is(err, run.ErrNotReady) {
		t.Fatalf("claiming with both unresolved: err = %v, want ErrNotReady", err)
	}
	r, err = run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Requirements[1].Answered = c.now(); return nil })
	check(t, err)
	if r.Requirements[1].Answered.IsZero() || get(t, s, r).Requirements[1].Answered.IsZero() {
		t.Fatal("the answer wasn't stored")
	}
	if _, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Minute), c.now()); !errors.Is(err, run.ErrNotReady) {
		t.Fatalf("claiming with one unresolved: err = %v, want ErrNotReady", err)
	}
	c.add(10 * time.Minute) // c1's hold expires: refused, and resolved
	got, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Minute), c.now())
	check(t, err)
	if got.ID != r.ID || got.Status != run.Running || got.Claim != "i2" || got.Paused == nil {
		t.Fatalf("continued: %+v", got)
	}
}

// The turn a run paused in is kept whole, however big what the tools
// returned: the run continues from it.
func aBigPausedTurnIsKept(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	big := strings.Repeat("x", 250<<10) // tool results are capped at 256 KB each
	turn := &run.Turn{Reply: model.Message{Role: model.Assistant}}
	for range 4 {
		turn.Results = append(turn.Results, model.Block{Kind: model.ToolResult, CallID: "c", Result: big})
	}
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { n.Status, n.Paused = run.Paused, turn; return nil })
	check(t, err)
	if got := get(t, s, r); !reflect.DeepEqual(got.Paused, turn) {
		t.Fatalf("the paused turn came back with %d results", len(got.Paused.Results))
	}
	small := &run.Turn{Reply: model.Message{Role: model.Assistant}, Results: []model.Block{{Kind: model.ToolResult, Result: "ok"}}}
	r, err = run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Paused = small; return nil })
	check(t, err)
	if got := get(t, s, r); !reflect.DeepEqual(got.Paused, small) {
		t.Fatalf("a smaller turn came back as %+v", got.Paused)
	}
}

// A running run's acting turn is kept whole, big or not, beside the turn it
// paused in before; it goes once the run leaves RUNNING.
func anActingTurnIsKeptBesideThePausedOne(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	paused := &run.Turn{Reply: model.Message{Role: model.Assistant}, Results: []model.Block{{Kind: model.ToolResult, CallID: "p", Result: "held"}}}
	r, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Paused = paused; return nil })
	check(t, err)
	big := strings.Repeat("x", 250<<10)
	acting := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "refund"}}}}
	for range 4 {
		acting.Results = append(acting.Results, model.Block{Kind: model.ToolResult, CallID: "c1", Result: big})
	}
	r, err = run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Acting = acting; return nil })
	check(t, err)
	if got := get(t, s, r); !reflect.DeepEqual(got.Acting, acting) || !reflect.DeepEqual(got.Paused, paused) {
		t.Fatalf("came back with acting %v, paused %v", got.Acting != nil, got.Paused != nil)
	}
	r, err = run.Save(ctx, s, r, c.now(), set(run.Completed))
	check(t, err)
	if got := get(t, s, r); got.Acting != nil {
		t.Fatalf("an ended run keeps its acting turn")
	}
}

// A RUNNING run whose lease ran out while it acted is carried on: stored
// PAUSED on its acting turn, the call without a result waiting to be repeated
// by its operation ID, and continued, up to run.MaxResumes times; then it
// ends ERROR for the owner to look at. Without Hold, it's marked ERROR as
// before.
func aCrashedRunIsCarriedOnFromItsActingTurn(t *testing.T, s run.Runs, c *clock) {
	acting := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{
		{Kind: model.ToolUse, CallID: "c1", Tool: "refund", Input: json.RawMessage(`{"payment":"pi_1"}`)},
		{Kind: model.ToolUse, CallID: "c2", Tool: "note", Input: json.RawMessage(`{}`)},
	}}, Inputs: map[string]json.RawMessage{"c1": json.RawMessage(`{"payment":"pi_1","note":"By an AI agent."}`)},
		Results: []model.Block{{Kind: model.ToolResult, CallID: "c2", Result: "noted"}}}
	crashed := func(resumes int) run.Run {
		r := claimed(t, s, c)
		r, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { n.Acting, n.Resumes = acting, resumes; return nil })
		check(t, err)
		return r
	}
	var held, continued []string
	sw := run.Sweeper{Runs: s, Ended: func(context.Context, run.Run) error { return nil },
		Hold:     func(_ context.Context, r run.Run) error { held = append(held, r.ID); return nil },
		Continue: func(_ context.Context, _, id string) error { continued = append(continued, id); return nil }}
	r := crashed(0)
	c.add(20 * time.Minute)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	got := get(t, s, r)
	if got.Status != run.Paused || got.Resumes != 1 || got.Acting != nil || got.Claim != "" || !reflect.DeepEqual(got.Paused, acting) {
		t.Fatalf("carried on as %+v", got)
	}
	if len(got.Requirements) != 1 || got.Requirements[0].CallID != "c1" || !got.Requirements[0].Resume() || !got.Requirements[0].Resolved(c.now()) {
		t.Fatalf("waits for %+v, want c1 to repeat", got.Requirements)
	}
	if in := string(got.Requirements[0].Input); in != string(acting.Inputs["c1"]) {
		t.Fatalf("c1 is to repeat as %s, want it as it went", in)
	}
	// Restarted only once its wait is over.
	if !got.Retrying() || !got.Retry.Equal(c.now().Add(run.ResumeWaits[0])) || len(held) != 1 || held[0] != r.ID || len(continued) != 0 {
		t.Fatalf("retry %v, held %v, continued %v", got.Retry, held, continued)
	}
	c.add(run.ResumeWaits[0] + time.Second)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 1 || len(continued) != 1 || continued[0] != r.ID {
		t.Fatalf("after its wait: %d, %v, continued %v", n, err, continued)
	}
	// Each later restart waits longer.
	for i := 1; i < run.MaxResumes; i++ {
		again := crashed(i)
		c.add(20 * time.Minute)
		if _, err := sw.Sweep(ctx, c.now(), 10); err != nil {
			t.Fatal(err)
		}
		if got := get(t, s, again); got.Resumes != i+1 || !got.Retry.Equal(c.now().Add(run.ResumeWaits[i])) {
			t.Fatalf("restart %d: %+v, want it %v away", i+1, got, run.ResumeWaits[i])
		}
	}

	// The last of its restarts used: the owner's to look at.
	last := crashed(run.MaxResumes)
	c.add(20 * time.Minute)
	if _, err := sw.Sweep(ctx, c.now(), 10); err != nil {
		t.Fatal(err)
	}
	if got := get(t, s, last); got.Status != run.Error || got.Error != run.NeedsYou {
		t.Fatalf("after %d restarts: %+v", run.MaxResumes, got)
	}

	// No Hold: ERROR, as a run that crashed always was.
	plain := crashed(0)
	c.add(20 * time.Minute)
	if _, err := (run.Sweeper{Runs: s}).Sweep(ctx, c.now(), 10); err != nil {
		t.Fatal(err)
	}
	if got := get(t, s, plain); got.Status != run.Error {
		t.Fatalf("without Hold: %+v", got)
	}
}

// A RUNNING run that went on from a pause, and whose lease ran out before it
// acted again, is stored PAUSED on that pause as it was: its turn, what each
// call came to, and that its record has it. One that never paused starts over.
func aRunThatWentOnFromAPauseIsCarriedOnFromIt(t *testing.T, s run.Runs, c *clock) {
	turn := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{
		{Kind: model.ToolUse, CallID: "c1", Tool: "refund", Input: json.RawMessage(`{"payment":"pi_1"}`)},
	}}, Recorded: true}
	answered := []run.Requirement{{CallID: "c1", Tool: "refund", Input: json.RawMessage(`{"payment":"pi_1"}`), Exception: "exc_1", Answer: "denied", Answered: c.now().UTC()}}
	refused := []run.Call{{Tool: "refund", Input: json.RawMessage(`{"payment":"pi_1"}`)}}
	sw := run.Sweeper{Runs: s, Ended: func(context.Context, run.Run) error { return nil },
		Hold:     func(context.Context, run.Run) error { return nil },
		Continue: func(context.Context, string, string) error { return nil }}
	went := claimed(t, s, c)
	went, err := run.Change(ctx, s, went, c.now(), func(n *run.Run) error {
		n.Paused, n.Requirements, n.NotAgain = turn, answered, refused
		return nil
	})
	check(t, err)
	fresh := claimed(t, s, c)
	c.add(20 * time.Minute)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 2 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	got := get(t, s, went)
	if !got.Retrying() || !reflect.DeepEqual(got.Paused, turn) || !reflect.DeepEqual(got.Requirements, answered) || !reflect.DeepEqual(got.NotAgain, refused) {
		t.Fatalf("carried on as %+v", got)
	}
	if got := get(t, s, fresh); !got.Retrying() || !reflect.DeepEqual(got.Paused, &run.Turn{}) || len(got.Requirements) != 0 {
		t.Fatalf("one that never paused: %+v", got)
	}
}

// The sweep marks ERROR a RUNNING run whose lease ran out and a PENDING run
// nobody claimed in time, oldest first; nothing else. A RUNNING run's lease
// reaches run.LeaseSpan ahead of its last renewal (the invocation's
// heartbeat): renewed, it isn't due; left alone, it is.
func sweepMarksWhatIsDue(t *testing.T, s run.Runs, c *clock) {
	pending := created(t, s, c, "t1", "refunds")
	running := claimed(t, s, c) // lease: run.LeaseSpan on, renewed by its invocation
	paused := claimed(t, s, c)
	paused, err := run.Save(ctx, s, paused, c.now(), set(run.Paused))
	check(t, err)
	if due, err := s.Due(ctx, c.now(), 10); err != nil || len(due) != 0 {
		t.Fatalf("due now: %d, err = %v", len(due), err)
	}
	for range 2 {
		c.add(run.LeaseSpan - time.Second)
		if _, err := run.Renew(ctx, s, "t1", running.ID, running.Claim, c.now().Add(15*time.Minute), c.now()); err != nil {
			t.Fatalf("renew: %v", err)
		}
	}
	c.add(run.PendingTimeout + time.Second - 2*(run.LeaseSpan-time.Second))
	due, err := s.Due(ctx, c.now(), 10)
	check(t, err)
	if len(due) != 1 || due[0].ID != pending.ID {
		t.Fatalf("due once the pending wait is over, the running one renewed: %v", ids(due))
	}
	c.add(16 * time.Minute) // the running one's invocation is gone: no renewal
	var ended []string
	sw := run.Sweeper{Runs: s, Ended: func(_ context.Context, r run.Run) error { ended = append(ended, r.ID); return nil }}
	n, err := sw.Sweep(ctx, c.now(), 10)
	check(t, err)
	if n != 2 || !slices.Equal(ended, []string{running.ID}) {
		t.Fatalf("swept %d, ended %v, want both marked and only the running one's recording ended: a pending run has none", n, ended)
	}
	for _, r := range []run.Run{pending, running} {
		if got := get(t, s, r); got.Status != run.Error || got.Error == "" {
			t.Fatalf("after the sweep: %+v", got)
		}
	}
	if got := get(t, s, paused); got.Status != run.Paused {
		t.Fatalf("a paused run was swept: %+v", got)
	}
	if due, _ := s.Due(ctx, c.now(), 10); len(due) != 0 {
		t.Fatalf("still due after the sweep: %v", ids(due))
	}
}

// A paused run is due once every requirement is answered or has expired:
// the sweep continues it, and while it stays paused, again after a wait that
// doubles each time, so runs due after it are still swept. It is marked ERROR
// PausedGiveUp later. A requirement that never expires keeps its run waiting
// for the answer.
func sweepContinuesAResolvedPausedRun(t *testing.T, s run.Runs, c *clock) {
	pause := func(held ...run.Requirement) run.Run {
		t.Helper()
		r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
			n.Status, n.Requirements = run.Paused, held
			return nil
		})
		check(t, err)
		return r
	}
	r := pause(run.Requirement{CallID: "c1", Tool: "stripe_refund", Operation: "op_1", Expires: c.now().Add(time.Hour)},
		run.Requirement{CallID: "c2", Tool: "stripe_refund", Operation: "op_2", Expires: c.now().Add(2 * time.Hour)})
	waits := pause(run.Requirement{CallID: "c1", Tool: "stripe_refund", Operation: "op_3"})
	var continued, ended []string
	var fail error
	sw := run.Sweeper{Runs: s,
		Continue: func(_ context.Context, tenant, id string) error {
			continued = append(continued, tenant+"/"+id)
			return fail
		},
		Ended: func(_ context.Context, r run.Run) error { ended = append(ended, r.ID); return nil },
	}
	sweep := func(limit, want int) {
		t.Helper()
		if n, err := sw.Sweep(ctx, c.now(), limit); n != want || !errors.Is(err, fail) {
			t.Fatalf("swept %d, want %d; err = %v", n, want, err)
		}
	}

	c.add(time.Hour + run.ResolvedGrace + time.Second) // c1 expired; c2 waits
	sweep(10, 0)
	r, err := run.Change(ctx, s, get(t, s, r), c.now(), func(n *run.Run) error { n.Requirements[1].Answered = c.now(); return nil })
	check(t, err)
	sweep(10, 0) // answered just now: the alert's own continue goes first
	c.add(run.ResolvedGrace - 4*time.Minute + time.Minute)
	late := created(t, s, c, "t1", "refunds") // due a minute after r
	c.add(4*time.Minute + time.Second)
	sweep(1, 1)
	if got := get(t, s, r); got.Retries != 1 || !got.Retry.Equal(c.now().Add(2*run.ResolvedGrace)) {
		t.Fatalf("after one continue: retries %d, retry %v", got.Retries, got.Retry)
	}
	c.add(time.Minute)
	sweep(1, 1) // r waits; late is next: a pending run nobody claimed is dispatched again, once per look
	if got := get(t, s, late); got.Status != run.Pending || got.Resumes != 1 || !got.Wait.Equal(c.now().Add(run.PendingTimeout)) {
		t.Fatalf("a run due after a paused one wasn't swept: %+v", got)
	}
	c.add(time.Minute + time.Second)
	fail = errors.New("invoke failed")
	sweep(10, 0) // still paused, so due again; a continue that fails is an error
	fail = nil
	sweep(10, 0) // and it waits 4 minutes more
	if want := []string{"t1/" + r.ID, "t1/" + late.ID, "t1/" + r.ID}; !slices.Equal(continued, want) || len(ended) != 0 {
		t.Fatalf("continued %v, ended %v; want %v", continued, ended, want)
	}
	if got := get(t, s, r); got.Status != run.Paused || got.Retries != 2 {
		t.Fatalf("a continued run was marked: %+v", got)
	}

	c.add(run.PausedGiveUp)
	sweep(10, 2) // r is given up on; late, still unclaimed, is dispatched again
	if got := get(t, s, r); got.Status != run.Error || !strings.Contains(got.Error, "KIFF resolved") || !slices.Equal(ended, []string{r.ID}) {
		t.Fatalf("given up: %s %q, ended %v", got.Status, got.Error, ended)
	}
	if len(continued) != 4 || continued[3] != "t1/"+late.ID {
		t.Fatalf("continued after giving up: %v", continued)
	}
	if got := get(t, s, waits); got.Status != run.Paused {
		t.Fatalf("a run waiting for an answer was swept: %+v", got)
	}
	if due, _ := s.Due(ctx, c.now(), 10); len(due) != 0 {
		t.Fatalf("still due: %v", ids(due))
	}
}

// More resolved paused runs than the sweep's limit, all due before a
// PENDING run nobody claimed and a RUNNING run whose lease ran out: one sweep
// still marks both, with nothing to continue the paused ones. Each paused run
// it looked at waits longer before its next look.
func pausedRunsNeverHoldUpCrashRecovery(t *testing.T, s run.Runs, c *clock) {
	var paused []run.Run
	for i := range 3 {
		r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
			n.Status = run.Paused
			n.Requirements = []run.Requirement{{CallID: fmt.Sprint("c", i), Tool: "stripe_refund", Operation: fmt.Sprint("op_", i), Expires: c.now()}}
			return nil
		})
		check(t, err)
		paused = append(paused, r)
	}
	c.add(run.ResolvedGrace + time.Second)
	running := claimed(t, s, c)
	pending := created(t, s, c, "t1", "refunds")
	c.add(16*time.Minute + run.LeaseGrace)
	if n, err := (run.Sweeper{Runs: s}).Sweep(ctx, c.now(), 2); err != nil || n != 2 {
		t.Fatalf("swept %d, err = %v; want the pending and the running run marked", n, err)
	}
	for _, r := range []run.Run{running, pending} {
		if got := get(t, s, r); got.Status != run.Error {
			t.Fatalf("crash recovery waited on paused runs: %s", got.Status)
		}
	}
	retried := 0
	for _, r := range paused {
		if got := get(t, s, r); got.Status != run.Paused {
			t.Fatalf("a paused run was marked: %s", got.Status)
		} else if got.Retries == 1 && got.Retry.After(c.now()) {
			retried++
		}
	}
	if retried != 2 {
		t.Fatalf("%d paused runs backed off, want the 2 the limit allows", retried)
	}
	due, err := s.DuePaused(ctx, c.now(), 10)
	if check(t, err); len(due) != 1 {
		t.Fatalf("paused runs still due: %v, want the one past the limit", ids(due))
	}
	if due, _ := s.Due(ctx, c.now(), 10); len(due) != 0 {
		t.Fatalf("a paused run in the crash queue: %v", ids(due))
	}
}

// held is a call KIFF holds as exception for a day.
func held(call, exception string, c *clock) run.Requirement {
	return run.Requirement{CallID: call, Tool: "send_mail", Operation: "op_" + call, Exception: exception, Expires: c.now().Add(24 * time.Hour)}
}

func pausedOn(t *testing.T, s run.Runs, c *clock, reqs ...run.Requirement) run.Run {
	t.Helper()
	r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
		n.Status, n.Requirements, n.Paused = run.Paused, reqs, &run.Turn{}
		return nil
	})
	check(t, err)
	return r
}

// A person's answer whose alert never came: the sweep asks KIFF 5 minutes after the run paused, then after 10, 20 and 40
// more, and then once an hour. With an answer recorded the run goes on, a minute later, and is asked about no more.
func theSweepAsksForAnAnswerNobodyBrought(t *testing.T, s run.Runs, c *clock) {
	r := pausedOn(t, s, c, held("c1", "exc_1", c))
	began, answers := c.now(), map[string]string{}
	var asked, continued []time.Duration
	sw := run.Sweeper{Runs: s,
		Answers: func(_ context.Context, got run.Run) (map[string]string, error) {
			if got.ID != r.ID {
				t.Errorf("asked about %s", got.ID)
			}
			asked = append(asked, c.now().Sub(began).Round(time.Minute))
			return answers, nil
		},
		Continue: func(context.Context, string, string) error {
			continued = append(continued, c.now().Sub(began).Round(time.Minute))
			return nil
		},
	}
	sweep := func(until time.Duration) {
		t.Helper()
		for c.now().Sub(began) < until {
			c.add(time.Minute)
			_, err := sw.Sweep(ctx, c.now().Add(time.Second), 10)
			check(t, err)
		}
	}
	sweep(4 * time.Hour)
	want := []time.Duration{5, 16, 37, 78, 139, 200} // at the first sweep past each
	for i := range want {
		want[i] *= time.Minute
	}
	if !slices.Equal(asked, want) || len(continued) != 0 {
		t.Fatalf("asked after %v, want %v; continued %v", asked, want, continued)
	}
	if got := get(t, s, r); got.Paused == nil || got.Requirements[0].Resolved(c.now()) {
		t.Fatalf("a run nobody answered: %+v", got)
	}
	answers["exc_1"] = "approved"
	sweep(4*time.Hour + 20*time.Minute)
	if len(continued) != 0 {
		t.Fatalf("continued before anybody asked: %v", continued)
	}
	sweep(4*time.Hour + 24*time.Minute)
	if got := get(t, s, r); got.Requirements[0].Answer != "approved" || !got.Ask.IsZero() || got.Asks != 0 || got.Paused == nil {
		t.Fatalf("once answered: %+v", got)
	}
	if len(continued) == 0 || continued[0] > 4*time.Hour+23*time.Minute {
		t.Fatalf("continued after %v, want at the next look", continued)
	}
	n := len(asked)
	sweep(9 * time.Hour)
	if len(asked) != n || n != len(want)+1 {
		t.Fatalf("asked %d times, and %d once it was answered", n, len(asked)-n)
	}
}

// A run waits on several things at once. KIFF is asked while one of them is a held call's answer: not for a card, an event
// or a hand-over alone, and no longer once the hold ran out, though the card beside it goes on waiting. What it says of the
// held calls is recorded on them, on the second of two equal calls whose first was answered already too.
func theSweepAsksKIFFForItsOwnAnswersAlone(t *testing.T, s run.Runs, c *clock) {
	card := run.Requirement{CallID: "card", Tool: "show", Kind: run.KindCard, Expires: c.now().Add(run.CardWait)}
	hand := run.Requirement{CallID: "hand", Tool: "browse_hand", Exception: run.HandException("h1")}
	event := run.Requirement{CallID: "event", Tool: "call_out", Kind: run.KindEvent, Expires: c.now().Add(time.Hour)}
	for _, q := range []run.Requirement{card, hand, event} {
		if r := pausedOn(t, s, c, q); !r.Ask.IsZero() {
			t.Fatalf("KIFF is asked for %s's answer", q.CallID)
		}
	}
	ofOne, ofTwo := held("c1", "exc_1", c), held("c2", "exc_1", c)
	ofOne.Answered, ofOne.Answer = c.now(), "approved"
	left := pausedOn(t, s, c, ofOne, ofTwo, held("c3", "exc_3", c), hand)
	short := held("c4", "exc_4", c)
	short.Expires = c.now().Add(10 * time.Minute)
	beside := pausedOn(t, s, c, short, card)
	asked := map[string]int{}
	sw := run.Sweeper{Runs: s, Answers: func(_ context.Context, r run.Run) (map[string]string, error) {
		asked[r.ID]++
		if r.ID == left.ID {
			return map[string]string{"exc_1": "approved", run.HandException("h1"): "approved"}, nil
		}
		return nil, nil
	}}
	c.add(run.AskAfter + time.Second)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 1 || len(asked) != 2 {
		t.Fatalf("swept %d, asked %v, err = %v", n, asked, err)
	}
	got := get(t, s, left)
	if q := got.Requirements; q[1].Answer != "approved" || q[2].Answer != "" || q[3].Answer != "" || !q[0].Answered.Equal(ofOne.Answered) {
		t.Fatalf("recorded %+v", q)
	}
	if got.Ask.IsZero() {
		t.Fatal("the third call's answer is asked for no more")
	}
	c.add(30 * time.Minute)
	for range 2 {
		_, err := sw.Sweep(ctx, c.now(), 10)
		check(t, err)
	}
	if got := get(t, s, beside); asked[beside.ID] != 1 || !got.Ask.IsZero() || got.Status != run.Paused {
		t.Fatalf("its hold ran out, and it was asked about %d times: %+v", asked[beside.ID], got)
	}
	check(t, s.Delete(ctx, left.Tenant, left.ID))
	if due, err := s.DueAsk(ctx, c.now().Add(24*time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("still to be asked about: %v, %v", ids(due), err)
	}
}

// With KIFF down, a sweep asks AskFailures times and leaves the rest for the next. It fails nothing, and a run that can go
// on goes on.
func aKIFFThatsDownIsAskedAFewTimesASweep(t *testing.T, s run.Runs, c *clock) {
	for range run.AskFailures + 2 {
		pausedOn(t, s, c, held("c1", run.NewID(), c))
	}
	answered := held("c9", "exc_9", c)
	answered.Answered, answered.Answer = c.now(), "approved"
	on := pausedOn(t, s, c, answered)
	asked := map[string]int{}
	var continued []string
	sw := run.Sweeper{Runs: s,
		Answers: func(_ context.Context, r run.Run) (map[string]string, error) {
			asked[r.ID]++
			return nil, errors.New("KIFF is down")
		},
		Continue: func(_ context.Context, _, id string) error { continued = append(continued, id); return nil },
	}
	c.add(run.AskAfter + time.Second)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 1 || len(asked) != run.AskFailures || !slices.Equal(continued, []string{on.ID}) {
		t.Fatalf("swept %d, asked about %d, continued %v, err = %v", n, len(asked), continued, err)
	}
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 0 || len(asked) != run.AskFailures+2 {
		t.Fatalf("the next sweep: %d, asked about %d, err = %v", n, len(asked), err)
	}
	for id, n := range asked {
		if n != 1 {
			t.Errorf("%s was asked about %d times", id, n)
		}
	}
}

// KIFF joins a later run's call to an equal one that's still held, so two runs wait on one hold, which names the later one
// alone. The sweep brings the answer to each, on its own ask, and the alert's still goes to the one the hold names.
func twoRunsOnOneHoldEachGetItsAnswer(t *testing.T, s run.Runs, c *clock) {
	first := pausedOn(t, s, c, held("c1", "exc_1", c))
	c.add(time.Minute)
	second := pausedOn(t, s, c, held("c2", "exc_1", c))
	_, err := run.Change(ctx, s, get(t, s, first), c.now(), func(*run.Run) error { return nil }) // stored again, and the hold still names the second
	check(t, err)
	if r, err := s.ByHold(ctx, "t1", "exc_1"); err != nil || r.ID != second.ID {
		t.Fatalf("the hold names %s, %v: want the last run to pause on it", r.ID, err)
	}
	asked := map[string]int{}
	sw := run.Sweeper{Runs: s, Continue: func(context.Context, string, string) error { return nil },
		Answers: func(_ context.Context, r run.Run) (map[string]string, error) {
			asked[r.ID]++
			return map[string]string{"exc_1": "approved"}, nil
		}}
	c.add(run.AskAfter - time.Minute + time.Second)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if a, b := get(t, s, first), get(t, s, second); a.Requirements[0].Answer != "approved" || b.Requirements[0].Answer != "" {
		t.Fatalf("asked about the first: %q on it, %q on the second", a.Requirements[0].Answer, b.Requirements[0].Answer)
	}
	c.add(time.Minute)
	if _, err := sw.Sweep(ctx, c.now(), 10); err != nil {
		t.Fatal(err)
	}
	if b := get(t, s, second); b.Requirements[0].Answer != "approved" || asked[first.ID] != 1 || asked[second.ID] != 1 {
		t.Fatalf("the second has %q, asked %v", b.Requirements[0].Answer, asked)
	}
}

// A key that KIFF refuses is an answer about that key's runs alone: they hold up nobody else's, and aren't asked about
// again. An answer that still comes counts, and with none their holds end them.
func aRunKIFFRefusesToBeAskedAboutIsAskedAboutOnce(t *testing.T, s run.Runs, c *clock) {
	refused := map[string]bool{}
	var one run.Run
	for i := range run.AskFailures + 1 {
		first := held("c1", fmt.Sprintf("exc_first_%d", i), c)
		first.Expires = c.now().Add(time.Hour) // the run waits past it, for the other
		one = pausedOn(t, s, c, first, held("c2", fmt.Sprintf("exc_last_%d", i), c))
		refused[one.ID] = true
	}
	c.add(time.Second)
	other := pausedOn(t, s, c, held("c1", "exc_other", c))
	asked := map[string]int{}
	sw := run.Sweeper{Runs: s, Continue: func(context.Context, string, string) error { return nil },
		Answers: func(_ context.Context, r run.Run) (map[string]string, error) {
			asked[r.ID]++
			if refused[r.ID] {
				return nil, fmt.Errorf("%w: 401", run.ErrAskRefused)
			}
			return map[string]string{"exc_other": "approved"}, nil
		}}
	c.add(run.AskAfter + time.Second)
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || len(asked) != run.AskFailures+2 {
		t.Fatalf("swept %d, asked about %d, err = %v: three refused runs held up the rest", n, len(asked), err)
	}
	if got := get(t, s, other); got.Requirements[0].Answer != "approved" {
		t.Fatalf("the run behind the refused ones has no answer: %+v", got.Requirements)
	}
	for range 22 {
		c.add(time.Hour)
		if _, err := sw.Sweep(ctx, c.now(), 10); err != nil {
			t.Fatal(err)
		}
		if n, err := run.AskStanding(ctx, s, c.now()); err != nil || n != 0 { // a new copy's first sweep
			t.Fatalf("given an ask again: %d, %v", n, err)
		}
	}
	for id := range refused {
		if asked[id] != 1 {
			t.Errorf("a refused run was asked about %d times", asked[id])
		}
	}
	if got, err := run.Answer(ctx, s, one.Tenant, one.Requirements[1].Exception, "approved", c.now()); err != nil || !got.Ask.IsZero() {
		t.Fatalf("the alert came after all: %+v, %v", got, err)
	}
	c.add(2 * time.Hour)
	if _, err := sw.Sweep(ctx, c.now(), 10); err != nil {
		t.Fatal(err)
	}
	if due, err := s.DueAsk(ctx, c.now().Add(48*time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("still queued to be asked about once the holds ran out: %v, %v", ids(due), err)
	}
}

// A run that paused under a version that kept no Ask gets one, whole as it was, and no other run does.
func aRunPausedBeforeItWasAskedForIsAskedFor(t *testing.T, s run.Runs, c *clock) {
	r := pausedOn(t, s, c, held("c1", "exc_1", c))
	old := r
	old.Ask, old.Version = time.Time{}, r.Version+1
	check(t, s.Put(ctx, r, old))
	pausedOn(t, s, c, run.Requirement{CallID: "card", Tool: "show", Kind: run.KindCard, Expires: c.now().Add(run.CardWait)})
	c.add(time.Hour)
	if due, err := s.DueAsk(ctx, c.now(), 10); err != nil || len(due) != 0 {
		t.Fatalf("asked about already: %v, %v", ids(due), err)
	}
	for _, want := range []int{1, 0} {
		if n, err := run.AskStanding(ctx, s, c.now()); err != nil || n != want {
			t.Fatalf("given to %d, want %d; err = %v", n, want, err)
		}
	}
	if got := get(t, s, r); !got.Ask.Equal(c.now().Add(run.AskAfter)) || got.Paused == nil || !got.Due().Equal(old.Due()) {
		t.Fatalf("given: %+v", got)
	}
}

// stalePaused is a store whose DuePaused, and first Get of the run, answer
// with the run as it was before a continue claimed it.
type stalePaused struct {
	run.Runs
	r    run.Run
	read *bool
}

func (s stalePaused) DuePaused(context.Context, time.Time, int) ([]run.Run, error) {
	return []run.Run{s.r}, nil
}

func (s stalePaused) Get(_ context.Context, tenant, id string) (run.Run, error) {
	if tenant == s.r.Tenant && id == s.r.ID && !*s.read {
		*s.read = true
		return s.r, nil
	}
	return s.Runs.Get(ctx, tenant, id)
}

// A continue that claims a paused run between the sweep's read and its
// give-up wins: the sweep claims nothing, ends no recording and marks
// nothing.
func aGiveUpNeverEndsAContinuedRun(t *testing.T, s run.Runs, c *clock) {
	r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Operation: "op_1", Expires: c.now()}}
		return nil
	})
	check(t, err)
	c.add(run.ResolvedGrace + run.PausedGiveUp + time.Second)
	before := get(t, s, r)
	_, err = run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	ended := 0
	sw := run.Sweeper{Runs: stalePaused{s, before, new(bool)}, Ended: func(context.Context, run.Run) error { ended++; return nil }}
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 0 || ended != 0 {
		t.Fatalf("swept %d, ended %d, err = %v: the continue had claimed it", n, ended, err)
	}
	if got := get(t, s, r); got.Status != run.Running || got.Claim != "i2" {
		t.Fatalf("after the sweep: %s, claim %q; want the continue's", got.Status, got.Claim)
	}
}

// A run that moved on between the sweep's read and its write is left as it
// is; a run whose recording couldn't be ended stays due, for the next sweep.
func sweepLeavesWhatMovedOn(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	c.add(16*time.Minute + run.LeaseGrace)
	broken := errors.New("store down")
	if n, err := (run.Sweeper{Runs: s, Ended: func(context.Context, run.Run) error { return broken }}).Sweep(ctx, c.now(), 10); n != 0 || !errors.Is(err, broken) {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := get(t, s, r); got.Status != run.Running {
		t.Fatalf("marked although its recording wasn't ended: %+v", got)
	}
	n, err := (run.Sweeper{Runs: s, Ended: func(context.Context, run.Run) error {
		_, err := run.Change(ctx, s, get(t, s, r), c.now(), func(n *run.Run) error { n.Cost = 7; return nil }) // a write just now
		return err
	}}).Sweep(ctx, c.now(), 10)
	if err != nil || n != 0 {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := get(t, s, r); got.Status != run.Running || got.Cost != 7 {
		t.Fatalf("the run was swept over a newer write: %+v", got)
	}
}

// A run continued from PAUSED still holds its paused turn until its first
// Save; if its invocation crashes before that, the sweep still marks it, and
// the turn goes with it.
func aContinuedRunThatCrashesIsSwept(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	turn := &run.Turn{Results: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: strings.Repeat("x", 400<<10)}}}
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { n.Status, n.Paused = run.Paused, turn; return nil })
	check(t, err)
	r, err = run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	if r.Paused == nil {
		t.Fatal("the continued run lost its turn")
	}
	c.add(16*time.Minute + run.LeaseGrace) // i2 crashed
	if n, err := (run.Sweeper{Runs: s}).Sweep(ctx, c.now(), 10); err != nil || n != 1 {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := get(t, s, r); got.Status != run.Error || got.Paused != nil {
		t.Fatalf("after the sweep: %s, paused turn kept: %v", got.Status, got.Paused != nil)
	}
}

// A run that ends, by the sweep or otherwise, keeps nothing of what tools
// returned: its paused turn goes.
func aFinishedRunKeepsNoTurn(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	turn := &run.Turn{Results: []model.Block{{Kind: model.ToolResult, Result: "customer data"}}}
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { n.Status, n.Paused = run.Paused, turn; return nil })
	check(t, err)
	r, err = run.Change(ctx, s, r, c.now(), set(run.Cancelled))
	check(t, err)
	if r.Paused != nil || get(t, s, r).Paused != nil {
		t.Fatal("a cancelled run kept its paused turn")
	}
}

// A change may edit the paused turn or a requirement in place: what it edits
// is stored, and the run it started from is left as it was.
func anEditInPlaceIsStored(t *testing.T, s run.Runs, c *clock) {
	r := claimed(t, s, c)
	turn := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Input: json.RawMessage(`{"a":1}`)}}},
		Inputs:  map[string]json.RawMessage{"c1": json.RawMessage(`{"a":1}`)},
		Results: []model.Block{{Kind: model.ToolResult, CallID: "c0", Result: "before"}}}
	held := []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Input: json.RawMessage(`{"a":1}`), Operation: "op_1", Expires: c.now().Add(time.Hour)}}
	r, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error { n.Status, n.Paused, n.Requirements = run.Paused, turn, held; return nil })
	check(t, err)
	r = get(t, s, r)
	next, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Paused.Results[0].Result = "after"
		n.Paused.Reply.Blocks[0].Input[5] = '2'
		n.Paused.Inputs["c1"][5] = '2'
		n.Requirements[0].Input[5] = '2'
		return nil
	})
	check(t, err)
	if r.Paused.Results[0].Result != "before" || string(r.Paused.Reply.Blocks[0].Input) != `{"a":1}` || string(r.Paused.Inputs["c1"]) != `{"a":1}` || string(r.Requirements[0].Input) != `{"a":1}` {
		t.Fatalf("the change reached the run it started from: %+v", r)
	}
	got := get(t, s, next)
	if got.Version != r.Version+1 || got.Paused.Results[0].Result != "after" || string(got.Paused.Reply.Blocks[0].Input) != `{"a":2}` || string(got.Paused.Inputs["c1"]) != `{"a":2}` || string(got.Requirements[0].Input) != `{"a":2}` {
		t.Fatalf("stored: version %d, result %q, call input %s, gone out as %s, requirement input %s",
			got.Version, got.Paused.Results[0].Result, got.Paused.Reply.Blocks[0].Input, got.Paused.Inputs["c1"], got.Requirements[0].Input)
	}
}

// stale is a store whose Due answers with what it read before a claim landed.
type stale struct {
	run.Runs
	due []run.Run
}

func (s stale) Due(context.Context, time.Time, int) ([]run.Run, error) { return s.due, nil }

// A run claimed after the sweep read it as due is neither marked nor has its
// recording ended: the sweep reads it again, and it's no longer due.
func aSweepNeverEndsAJustClaimedRun(t *testing.T, s run.Runs, c *clock) {
	for _, from := range []run.Status{run.Pending, run.Running} {
		var r run.Run
		if from == run.Pending {
			r = created(t, s, c, "t1", "refunds")
			c.add(run.PendingTimeout + time.Second)
		} else {
			r = claimed(t, s, c)
			c.add(16*time.Minute + run.LeaseGrace)
		}
		all, err := s.Due(ctx, c.now(), 10)
		check(t, err)
		due := slices.DeleteFunc(all, func(d run.Run) bool { return d.ID != r.ID }) // only this pass's run
		if len(due) != 1 {
			t.Fatalf("%s: the run isn't due: %v", from, ids(all))
		}
		if from == run.Running { // a run whose lease ran out isn't claimed again, but it may be cancelled
			_, err = run.Change(ctx, s, get(t, s, r), c.now(), func(n *run.Run) error { n.Status = run.Cancelled; return nil })
		} else {
			_, err = run.Claim(ctx, s, "t1", r.ID, "late", c.now().Add(15*time.Minute), c.now())
		}
		check(t, err)
		ended := 0
		sw := run.Sweeper{Runs: stale{s, due}, Ended: func(context.Context, run.Run) error { ended++; return nil }}
		if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 0 || ended != 0 {
			t.Fatalf("%s: swept %d, ended %d, err = %v: the run had moved on", from, n, ended, err)
		}
		if got := get(t, s, r); got.Status == run.Error {
			t.Fatalf("%s: marked ERROR after it moved on", from)
		}
	}
}

// The sweep gives what it ends an expiry from the caller's keep rules; a run
// that was asked to stop ends CANCELLED, as asked.
func sweptRunsExpireAndCancelsHold(t *testing.T, s run.Runs, c *clock) {
	plain := created(t, s, c, "t1", "refunds")
	stopped := created(t, s, c, "t1", "refunds")
	stopped, err := run.Change(ctx, s, stopped, c.now(), func(n *run.Run) error { n.Cancel = true; return nil })
	check(t, err)
	c.add(run.PendingTimeout + time.Second)
	sw := run.Sweeper{Runs: s, Expires: func(r run.Run) time.Time { return c.now().Add(24 * time.Hour) }}
	if n, err := sw.Sweep(ctx, c.now(), 10); err != nil || n != 2 {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := get(t, s, stopped); got.Status != run.Cancelled {
		t.Fatalf("a run asked to stop ended %s, want CANCELLED", got.Status)
	}
	if got := get(t, s, plain); got.Status != run.Error || !got.Expires.Equal(c.now().Add(24*time.Hour)) {
		t.Fatalf("swept run: %s, expires %v", got.Status, got.Expires)
	}
	c.add(24*time.Hour + time.Second)
	for _, r := range []run.Run{plain, stopped} {
		if _, err := s.Get(ctx, "t1", r.ID); !errors.Is(err, run.ErrNotFound) {
			t.Fatalf("a swept run past its expiry: err = %v, want ErrNotFound", err)
		}
	}
}

func ids(runs []run.Run) []string {
	var out []string
	for _, r := range runs {
		out = append(out, r.ID)
	}
	return out
}

func listNewestFirst(t *testing.T, s run.Runs, c *clock) {
	var made []string
	for range 5 {
		made = append(made, created(t, s, c, "t1", "refunds").ID)
		c.add(time.Second)
	}
	created(t, s, c, "t1", "chargebacks")
	slices.Reverse(made)
	l, err := s.List(ctx, "t1", "refunds", 0)
	check(t, err)
	if !slices.Equal(ids(l), made) {
		t.Fatalf("list = %v, want %v", ids(l), made)
	}
	l, err = s.List(ctx, "t1", "refunds", 2)
	check(t, err)
	if !slices.Equal(ids(l), made[:2]) {
		t.Fatalf("limit 2: %v", ids(l))
	}
}

// Operators list every run across tenants, newest first, and the PAUSED ones
// apart: a run is in the paused list only while it is paused, and neither
// list keeps a run that was deleted, or ended and expired.
func operatorsListAcrossTenants(t *testing.T, s run.Runs, c *clock) {
	a := created(t, s, c, "t1", "refunds")
	c.add(time.Second)
	b := created(t, s, c, "t2", "refunds")
	c.add(time.Second)
	held := claimed(t, s, c)
	held, err := run.Save(ctx, s, held, c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Operation: "op_1", Expires: c.now().Add(time.Hour)}}
		return nil
	})
	check(t, err)
	all, err := s.ListAll(ctx, 0)
	check(t, err)
	if want := []string{held.ID, b.ID, a.ID}; !slices.Equal(ids(all), want) {
		t.Fatalf("all = %v, want %v", ids(all), want)
	}
	if all, _ := s.ListAll(ctx, 2); !slices.Equal(ids(all), []string{held.ID, b.ID}) {
		t.Fatalf("limit 2: %v", ids(all))
	}
	if all[1].Tenant != "t2" || all[0].Paused != nil {
		t.Fatalf("listed %+v: want each with its tenant, without its paused turn", all[:2])
	}
	paused, err := s.ListPaused(ctx, 0)
	check(t, err)
	if !slices.Equal(ids(paused), []string{held.ID}) || len(paused[0].Requirements) != 1 {
		t.Fatalf("paused = %+v", paused)
	}

	// Continued: no longer paused. Ended and expired, or deleted: gone.
	c.add(2 * time.Hour)
	held, err = run.Claim(ctx, s, "t1", held.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	if paused, _ := s.ListPaused(ctx, 0); len(paused) != 0 {
		t.Fatalf("a continued run is still paused: %v", ids(paused))
	}
	_, err = run.Save(ctx, s, held, c.now(), func(n *run.Run) error {
		n.Status, n.Expires = run.Completed, c.now().Add(time.Minute)
		return nil
	})
	check(t, err)
	check(t, s.Delete(ctx, "t2", b.ID))
	c.add(2 * time.Minute)
	if all, _ := s.ListAll(ctx, 0); !slices.Equal(ids(all), []string{a.ID}) {
		t.Fatalf("after an expiry and a delete: %v", ids(all))
	}

	// A run deleted while paused leaves the paused list.
	p, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error { n.Status = run.Paused; return nil })
	check(t, err)
	check(t, s.DeleteAgent(ctx, "t1", "refunds"))
	if paused, _ := s.ListPaused(ctx, 0); len(paused) != 0 {
		t.Fatalf("a deleted paused run %s is still listed: %v", p.ID, ids(paused))
	}
}

// A tenant lists its own PAUSED runs, across its agents, newest first: a run
// is listed only while it is paused, never another tenant's, and not once it
// is deleted.
func tenantsListTheirPaused(t *testing.T, s run.Runs, c *clock) {
	pause := func(r run.Run, tool string) run.Run {
		t.Helper()
		got, err := run.Claim(ctx, s, r.Tenant, r.ID, "i1", c.now().Add(15*time.Minute), c.now())
		check(t, err)
		got, err = run.Save(ctx, s, got, c.now(), func(n *run.Run) error {
			n.Status = run.Paused
			n.Requirements = []run.Requirement{{CallID: "c1", Tool: tool, Operation: "op_" + r.ID, Exception: "ex_" + r.ID, Expires: c.now().Add(time.Hour)}}
			return nil
		})
		check(t, err)
		return got
	}
	running := created(t, s, c, "t1", "refunds")
	c.add(time.Second)
	first := pause(created(t, s, c, "t1", "refunds"), "your_step")
	c.add(time.Second)
	other := pause(created(t, s, c, "t2", "refunds"), "your_step")
	c.add(time.Second)
	second := pause(created(t, s, c, "t1", "chargebacks"), "stripe_refund")
	mine, err := s.ListTenantPaused(ctx, "t1", run.Mark{}, 0)
	check(t, err)
	if want := []string{second.ID, first.ID}; !slices.Equal(ids(mine), want) {
		t.Fatalf("t1's paused = %v, want %v (not %s, running, nor t2's %s)", ids(mine), want, running.ID, other.ID)
	}
	if mine[1].Requirements[0].Tool != "your_step" || mine[0].Paused != nil {
		t.Fatalf("listed %+v: want each with its requirements, without its paused turn", mine)
	}
	if one, _ := s.ListTenantPaused(ctx, "t1", run.Mark{}, 1); !slices.Equal(ids(one), []string{second.ID}) {
		t.Fatalf("limit 1: %v", ids(one))
	}
	if theirs, _ := s.ListTenantPaused(ctx, "t2", run.Mark{}, 0); !slices.Equal(ids(theirs), []string{other.ID}) {
		t.Fatalf("t2's paused = %v", ids(theirs))
	}
	// Read on from a place: what's older than it, and its own run no more. The place stays when its run has gone on.
	if rest, _ := s.ListTenantPaused(ctx, "t1", run.MarkOf(mine[0]), 1); !slices.Equal(ids(rest), []string{first.ID}) {
		t.Fatalf("past %s: %v, want %s", second.ID, ids(rest), first.ID)
	}
	if rest, _ := s.ListTenantPaused(ctx, "t1", run.MarkOf(mine[1]), 0); len(rest) != 0 {
		t.Fatalf("past the oldest: %v", ids(rest))
	}
	if rest, _ := s.ListTenantPaused(ctx, "t1", run.MarkOf(other), 0); !slices.Equal(ids(rest), []string{first.ID}) {
		t.Fatalf("past a place where t1 has no run: %v, want %s", ids(rest), first.ID)
	}
	// Two runs of one moment, on each side of a page's end: neither is lost, nor given twice.
	pause(created(t, s, c, "t3", "refunds"), "your_step")
	pause(created(t, s, c, "t3", "refunds"), "your_step")
	pair, err := s.ListTenantPaused(ctx, "t3", run.Mark{}, 0)
	check(t, err)
	if len(pair) != 2 || !pair[0].Created.Equal(pair[1].Created) {
		t.Fatalf("t3's paused: %v, want two of one moment", ids(pair))
	}
	if rest, _ := s.ListTenantPaused(ctx, "t3", run.MarkOf(pair[0]), 1); !slices.Equal(ids(rest), []string{pair[1].ID}) {
		t.Fatalf("past one of two of one moment: %v, want %s", ids(rest), pair[1].ID)
	}
	if rest, _ := s.ListTenantPaused(ctx, "t3", run.MarkOf(pair[1]), 1); len(rest) != 0 {
		t.Fatalf("past the second of one moment: %v", ids(rest))
	}
	// Continued (its requirement past its expiry): no longer listed. Deleted
	// while paused: gone too.
	c.add(2 * time.Hour)
	_, err = run.Claim(ctx, s, "t1", first.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	check(t, s.DeleteAgent(ctx, "t1", "chargebacks"))
	if mine, _ := s.ListTenantPaused(ctx, "t1", run.Mark{}, 0); len(mine) != 0 {
		t.Fatalf("t1 still lists %v: a continued run and a deleted one", ids(mine))
	}
	if theirs, _ := s.ListTenantPaused(ctx, "t2", run.Mark{}, 0); len(theirs) != 1 {
		t.Fatalf("t2's paused run went with t1's: %v", ids(theirs))
	}
}

// sourced stores a new PENDING run of agent that source started.
func sourced(t *testing.T, s run.Runs, c *clock, tenant, agent string, trigger run.Trigger, source string) run.Run {
	t.Helper()
	r := run.New(tenant, agent, "s1", trigger, "daily report", c.now())
	r.Source = source
	check(t, s.Create(ctx, r))
	return r
}

// A source lists the runs it started, newest first, and only those: not
// another source's, not the same ID under another trigger, not another
// tenant's. Its list follows the runs as they end, expire and are removed.
func listBySource(t *testing.T, s run.Runs, c *clock) {
	var made []string
	for range 3 {
		made = append(made, sourced(t, s, c, "t1", "refunds", run.BySchedule, "sch1").ID)
		c.add(time.Second)
	}
	other := sourced(t, s, c, "t1", "chargebacks", run.BySchedule, "sch1") // another agent, the same schedule: listed
	sourced(t, s, c, "t1", "refunds", run.BySchedule, "sch2")
	sourced(t, s, c, "t1", "refunds", run.ByEvent, "sch1")
	sourced(t, s, c, "t2", "refunds", run.BySchedule, "sch1")
	created(t, s, c, "t1", "refunds")
	l, err := s.ListSource(ctx, "t1", run.BySchedule, "sch1", 0)
	check(t, err)
	if want := []string{other.ID, made[2], made[1], made[0]}; !slices.Equal(ids(l), want) {
		t.Fatalf("listed %v, want %v", ids(l), want)
	}
	for _, r := range l {
		if r.Tenant != "t1" || r.Trigger != run.BySchedule || r.Source != "sch1" {
			t.Fatalf("listed a run another source started: %+v", r)
		}
	}
	l, err = s.ListSource(ctx, "t1", run.BySchedule, "sch1", 2)
	check(t, err)
	if len(l) != 2 {
		t.Fatalf("limit 2: %v", ids(l))
	}
	if l, _ := s.ListSource(ctx, "t1", run.ByOwner, "", 0); len(l) != 0 {
		t.Fatalf("an empty source lists %v", ids(l))
	}

	// One ends and expires, one is deleted, and the agent goes: the list
	// keeps up with each.
	r, err := run.Claim(ctx, s, "t1", made[0], "i1", c.now().Add(time.Minute), c.now())
	check(t, err)
	_, err = run.Save(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Status, n.Expires = run.Completed, c.now().Add(time.Hour)
		return nil
	})
	check(t, err)
	if l, _ := s.ListSource(ctx, "t1", run.BySchedule, "sch1", 0); len(l) != 4 {
		t.Fatalf("an ended run left its source's list: %v", ids(l))
	}
	c.add(time.Hour + time.Second)
	check(t, s.Delete(ctx, "t1", made[1]))
	if l, _ := s.ListSource(ctx, "t1", run.BySchedule, "sch1", 0); !slices.Equal(ids(l), []string{other.ID, made[2]}) {
		t.Fatalf("after one expired and one was deleted: %v", ids(l))
	}
	check(t, s.DeleteAgent(ctx, "t1", "refunds"))
	if l, _ := s.ListSource(ctx, "t1", run.BySchedule, "sch1", 0); !slices.Equal(ids(l), []string{other.ID}) {
		t.Fatalf("after the agent was removed: %v", ids(l))
	}
	if l, _ := s.ListSource(ctx, "t2", run.BySchedule, "sch1", 0); len(l) != 1 {
		t.Fatalf("t2's run went with t1's agent: %v", ids(l))
	}
}

// What a run is (its tenant, ID, agent, session, trigger, source, creation
// time) never changes: Change refuses it, and so does the store, so a run
// never leaves a list it's in or lands in one it isn't.
func whatARunIsNeverChanges(t *testing.T, s run.Runs, c *clock) {
	r := sourced(t, s, c, "t1", "refunds", run.BySchedule, "sch1")
	edits := map[string]func(*run.Run){
		"agent":   func(n *run.Run) { n.Agent = "chargebacks" },
		"session": func(n *run.Run) { n.Session = "s2" },
		"trigger": func(n *run.Run) { n.Trigger = run.ByEvent },
		"source":  func(n *run.Run) { n.Source = "sch2" },
		"created": func(n *run.Run) { n.Created = n.Created.Add(time.Second) },
	}
	for name, edit := range edits {
		if _, err := run.Change(ctx, s, r, c.now(), func(n *run.Run) error { edit(n); return nil }); !errors.Is(err, run.ErrFixed) {
			t.Fatalf("Change of the %s: err = %v, want ErrFixed", name, err)
		}
		next := r
		next.Version++
		edit(&next)
		if err := s.Put(ctx, r, next); !errors.Is(err, run.ErrFixed) {
			t.Fatalf("Put of the %s: err = %v, want ErrFixed", name, err)
		}
	}
	// A prev that wasn't read from the store, changed alike in prev and
	// next, is refused against the stored run.
	for name, edit := range edits {
		prev := r
		edit(&prev)
		next := prev
		next.Version++
		if err := s.Put(ctx, prev, next); !errors.Is(err, run.ErrFixed) {
			t.Fatalf("Put of a forged %s: err = %v, want ErrFixed", name, err)
		}
	}
	if got := get(t, s, r); !reflect.DeepEqual(got, r) {
		t.Fatalf("the run changed: %+v", got)
	}
	if l, _ := s.ListSource(ctx, "t1", run.BySchedule, "sch1", 0); !slices.Equal(ids(l), []string{r.ID}) {
		t.Fatalf("its source lists %v", ids(l))
	}
	if l, _ := s.ListSource(ctx, "t1", run.BySchedule, "sch2", 0); len(l) != 0 {
		t.Fatalf("another source lists %v", ids(l))
	}
}

// A run that has ended goes once its Expires has passed; one that hasn't
// ended never expires.
func endedRunsExpire(t *testing.T, s run.Runs, c *clock) {
	done := claimed(t, s, c)
	done, err := run.Save(ctx, s, done, c.now(), func(n *run.Run) error {
		n.Status, n.Expires = run.Completed, c.now().Add(24*time.Hour)
		return nil
	})
	check(t, err)
	paused := claimed(t, s, c)
	_, err = run.Save(ctx, s, paused, c.now(), func(n *run.Run) error {
		n.Status, n.Expires = run.Paused, c.now().Add(time.Hour) // ignored: it hasn't ended
		return nil
	})
	check(t, err)
	c.add(24*time.Hour + time.Second)
	if _, err := s.Get(ctx, "t1", done.ID); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("an expired run: err = %v, want ErrNotFound", err)
	}
	if l, _ := s.List(ctx, "t1", "refunds", 0); !slices.Equal(ids(l), []string{paused.ID}) {
		t.Fatalf("list = %v, want only the paused run", ids(l))
	}
	if got := get(t, s, paused); got.Status != run.Paused {
		t.Fatalf("paused: %+v", got)
	}
}

func tenantsAreApart(t *testing.T, s run.Runs, c *clock) {
	r := created(t, s, c, "t1", "refunds")
	if _, err := s.Get(ctx, "t2", r.ID); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("t2 read t1's run: err = %v", err)
	}
	if _, err := run.Claim(ctx, s, "t2", r.ID, "i", c.now().Add(time.Minute), c.now()); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("t2 claimed t1's run: err = %v", err)
	}
	other := r
	other.Tenant = "t2"
	next := other
	next.Version++
	if err := s.Put(ctx, other, next); !errors.Is(err, run.ErrConflict) && !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("t2 wrote t1's run: err = %v", err)
	}
	if l, _ := s.List(ctx, "t2", "refunds", 0); len(l) != 0 {
		t.Fatalf("t2 lists t1's runs")
	}
	if err := s.Delete(ctx, "t2", r.ID); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("t2 deleted t1's run: err = %v", err)
	}
	check(t, s.DeleteAgent(ctx, "t2", "refunds"))
	if got := get(t, s, r); !reflect.DeepEqual(got, r) {
		t.Fatalf("t1's run changed: %+v", got)
	}
}

func deleteAgentLeavesNothing(t *testing.T, s run.Runs, c *clock) {
	gone := claimed(t, s, c)
	pending := created(t, s, c, "t1", "refunds")
	kept := created(t, s, c, "t1", "chargebacks")
	big := &run.Turn{Results: []model.Block{{Kind: model.ToolResult, Result: strings.Repeat("x", 500<<10)}}}
	_, err := run.Save(ctx, s, gone, c.now(), func(n *run.Run) error { n.Status, n.Paused = run.Paused, big; return nil })
	check(t, err)
	check(t, s.DeleteAgent(ctx, "t1", "refunds"))
	for _, r := range []run.Run{gone, pending} {
		if _, err := s.Get(ctx, "t1", r.ID); !errors.Is(err, run.ErrNotFound) {
			t.Fatalf("a removed agent's run: err = %v", err)
		}
	}
	if l, _ := s.List(ctx, "t1", "refunds", 0); len(l) != 0 {
		t.Fatalf("a removed agent still lists %d runs", len(l))
	}
	c.add(time.Hour)
	if due, _ := s.Due(ctx, c.now(), 10); len(due) != 1 || due[0].ID != kept.ID {
		t.Fatalf("due after removal: %v, want only the other agent's run", ids(due))
	}
	check(t, s.Delete(ctx, "t1", kept.ID))
	if _, err := s.Get(ctx, "t1", kept.ID); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("a deleted run: err = %v", err)
	}
	if due, _ := s.Due(ctx, c.now(), 10); len(due) != 0 {
		t.Fatalf("a deleted run is still due")
	}
}

// heldOn is a run claimed and paused on one call, which KIFF holds as
// exception.
func heldOn(t *testing.T, s run.Runs, c *clock, exception string) run.Run {
	t.Helper()
	r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Operation: "op-1", Exception: exception,
			Expires: c.now().Add(10 * time.Minute)}}
		return nil
	})
	check(t, err)
	return r
}

// A run is found by the hold KIFF names, in its tenant only. A hold no run
// has paused on is ErrNotFound.
func aRunIsFoundByItsHold(t *testing.T, s run.Runs, c *clock) {
	r := heldOn(t, s, c, "exc_1")
	got, err := s.ByHold(ctx, "t1", "exc_1")
	check(t, err)
	if got.ID != r.ID || got.Status != run.Paused {
		t.Fatalf("found %+v", got)
	}
	for _, k := range [][2]string{{"t2", "exc_1"}, {"t1", "exc_2"}} {
		if _, err := s.ByHold(ctx, k[0], k[1]); !errors.Is(err, run.ErrNotFound) {
			t.Fatalf("%v: err = %v, want ErrNotFound", k, err)
		}
	}
	check(t, s.Delete(ctx, "t1", r.ID))
	if _, err := s.ByHold(ctx, "t1", "exc_1"); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("a deleted run's hold: err = %v", err)
	}
}

// KIFF's answer is recorded on the requirement once: a repeat changes
// nothing. An answer for a hold no run has paused on yet is ErrNotFound, so
// the alert comes again.
func anAnswerIsRecordedOnce(t *testing.T, s run.Runs, c *clock) {
	if _, err := run.Answer(ctx, s, "t1", "exc_1", "approved", c.now()); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("an answer before the pause: err = %v, want ErrNotFound", err)
	}
	r := heldOn(t, s, c, "exc_1")
	answered, err := run.Answer(ctx, s, "t1", "exc_1", "approved", c.now())
	check(t, err)
	q := answered.Requirements[0]
	if !q.Answered.Equal(c.now()) || q.Answer != "approved" || answered.Version != r.Version+1 || !q.Resolved(c.now()) {
		t.Fatalf("answered %+v", answered)
	}
	c.add(time.Minute)
	again, err := run.Answer(ctx, s, "t1", "exc_1", "refused", c.now())
	check(t, err)
	if !reflect.DeepEqual(again, answered) || !reflect.DeepEqual(get(t, s, r), answered) {
		t.Fatalf("a repeat changed the run: %+v", again)
	}
	if _, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Minute), c.now()); err != nil {
		t.Fatalf("claiming it once answered: %v", err)
	}
}

// Two equal calls of a turn are one question of KIFF's: its answer, whichever
// it is and whoever brings it, ends the wait of both, and of no other call.
func oneAnswerEndsEachWaitOnItsQuestion(t *testing.T, s run.Runs, c *clock) {
	paused := func(question, other string) run.Run {
		r, err := run.Save(ctx, s, claimed(t, s, c), c.now(), func(n *run.Run) error {
			n.Status = run.Paused
			for i, ex := range []string{question, other, question} {
				id := fmt.Sprint(i + 1)
				n.Requirements = append(n.Requirements, run.Requirement{CallID: "c" + id, Tool: "stripe_refund", Operation: "op-" + id,
					Exception: ex, Expires: c.now().Add(24 * time.Hour)})
			}
			return nil
		})
		check(t, err)
		return r
	}
	answers := func(r run.Run) (out []string) {
		for _, q := range get(t, s, r).Requirements {
			out = append(out, q.Answer)
		}
		return out
	}
	for i, answer := range []string{"approved", "refused", "expired", "invalidated"} {
		question, other := fmt.Sprint("exc_q", i), fmt.Sprint("exc_o", i)
		r := paused(question, other)
		if _, err := run.Answer(ctx, s, "t1", question, answer, c.now()); err != nil {
			t.Fatal(err)
		}
		if got := answers(r); !reflect.DeepEqual(got, []string{answer, "", answer}) {
			t.Fatalf("%s: recorded %q", answer, got)
		}
		_, err := run.AnswerOn(ctx, s, "t1", r.ID, other, "approved", c.now())
		check(t, err)
		if got := answers(r); !reflect.DeepEqual(got, []string{answer, "approved", answer}) {
			t.Fatalf("%s: with the other answered, recorded %q", answer, got)
		}
		if _, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Minute), c.now()); err != nil {
			t.Fatalf("%s: claiming it once both questions are answered: %v", answer, err)
		}
	}

	r := paused("exc_hand", "exc_else")
	_, err := run.AnswerOn(ctx, s, "t1", r.ID, "exc_hand", "approved", c.now())
	check(t, err)
	if got := answers(r); !reflect.DeepEqual(got, []string{"approved", "", "approved"}) {
		t.Fatalf("an answer that names its run: recorded %q", got)
	}

	// A run whose first call alone had its answer goes on once KIFF is asked
	// again, and what was recorded stays as it was.
	r = paused("exc_left", "exc_else2")
	first := c.now()
	_, err = run.Change(ctx, s, r, first, func(n *run.Run) error {
		n.Requirements[0].Answered, n.Requirements[0].Answer = first.UTC(), "approved"
		return nil
	})
	check(t, err)
	c.add(time.Minute)
	_, err = run.Answer(ctx, s, "t1", "exc_left", "approved", c.now())
	check(t, err)
	got := get(t, s, r).Requirements
	if !got[0].Answered.Equal(first) || !got[2].Answered.Equal(c.now()) || got[2].Answer != "approved" || !got[1].Answered.IsZero() {
		t.Fatalf("a call left behind: %+v", got)
	}
}

// A run that ended before KIFF's answer came is still found by its hold, and
// the answer changes nothing; the hold goes when the run does.
func anAnswerOutlivesTheRunsEnd(t *testing.T, s run.Runs, c *clock) {
	r := heldOn(t, s, c, "exc_1")
	r, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(time.Hour), c.now().Add(11*time.Minute))
	check(t, err)
	c.add(11 * time.Minute) // the hold expired: resolved
	ended, err := run.Save(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Status, n.Requirements, n.Expires = run.Completed, nil, c.now().Add(time.Hour)
		return nil
	})
	check(t, err)
	got, err := run.Answer(ctx, s, "t1", "exc_1", "expired", c.now())
	check(t, err)
	if !reflect.DeepEqual(got, ended) {
		t.Fatalf("an answer for an ended run changed it: %+v", got)
	}
	c.add(time.Hour + time.Second)
	if _, err := s.ByHold(ctx, "t1", "exc_1"); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("an expired run's hold: err = %v", err)
	}

	// The sweep ends a run with its requirements still on it: an answer
	// then changes nothing either, and is no error (KIFF would deliver it
	// again for nothing).
	held := heldOn(t, s, c, "exc_2")
	held, err = run.Claim(ctx, s, "t1", held.ID, "i3", c.now(), c.now().Add(11*time.Minute))
	check(t, err)
	c.add(11*time.Minute + run.LeaseGrace + time.Second)
	if _, err := (run.Sweeper{Runs: s}).Sweep(ctx, c.now(), 10); err != nil {
		t.Fatal(err)
	}
	swept := get(t, s, held)
	if swept.Status != run.Error || len(swept.Requirements) != 1 {
		t.Fatalf("swept %+v", swept)
	}
	got, err = run.Answer(ctx, s, "t1", "exc_2", "approved", c.now())
	if err != nil || !reflect.DeepEqual(got, swept) {
		t.Fatalf("an answer for a swept run: %+v, %v", got, err)
	}
}

// A run that pauses on one hold, goes on, and pauses on another is found by
// both, and keeps both in Holds after it ends. An answer that comes while it
// is running (its first hold resolved by expiry, then claimed) changes
// nothing: only a cancel changes a running run under its claimant.
func aRunPausedTwiceKeepsBothHolds(t *testing.T, s run.Runs, c *clock) {
	r := heldOn(t, s, c, "exc_1")
	c.add(11 * time.Minute) // the first hold expired: resolved
	r, err := run.Claim(ctx, s, "t1", r.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	got, err := run.Answer(ctx, s, "t1", "exc_1", "expired", c.now())
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Fatalf("an answer on a running run: %+v, %v", got, err)
	}
	r, err = run.Save(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c2", Tool: "stripe_refund", Operation: "op-2", Exception: "exc_2",
			Expires: c.now().Add(10 * time.Minute)}}
		return nil
	})
	check(t, err)
	for _, ex := range []string{"exc_1", "exc_2"} {
		if found, err := s.ByHold(ctx, "t1", ex); err != nil || found.ID != r.ID {
			t.Fatalf("%s: found %+v, %v", ex, found, err)
		}
	}
	c.add(11 * time.Minute)
	r, err = run.Claim(ctx, s, "t1", r.ID, "i3", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	r, err = run.Save(ctx, s, r, c.now(), func(n *run.Run) error {
		n.Status, n.Requirements, n.Expires = run.Completed, nil, c.now().Add(time.Hour)
		return nil
	})
	check(t, err)
	if !slices.Equal(r.Holds, []string{"exc_1", "exc_2"}) {
		t.Fatalf("holds %v, want both", r.Holds)
	}
	if found, err := s.ByHold(ctx, "t1", "exc_1"); err != nil || found.ID != r.ID {
		t.Fatalf("the first hold after the end: %+v, %v", found, err)
	}
}

// activeRunsAreCounted: a tenant's PENDING and RUNNING runs are counted, in
// that tenant only, from every way a run comes and goes: started, claimed,
// paused, continued, ended, swept, deleted.
func activeRunsAreCounted(t *testing.T, s run.Runs, c *clock) {
	count := func(tenant string, want int, when string) {
		t.Helper()
		if n, err := s.CountActive(ctx, tenant); err != nil || n != want {
			t.Fatalf("%s: %s has %d active (%v), want %d", when, tenant, n, err, want)
		}
	}
	count("t1", 0, "an empty store")
	created(t, s, c, "t1", "refunds")
	running := claimed(t, s, c)
	created(t, s, c, "t2", "refunds")
	count("t1", 2, "one PENDING, one RUNNING")
	count("t2", 1, "another tenant's")
	count("t3", 0, "a tenant with no runs")

	paused, err := run.Save(ctx, s, running, c.now(), func(n *run.Run) error {
		n.Status = run.Paused
		n.Requirements = []run.Requirement{{CallID: "c1", Tool: "stripe_refund", Operation: "op_1", Expires: c.now()}}
		return nil
	})
	check(t, err)
	count("t1", 1, "a run paused")
	c.add(time.Second)
	again, err := run.Claim(ctx, s, "t1", paused.ID, "i2", c.now().Add(15*time.Minute), c.now())
	check(t, err)
	count("t1", 2, "the paused run continued")
	_, err = run.Save(ctx, s, again, c.now(), set(run.Completed))
	check(t, err)
	count("t1", 1, "a run completed")

	claimed(t, s, c)
	count("t1", 2, "another claimed")
	c.add(16*time.Minute + run.LeaseGrace + run.PendingTimeout)
	_, err = run.Sweeper{Runs: s}.Sweep(ctx, c.now(), 10)
	check(t, err)
	count("t1", 0, "the sweep ended the crashed run and the unclaimed one")
	count("t2", 0, "the sweep ended t2's unclaimed run")

	fresh := created(t, s, c, "t1", "refunds")
	count("t1", 1, "a new run")
	check(t, s.Delete(ctx, "t1", fresh.ID))
	count("t1", 0, "the run deleted")
	created(t, s, c, "t1", "refunds")
	claimed(t, s, c)
	count("t1", 2, "two more")
	check(t, s.DeleteAgent(ctx, "t1", "refunds"))
	count("t1", 0, "the agent removed")
}
