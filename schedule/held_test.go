package schedule_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/schedule/scheduletest"
	"github.com/kiff/agents/store/memory"
)

var (
	errKIFF = errors.New("KIFF didn't say whether a run may start")
	heldDue = time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC) // 9 in Paris, a Tuesday
)

// holding is a fixture whose schedule "morning" is stored, with a store of
// held firings, and a Start that gets no answer while stop is set.
type holding struct {
	*fixture
	helds *memory.Helds
	stop  bool
}

func newHolding(t *testing.T, change func(*schedule.Schedule)) *holding {
	t.Helper()
	h := &holding{fixture: newFixture(), helds: memory.NewHelds(), stop: true}
	h.sv.Helds = h.helds
	h.sv.Start = func(_ context.Context, fi schedule.Firing) error {
		if h.stop {
			return errKIFF
		}
		h.started = append(h.started, fi)
		return nil
	}
	s := scheduletest.Schedule("t1", "morning")
	if change != nil {
		change(&s)
	}
	if err := h.store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	return h
}

// sweep is FireHeld at late past heldDue.
func (h *holding) sweep(t *testing.T, late time.Duration) {
	t.Helper()
	h.now = heldDue.Add(late)
	_, err := h.sv.FireHeld(ctx, 100)
	if h.stop && err != nil && !errors.Is(err, errKIFF) || !h.stop && err != nil {
		t.Fatalf("at %v: %v", late, err)
	}
}

// want is what the schedule's history says of the firing due at due, and how
// many are held.
func (h *holding) want(t *testing.T, due time.Time, outcome, reason string, held int) {
	t.Helper()
	all, err := h.history.Firings(ctx, "t1", "morning", 100)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(f schedule.Fired) bool { return f.Due.Equal(due) })
	if i < 0 || all[i].Outcome != outcome || all[i].Reason != reason {
		t.Fatalf("history %+v, want %s %q for %v", all, outcome, reason, due)
	}
	if got, _ := h.helds.List(ctx, 100); len(got) != held {
		t.Fatalf("held %+v, want %d", got, held)
	}
}

// KIFF gives no answer at the hour: the firing says that it couldn't begin,
// and runs once KIFF answers, once.
func TestAFiringThatCouldntBeginRunsOnceKIFFAnswers(t *testing.T) {
	h := newHolding(t, nil)
	h.now = heldDue
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); !errors.Is(err, errKIFF) {
		t.Fatalf("fire: %v, want it to say why", err)
	}
	h.want(t, heldDue, schedule.FiredNotBegun, "", 1)
	h.sweep(t, time.Minute)
	h.want(t, heldDue, schedule.FiredNotBegun, "", 1)
	h.stop = false
	h.sweep(t, 40*time.Minute)
	h.want(t, heldDue, schedule.FiredRun, "", 0)
	h.sweep(t, 41*time.Minute)
	if len(h.started) != 1 || !h.started[0].Due.Equal(heldDue) {
		t.Fatalf("started %+v, want the one firing", h.started)
	}
}

// Past what its rule for a late firing runs, it was missed, and says why; and
// it counts toward no pause, since it's no fault of the taf's.
func TestAFiringThatNeverBeganIsMissedAndSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		late       time.Duration
	}{
		{"within an hour", "", time.Hour + time.Minute},
		{"skip", schedule.MissedSkip, 6 * time.Minute},
	} {
		h := newHolding(t, func(s *schedule.Schedule) { s.Missed = tc.rule })
		h.now = heldDue
		if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err == nil {
			t.Fatal("no error")
		}
		h.stop = false
		h.sweep(t, tc.late)
		h.want(t, heldDue, schedule.FiredMissed, schedule.FiredNotBegun, 0)
		// Delivered again, it says the same.
		if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err != nil {
			t.Fatal(err)
		}
		h.want(t, heldDue, schedule.FiredMissed, schedule.FiredNotBegun, 0)
		if s, _ := h.store.Get(ctx, "t1", "morning"); s.Failing != nil || !s.Enabled || len(h.started) != 0 {
			t.Fatalf("%s: %+v, started %d: want it on, failing nothing, and nothing started", tc.name, s, len(h.started))
		}
	}
	// One that only came late has no such reason.
	h := newHolding(t, nil)
	h.now = heldDue.Add(2 * time.Hour)
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err != nil {
		t.Fatal(err)
	}
	h.want(t, heldDue, schedule.FiredMissed, "", 0)
}

// A job for one day isn't over by a firing that never began, and isn't run
// twice once it has.
func TestAJobForOneDayIsntOverBeforeItBegan(t *testing.T) {
	once := func(s *schedule.Schedule) { s.Kind, s.Cron, s.At = schedule.KindOnce, "", heldDue }
	h := newHolding(t, once)
	h.now = heldDue
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err == nil {
		t.Fatal("no error")
	}
	if s, _ := h.store.Get(ctx, "t1", "morning"); !s.Enabled {
		t.Fatal("off, and its job never began")
	}
	h.stop = false
	h.sweep(t, 10*time.Minute)
	h.want(t, heldDue, schedule.FiredRun, "", 0)
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err != nil {
		t.Fatal(err)
	}
	if s, _ := h.store.Get(ctx, "t1", "morning"); s.Enabled || len(h.started) != 1 {
		t.Fatalf("on %v, started %d: want it off after its one run", s.Enabled, len(h.started))
	}
}

