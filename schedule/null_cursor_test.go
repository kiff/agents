package schedule_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/schedule/scheduletest"
)

// subscriptions is a list whose cursor is the time each was cancelled, null on those nobody cancelled, as such apps answer.
func subscriptions(t *testing.T, yesAt int) *lists {
	t.Helper()
	l := &lists{fixture: newFixture(), reads: map[string]string{}, fails: map[string]error{}, made: map[string]int{}}
	l.now = listsAt(yesAt)
	s := scheduletest.Schedule("t1", "inbox")
	s.Cron = "*/15 * * * *"
	s.Checks = []schedule.Check{{Tool: "billing__list_subscriptions", Items: "data", Cursor: "canceled_at"}}
	if err := l.sv.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	l.sv.Probe = func(_ context.Context, _, _ string, c schedule.Check) (string, error) { return l.reads[c.Tool], nil }
	return l
}

// sub is a subscription cancelled at minute m of listsAt's hour (before it where m is below -1), or nobody's cancel where
// m is -1.
func sub(id string, m int) string {
	at := "null"
	if m != -1 {
		at = strconv.FormatInt(listsAt(m).Unix(), 10)
	}
	return `{"id":"` + id + `","canceled_at":` + at + `}`
}

func (l *lists) read(subs ...string) {
	l.reads["billing__list_subscriptions"] = `{"data":[` + strings.Join(subs, ",") + `]}`
}

// A cursor that stands null on some items is a good read of nothing yet: the cursor is the latest that isn't, and the next
// cancel is handed.
func TestAListWhoseCursorIsNullOnSomeItemsStillHandsWhatsNew(t *testing.T) {
	l := subscriptions(t, 0)
	l.read(sub("sub_old", -1), sub("sub_gone", -60))
	l.fire(t, 0)
	if got := l.stored(t).Checks[0].Last; got == "null" {
		t.Fatalf("the first check kept %q for its cursor", got)
	}
	l.read(sub("sub_old", -1), sub("sub_gone", -60), sub("sub_new", 20))
	if err := l.fire(t, 30); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_new"`) || strings.Contains(l.started[0].Input, `"sub_old"`) {
		t.Fatalf("the next cancel isn't handed alone: %v, %+v", err, l.started)
	}
}

// A shop where nobody has cancelled yet reads as quiet, and its first cancel after the yes is handed.
func TestAListWhereEveryCursorIsNullIsQuietUntilOneComes(t *testing.T) {
	l := subscriptions(t, 0)
	l.read(sub("sub_a", -1), sub("sub_b", -1))
	if err := l.fire(t, 0); err != nil || len(l.started) != 0 {
		t.Fatalf("a list of nobody's cancels isn't quiet: %v, %+v", err, l.started)
	}
	if got := l.stored(t).Checks[0]; got.Unread != 0 || got.Last == "null" {
		t.Fatalf("a list of nobody's cancels is counted as a fault, or kept null: %+v", got)
	}
	l.read(sub("sub_a", 20), sub("sub_b", -1))
	if err := l.fire(t, 30); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_a"`) {
		t.Fatalf("the first cancel isn't handed: %v, %+v", err, l.started)
	}
}

// A cancel between the yes and the first check is handed at that check, whatever stands null beside it.
func TestACancelSinceTheYesIsHandedBesideNulls(t *testing.T) {
	l := subscriptions(t, 0)
	l.read(sub("sub_a", -1), sub("sub_b", 10))
	if err := l.fire(t, 15); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_b"`) || strings.Contains(l.started[0].Input, `"sub_a"`) {
		t.Fatalf("the cancel since the yes isn't handed alone: %v, %+v", err, l.started)
	}
}

// A list whose cursor was kept as "null" takes its cursor anew and hands nothing old, then hands what comes.
func TestAListStuckOnANullCursorTakesItsCursorAnew(t *testing.T) {
	l := subscriptions(t, 0)
	s := l.stored(t)
	s.Checks[0].Last = "null"
	if err := l.store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	l.read(sub("sub_a", -1), sub("sub_old", -120), sub("sub_older", -240))
	if err := l.fire(t, 0); err != nil || len(l.started) != 0 {
		t.Fatalf("a stuck list handed what's old: %v, %+v", err, l.started)
	}
	if got := l.stored(t).Checks[0].Last; got == "null" {
		t.Fatalf("the list is still stuck")
	}
	l.read(sub("sub_a", -1), sub("sub_old", -120), sub("sub_new", 20))
	if err := l.fire(t, 30); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_new"`) || strings.Contains(l.started[0].Input, `"sub_old"`) {
		t.Fatalf("what came after isn't handed alone: %v, %+v", err, l.started)
	}
}

// A list with no time of its yes (stored before it was kept) takes its first cursor from what's there: never a null one.
func TestAListWithNoYesTimeTakesNoNullForItsCursor(t *testing.T) {
	l := subscriptions(t, 0)
	s := l.stored(t)
	s.Checks[0].Since = time.Time{}
	if err := l.store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	l.read(sub("sub_old", -1), sub("sub_gone", -60))
	l.fire(t, 0)
	if got := l.stored(t).Checks[0].Last; got == "null" || got == "" {
		t.Fatalf("the first check kept %q for its cursor", got)
	}
	l.read(sub("sub_old", -1), sub("sub_gone", -60), sub("sub_new", 20))
	if err := l.fire(t, 30); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_new"`) {
		t.Fatalf("the next cancel isn't handed: %v, %+v", err, l.started)
	}
}

// A stuck list that reads nothing but nulls stays as it was: no later firing hands what's old, under its yes or its queue.
func TestAStuckListThatReadsOnlyNullsHandsNothingOldLater(t *testing.T) {
	for _, first := range []string{"", schedule.FirstAll} {
		l := subscriptions(t, 0)
		s := l.stored(t)
		s.Checks[0].Last, s.Checks[0].First = "null", first
		if err := l.store.Put(ctx, s); err != nil {
			t.Fatal(err)
		}
		l.read(sub("sub_a", -1))
		l.fire(t, 0)
		l.read(sub("sub_a", -1), sub("sub_old", -120), sub("sub_older", -240))
		l.fire(t, 15)
		if len(l.started) != 0 {
			t.Fatalf("first %q: a stuck list handed what's old: %+v", first, l.started)
		}
		l.read(sub("sub_a", -1), sub("sub_old", -120), sub("sub_new", 40))
		if err := l.fire(t, 45); err != nil || len(l.started) != 1 || !strings.Contains(l.started[0].Input, `"sub_new"`) || strings.Contains(l.started[0].Input, `"sub_old"`) {
			t.Fatalf("first %q: what came after isn't handed alone: %v, %+v", first, err, l.started)
		}
	}
}

// An app that writes an unset cursor as the text null is read as one that writes null.
func TestACursorWrittenAsTheTextNullIsNull(t *testing.T) {
	l := subscriptions(t, 0)
	s := l.stored(t)
	s.Checks[0].Since = time.Time{}
	if err := l.store.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	l.reads["billing__list_subscriptions"] = `{"data":[{"id":"sub_a","canceled_at":"null"},` + sub("sub_gone", -60) + `]}`
	l.fire(t, 0)
	if got := l.stored(t).Checks[0].Last; got == "null" || got == "" {
		t.Fatalf("the first check kept %q for its cursor", got)
	}
}
