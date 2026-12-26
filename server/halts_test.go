package server_test

import (
	"slices"
	"testing"
	"time"

	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
)

// A halt is stored, then cancels every active run of
// the agent as a cancel does: a pending one now, a running one at its next
// checkpoint, a paused one with its held calls withdrawn in KIFF. An ended
// run is left as it is. A resume keeps when the halt began.
func TestHaltCancelsTheAgentsRuns(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	w := &withdrawals{answers: map[string]string{"exc_1": "invalidated"}}
	f.server.Withdraw = w.withdraw
	f.restart()
	pending, running, done := f.stored(run.Pending), f.stored(run.Running), f.stored(run.Completed)
	paused := f.heldOn("exc_1")

	code, body := f.do("t2", "POST", "/agents/payouts/halt", nil)
	f.want(404, code, body, "halting another tenant's agent")
	code, body = f.do("t1", "POST", "/agents/payouts/halt", nil)
	f.want(200, code, body, "halt")
	if body["halted"] != true || body["own"] != true || body["tenant"] != false || body["stopped"] != float64(3) || body["halted_at"] == nil {
		t.Fatalf("halt answered %v", body)
	}
	for _, c := range []struct {
		r      run.Run
		status run.Status
		cancel bool
	}{{pending, run.Cancelled, true}, {running, run.Running, true}, {paused, run.Paused, true}, {done, run.Completed, false}} {
		got, _ := f.runs.Get(ctx, "t1", c.r.ID)
		if got.Status != c.status || got.Cancel != c.cancel {
			t.Errorf("%s run after the halt: %s, cancel %v; want %s, cancel %v", c.r.Status, got.Status, got.Cancel, c.status, c.cancel)
		}
	}
	if want := []string{"t1/" + paused.ID + "/exc_1"}; !slices.Equal(w.asked, want) {
		t.Fatalf("withdrew %v, want %v", w.asked, want)
	}

	code, body = f.do("t1", "GET", "/agents/payouts/halt", nil)
	f.want(200, code, body, "read the halt")
	if body["halted"] != true {
		t.Fatalf("the halt reads %v", body)
	}
	code, body = f.do("t1", "POST", "/agents/payouts/resume", nil)
	f.want(200, code, body, "resume")
	if body["halted"] != false || body["halted_at"] == nil {
		t.Fatalf("resume answered %v; want resumed, the halt's time kept", body)
	}
	code, body = f.do("t1", "POST", "/agents/nobody/halt", nil)
	f.want(404, code, body, "halting an agent that isn't stored")
}

// A paused run whose held call KIFF gave no ID to withdraw by can't be
// cancelled here; the halt still marks it to stop, and says so: KIFF refuses
// its held calls while halted, and it ends at its first checkpoint after.
func TestHaltMarksAPausedRunItCantWithdraw(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	paused := f.stored(run.Paused) // its requirement has no exception ID

	code, body := f.do("t1", "POST", "/agents/payouts/halt", nil)
	f.want(200, code, body, "halt")
	if body["stopped"] != float64(0) || body["unstopped"] != float64(1) {
		t.Fatalf("halt answered %v; want one run marked, not stopped", body)
	}
	if got, _ := f.runs.Get(ctx, "t1", paused.ID); got.Status != run.Paused || !got.Cancel {
		t.Fatalf("the paused run after the halt: %+v", got)
	}
}

