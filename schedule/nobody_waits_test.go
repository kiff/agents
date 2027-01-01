package schedule_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/schedule"
)

// unwaited is a holding whose schedule checks a mailbox each quarter of an
// hour, and whose read answers read, or fails with no.
type unwaited struct {
	*holding
	read string
	no   error
	made int
}

func newUnwaited(t *testing.T, cron string) *unwaited {
	t.Helper()
	u := &unwaited{read: `[{"id":"m1","n":1}]`}
	u.holding = newHolding(t, func(s *schedule.Schedule) {
		s.Cron = cron
		s.Checks = []schedule.Check{{Tool: "gmail__list", Cursor: "n", Last: "0"}}
	})
	u.stop = false
	u.sv.Probe = func(context.Context, string, string, schedule.Check) (string, error) {
		u.made++
		return u.read, u.no
	}
	return u
}

func (u *unwaited) fire(t *testing.T, late time.Duration) {
	t.Helper()
	u.now = heldDue.Add(late)
	if err := u.sv.Fire(ctx, "t1", "morning", u.now); err != nil {
		t.Fatalf("at %v: %v", late, err)
	}
}

func (u *unwaited) stored(t *testing.T) schedule.Schedule {
	t.Helper()
	s, err := u.store.Get(ctx, "t1", "morning")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func asksFirst() error {
	return &schedule.CheckError{Reason: schedule.ReasonAsksFirst, Err: errors.New("KIFF asks the taf's person first")}
}

// A check's read that KIFF doesn't make, since nobody waits for it: the run
// begins at its hour without it, told that nothing was looked at, and it's no
// failure. A repeated delivery begins that run again and asks for no read.
func TestARunBeginsWithoutTheReadThatNobodyWaitsFor(t *testing.T) {
	u := newUnwaited(t, "0 9 * * *")
	u.no = asksFirst()
	var log bytes.Buffer
	u.sv.Log = slog.New(slog.NewJSONHandler(&log, nil))
	u.fire(t, 0)
	u.want(t, heldDue, schedule.FiredRun, "", 0)
	if out := log.String(); !strings.Contains(out, `"msg":"check_not_made"`) || !strings.Contains(out, `"reason":"asks_first"`) || strings.Contains(out, `"t1"`) {
		t.Fatalf("log %s", out)
	}
	if len(u.started) != 1 || !strings.Contains(u.started[0].Input, "Nothing was looked at before this run") {
		t.Fatalf("started %+v, want one run that's told to look", u.started)
	}
	if s := u.stored(t); s.Failing != nil || s.Checks[0].Last != "0" || !s.Checks[0].Unlooked.Equal(heldDue) {
		t.Fatalf("failing %+v, check %+v", s.Failing, s.Checks[0])
	}
	if err := u.sv.Fire(ctx, "t1", "morning", heldDue); err != nil || u.made != 1 {
		t.Fatalf("the same firing again: %v, %d reads", err, u.made)
	}
	if n := len(u.started); n != 2 || u.started[1].Key() != u.started[0].Key() || u.started[1].Input != u.started[0].Input {
		t.Fatalf("started %+v, want the one run begun again", u.started)
	}
}

// Without its read, a check each quarter of an hour begins one run an hour,
// the hour's first. The others are said, start nothing and are no failure.
func TestWithoutItsReadACheckBeginsOneRunAnHour(t *testing.T) {
	u := newUnwaited(t, "*/15 * * * *")
	u.no = asksFirst()
	for i := range 8 {
		u.fire(t, time.Duration(i)*15*time.Minute)
	}
	if len(u.started) != 2 || !u.started[1].Due.Equal(heldDue.Add(time.Hour)) {
		t.Fatalf("started %+v, want the first of each hour", u.started)
	}
	u.want(t, heldDue.Add(15*time.Minute), schedule.FiredHourly, "", 0)
	if s := u.stored(t); s.Failing != nil || !s.Enabled {
		t.Fatalf("failing %+v, enabled %v", s.Failing, s.Enabled)
	}
}

// The hour is the one on the person's own clock: in India it begins at half
// past, by UTC.
func TestTheHourIsTheOneOnItsPersonsClock(t *testing.T) {
	u := newUnwaited(t, "*/15 * * * *")
	s := u.stored(t)
	s.TimeZone = "Asia/Kolkata"
	if err := u.store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	u.no = asksFirst()
	for i := range 8 {
		u.fire(t, time.Duration(i)*15*time.Minute)
	}
	if len(u.started) != 2 || !u.started[0].Due.Equal(heldDue.Add(30*time.Minute)) || !u.started[1].Due.Equal(heldDue.Add(90*time.Minute)) {
		t.Fatalf("started %+v, want 14:00 and 15:00 in India", u.started)
	}
}

// A run asked by hand takes nothing from the timetable, and the hour holds
// nobody who asks by hand.
func TestARunByHandTakesNoPlaceInTheTimetable(t *testing.T) {
	u := newUnwaited(t, "15 9 * * *")
	u.no = asksFirst()
	byHand := func(late time.Duration) {
		t.Helper()
		u.now = heldDue.Add(late)
		outcome, err := u.sv.TriggerNow(ctx, "t1", "morning", "", u.sv.Start)
		if err != nil || outcome != schedule.FiredRun {
			t.Fatalf("by hand: %s, %v", outcome, err)
		}
		if s := u.stored(t); s.Checks[0].Handed != nil {
			t.Fatalf("handed %+v, though nothing was", s.Checks[0].Handed)
		}
	}
	byHand(5 * time.Minute)
	byHand(7 * time.Minute)
	u.fire(t, 15*time.Minute)
	u.want(t, heldDue.Add(15*time.Minute), schedule.FiredRun, "", 0)
	byHand(20 * time.Minute)
	if len(u.started) != 4 {
		t.Fatalf("started %+v, want the three by hand and the timetable's", u.started)
	}
}

// Where the count its person set is used up, the run couldn't look either:
// none begins, and it's no failure.
func TestNoRunBeginsWhereTheCountIsSpent(t *testing.T) {
	u := newUnwaited(t, "0 9 * * *")
	u.no = &schedule.CheckError{Reason: schedule.ReasonCountSpent, Err: errors.New("used up")}
	u.fire(t, 0)
	u.want(t, heldDue, schedule.FiredCountSpent, "", 0)
	if s := u.stored(t); len(u.started) != 0 || s.Failing != nil || s.Checks[0].Last != "0" {
		t.Fatalf("started %+v, failing %+v, check %+v", u.started, s.Failing, s.Checks[0])
	}
}

// Once the read is made again its items are handed from the old cursor, and
// the run is told that some may be done: neither lost nor done twice. After
// that, nothing more is said of it.
func TestTheReadMadeAgainSaysWhatMayBeDone(t *testing.T) {
	u := newUnwaited(t, "0 * * * *")
	u.no = asksFirst()
	u.fire(t, 0)
	u.no = nil
	u.fire(t, time.Hour)
	const may = "may have worked on some of the items below"
	if len(u.started) != 2 || !strings.Contains(u.started[1].Input, may) || !strings.Contains(u.started[1].Input, `"m1"`) {
		t.Fatalf("started %+v", u.started)
	}
	u.read = `[{"id":"m2","n":2}]`
	u.fire(t, 2*time.Hour)
	if len(u.started) != 3 || strings.Contains(u.started[2].Input, may) || !strings.Contains(u.started[2].Input, `"m2"`) {
		t.Fatalf("started %+v", u.started)
	}
}

// A run begun without its read that then didn't finish is a plain schedule's:
// nothing was handed to it, so nothing goes again and nothing is dropped.
func TestARunWithoutItsReadIsAPlainOne(t *testing.T) {
	for _, end := range []error{schedule.ErrUnfinished, schedule.ErrNotAgain} {
		u := newUnwaited(t, "0 9 * * *")
		u.no = asksFirst()
		u.sv.Start = func(context.Context, schedule.Firing) error { return end }
		u.fire(t, 0)
		u.want(t, heldDue, schedule.FiredRun, "", 0)
	}
}