// What its owner did meanwhile holds: a schedule gone, off or at another hour
// starts nothing, and nothing stays held.
func TestAHeldFiringFollowsItsScheduleAsItIsNow(t *testing.T) {
	for name, change := range map[string]func(*holding) error{
		"deleted": func(h *holding) error { return h.sv.Delete(ctx, "t1", "morning") },
		"off": func(h *holding) error {
			s := scheduletest.Schedule("t1", "morning")
			s.Enabled = false
			return h.sv.Put(ctx, s)
		},
		"another hour": func(h *holding) error {
			s := scheduletest.Schedule("t1", "morning")
			s.Cron = "0 10 * * 1-5"
			return h.sv.Put(ctx, s)
		},
	} {
		h := newHolding(t, nil)
		h.now = heldDue
		if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err == nil {
			t.Fatal("no error")
		}
		if err := change(h); err != nil {
			t.Fatal(err)
		}
		h.stop = false
		h.sweep(t, 2*time.Minute)
		if got, _ := h.helds.List(ctx, 100); len(got) != 0 || len(h.started) != 0 {
			t.Fatalf("%s: held %+v, started %d", name, got, len(h.started))
		}
	}
}

// A timetable of each quarter of an hour isn't made up for in four runs: the
// latest runs, and the others say that it took their place.
func TestOfOneSchedulesHeldFiringsTheLatestRuns(t *testing.T) {
	h := newHolding(t, func(s *schedule.Schedule) { s.Cron = "*/15 * * * *" })
	for i := range 3 {
		h.now = heldDue.Add(time.Duration(i) * 15 * time.Minute)
		if err := h.sv.Fire(ctx, "t1", "morning", h.now); err == nil {
			t.Fatal("no error")
		}
	}
	h.stop = false
	h.sweep(t, 31*time.Minute)
	h.want(t, heldDue, schedule.FiredReplaced, "", 0)
	h.want(t, heldDue.Add(15*time.Minute), schedule.FiredReplaced, "", 0)
	h.want(t, heldDue.Add(30*time.Minute), schedule.FiredRun, "", 0)
	if len(h.started) != 1 {
		t.Fatalf("started %d", len(h.started))
	}
}

// noHelds can't be written.
type noHelds struct{ schedule.Helds }

func (noHelds) Hold(context.Context, schedule.Held) error {
	return errors.New("the table didn't answer")
}

// Where a firing can't be held either, nothing says that it's tried again.
func TestAFiringThatCouldntBeHeldSaysBoth(t *testing.T) {
	h := newHolding(t, nil)
	h.sv.Helds, h.now = noHelds{}, heldDue
	err := h.sv.Fire(ctx, "t1", "morning", heldDue)
	if !errors.Is(err, errKIFF) || !strings.Contains(err.Error(), "the table didn't answer") {
		t.Fatalf("fire: %v, want both", err)
	}
	if all, _ := h.history.Firings(ctx, "t1", "morning", 100); len(all) != 0 {
		t.Fatalf("history %+v says it's tried again", all)
	}
}

// An invocation that couldn't be asked for leaves the firing held.
func TestAHeldFiringNobodyTookStaysHeld(t *testing.T) {
	h := newHolding(t, nil)
	h.now = heldDue
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err == nil {
		t.Fatal("no error")
	}
	h.sv.Again = func(context.Context, string, string, time.Time) error { return errors.New("not queued") }
	if n, err := h.sv.FireHeld(ctx, 100); err == nil || n != 0 {
		t.Fatalf("handed on %d (%v)", n, err)
	}
	h.want(t, heldDue, schedule.FiredNotBegun, "", 1)
}

// A check whose read got no answer of ours is tried again, and counts toward
// no pause; one that was answered, and couldn't be used, is as it was.
func TestACheckNobodyAnsweredIsTriedAgain(t *testing.T) {
	h := newHolding(t, func(s *schedule.Schedule) {
		s.Checks = []schedule.Check{{Tool: "gmail__list", Items: "data", Cursor: "created", Last: "100"}}
	})
	h.stop = false
	read := errors.Join(errors.New("connection refused"), schedule.ErrUnanswered)
	h.sv.Probe = func(context.Context, string, string, schedule.Check) (string, error) {
		return `{"data":[{"id":"a","created":"200"}]}`, read
	}
	h.now = heldDue
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); !errors.Is(err, schedule.ErrUnanswered) {
		t.Fatalf("fire: %v", err)
	}
	h.want(t, heldDue, schedule.FiredNotBegun, "", 1)
	if s, _ := h.store.Get(ctx, "t1", "morning"); s.Failing != nil {
		t.Fatalf("counted toward a pause: %+v", s.Failing)
	}
	read = nil
	h.sweep(t, 3*time.Minute)
	h.want(t, heldDue, schedule.FiredRun, "", 0)

	read = &schedule.CheckError{Reason: schedule.ReasonNoTool, Err: errors.New("no such tool")}
	next := heldDue.Add(24 * time.Hour)
	h.now = next
	if err := h.sv.Fire(ctx, "t1", "morning", next); err == nil {
		t.Fatal("no error")
	}
	h.want(t, next, schedule.FiredCheckFailed, string(schedule.ReasonNoTool), 0)
	if s, _ := h.store.Get(ctx, "t1", "morning"); s.Failing == nil {
		t.Fatal("a check with no tool isn't counted")
	}
}