// Halt all halts every agent of the tenant, those it makes meanwhile too,
// and cancels their runs. Resuming one agent doesn't release it while the
// tenant is halted; resuming the tenant leaves an agent halted on its own
// halted. Another tenant is never touched.
func TestHaltAll(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	f.putAgent("t1", "refunds")
	f.putAgent("t2", "payouts")
	pending := f.stored(run.Pending)

	code, body := f.do("t1", "POST", "/halt", nil)
	f.want(200, code, body, "halt all")
	if body["halted"] != true || body["tenant"] != true || body["stopped"] != float64(1) {
		t.Fatalf("halt all answered %v", body)
	}
	if got, _ := f.runs.Get(ctx, "t1", pending.ID); got.Status != run.Cancelled {
		t.Fatalf("a pending run after halt all: %s", got.Status)
	}
	f.putAgent("t1", "made-meanwhile")
	for _, id := range []string{"payouts", "refunds", "made-meanwhile"} {
		code, body = f.do("t1", "GET", "/agents/"+id+"/halt", nil)
		if code != 200 || body["halted"] != true || body["tenant"] != true || body["own"] != false {
			t.Errorf("%s under halt all: %d %v", id, code, body)
		}
	}
	if code, body = f.do("t2", "GET", "/agents/payouts/halt", nil); body["halted"] != false {
		t.Fatalf("another tenant's agent: %d %v", code, body)
	}

	f.do("t1", "POST", "/agents/refunds/halt", nil)
	code, body = f.do("t1", "POST", "/agents/payouts/resume", nil)
	if code != 200 || body["halted"] != true {
		t.Fatalf("resuming one agent under halt all: %d %v; want it still halted", code, body)
	}
	code, body = f.do("t1", "POST", "/resume", nil)
	f.want(200, code, body, "resume all")
	for id, halted := range map[string]bool{"payouts": false, "made-meanwhile": false, "refunds": true} {
		if _, body = f.do("t1", "GET", "/agents/"+id+"/halt", nil); body["halted"] != halted {
			t.Errorf("%s after resume all: %v; want halted %v", id, body, halted)
		}
	}
}

// What came before a halt never runs once resumed: the halt's time stays, and
// a run created at or before it is refused.
func TestAHaltOutlivesItsResume(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	at := now.Add(-time.Minute)
	if _, err := f.agents.Halt(ctx, "t1", "payouts", at); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.agents.Resume(ctx, "t1", "payouts", time.Time{}); err != nil {
		t.Fatal(err)
	}
	h, err := registry.Halts(ctx, f.agents, "t1", "payouts")
	if err != nil || h.On || !h.Before(at) || !h.Before(at.Add(-time.Second)) || h.Before(now) {
		t.Fatalf("Halts after the resume = %+v, %v", h, err)
	}
}

// Invariant: a resume that names its hour lifts only a halt last pressed before it, and says whether it did
// Category: halt
// Attack: a yes to resume is told late, after the person pressed Halt again, on this agent or on all of them
// Refused: it stays halted, by a second press over a halt that's on as by a new halt, and the answer says that nothing was lifted
func TestALateResumeLeavesALaterHalt(t *testing.T) {
	for _, path := range []string{"/agents/payouts", ""} {
		f := newRunFixture(t)
		f.putAgent("t1", "payouts")
		at := now
		f.server.Now = func() time.Time { return at }
		f.restart()
		resume := func(name string, body any, lifted, halted bool) {
			t.Helper()
			code, got := f.do("t1", "POST", path+"/resume", body)
			if code != 200 || got["lifted"] != lifted || got["halted"] != halted {
				t.Errorf("%s%s: %d %v; want lifted %v, halted %v", path, name, code, got, lifted, halted)
			}
		}
		before := func(at time.Time) map[string]any { return map[string]any{"before": at.Format(time.RFC3339Nano)} }
		f.do("t1", "POST", path+"/halt", nil)
		at = now.Add(time.Hour)
		code, body := f.do("t1", "POST", path+"/halt", nil)
		f.want(200, code, body, "pressed again")
		last := map[string]string{"": "tenant_last_halted_at", "/agents/payouts": "own_last_halted_at"}[path]
		if body["halted_at"] != now.UTC().Format(time.RFC3339Nano) || body[last] != at.UTC().Format(time.RFC3339Nano) {
			t.Errorf("%s pressed again: %v; want its first hour kept and the last one said", path, body)
		}
		resume(" between the two presses", before(now.Add(time.Minute)), false, true)
		resume(" at the hour of the last press", before(at), false, true)
		for name, bad := range map[string]any{"an hour lost on the way": map[string]any{}, "another field": map[string]any{"after": "x"}, "no hour": map[string]any{"before": "today"}} {
			if code, got := f.do("t1", "POST", path+"/resume", bad); code != 400 {
				t.Errorf("%s: %s: %d %v; want 400", path, name, code, got)
			}
		}
		resume(" after the last press", before(at.Add(time.Second)), true, false)
		resume(" told a second time", before(at.Add(time.Second)), false, false)
		at = now.Add(2 * time.Hour)
		f.do("t1", "POST", path+"/halt", nil)
		resume(" told once more, after a new halt", before(now.Add(time.Hour+time.Second)), false, true)
		resume(" with no hour, as before", nil, true, false)
	}
}