// A waiting firing whose check was answered and couldn't be used is over, and
// isn't tried again each minute; one nobody answered waits on.
func TestAWaitingFiringEndsWithItsCheck(t *testing.T) {
	for _, tc := range []struct {
		read error
		left int
	}{
		{&schedule.CheckError{Reason: schedule.ReasonNoTool, Err: errors.New("no such tool")}, 0},
		{schedule.ErrUnanswered, 1},
	} {
		h := newHolding(t, func(s *schedule.Schedule) {
			s.Busy = schedule.BusyLatest
			s.Checks = []schedule.Check{{Tool: "gmail__list", Items: "data", Cursor: "created", Last: "100"}}
		})
		waitings := memory.NewWaitings()
		h.sv.Waitings, h.busy, h.now = waitings, true, heldDue
		h.sv.Probe = func(context.Context, string, string, schedule.Check) (string, error) { return "", tc.read }
		if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err != nil {
			t.Fatal(err)
		}
		h.busy = false
		if err := h.sv.FreeAll(ctx, 100); !errors.Is(err, tc.read) {
			t.Fatalf("free: %v, want %v", err, tc.read)
		}
		if left, _ := waitings.List(ctx, 100); len(left) != tc.left {
			t.Fatalf("%v: %d wait, want %d", tc.read, len(left), tc.left)
		}
	}
}

// KIFF refuses the agent's key at the hour, or once it answers again: that's
// an answer. The firing is over with its reason, nothing is held, no run is
// named, and it counts toward the schedule's failing, so its owner hears.
func TestAFiringWhoseKeyKIFFRefusesIsOver(t *testing.T) {
	for name, silent := range map[string]bool{"at the hour": false, "after a silence": true} {
		t.Run(name, func(t *testing.T) {
			h := newHolding(t, nil)
			h.now = heldDue
			tries := 0
			h.sv.Start = func(context.Context, schedule.Firing) error {
				tries++
				if silent && tries == 1 {
					return errKIFF
				}
				return schedule.ErrRefused
			}
			if err := h.sv.Fire(ctx, "t1", "morning", heldDue); silent != errors.Is(err, errKIFF) {
				t.Fatalf("fire: %v", err)
			}
			for m := range 3 {
				h.now = heldDue.Add(time.Duration(m+1) * time.Minute)
				if _, err := h.sv.FireHeld(ctx, 100); err != nil {
					t.Fatal(err)
				}
			}
			h.want(t, heldDue, schedule.FiredUnworked, schedule.FiredKeyRefused, 0)
			if want := map[bool]int{false: 1, true: 2}[silent]; tries != want {
				t.Errorf("asked %d times, want %d", tries, want)
			}
			all, _ := h.history.Firings(ctx, "t1", "morning", 10)
			if all[0].Run != "" {
				t.Errorf("it names a run that was never made: %+v", all[0])
			}
			s, err := h.store.Get(ctx, "t1", "morning")
			if err != nil || s.Failing == nil || s.Failing.Firings != 1 {
				t.Errorf("failing %+v (%v), want this firing counted once", s.Failing, err)
			}
		})
	}
}

// A check whose run KIFF refuses keeps what it found: the cursor stays, so
// the next firing that runs hands the same items, and the refusal is over.
func TestACheckWhoseRunKIFFRefusesKeepsItsItems(t *testing.T) {
	h := newHolding(t, func(s *schedule.Schedule) {
		s.Checks = []schedule.Check{{Tool: "gmail__list", Items: "data", Cursor: "created", Last: "100"}}
	})
	h.now = heldDue
	h.sv.Probe = func(context.Context, string, string, schedule.Check) (string, error) {
		return `{"data":[{"id":"m1","created":110}]}`, nil
	}
	h.sv.Start = func(context.Context, schedule.Firing) error { return schedule.ErrRefused }
	if err := h.sv.Fire(ctx, "t1", "morning", heldDue); err != nil {
		t.Fatalf("a refused firing is over, and no error: %v", err)
	}
	h.want(t, heldDue, schedule.FiredUnworked, schedule.FiredKeyRefused, 0)
	s, err := h.store.Get(ctx, "t1", "morning")
	if err != nil || s.Checks[0].Last != "100" || s.Failing == nil || s.Failing.Firings != 1 {
		t.Fatalf("cursor %q, failing %+v (%v); want the items kept and the firing counted", s.Checks[0].Last, s.Failing, err)
	}
}
