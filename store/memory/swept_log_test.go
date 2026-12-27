package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
)

// A run the sweep ends ERROR gets one Warn line, "run swept", with its
// reason's code and its trigger, and no tenant, run id or input: it's the line
// the stuck-run alarm counts. A run the sweep doesn't end logs nothing.
func TestTheSweepLogsEachRunItEnds(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := memory.NewRunsAt(clock)
	r := run.Run{Tenant: "tenant-secret", ID: "run-secret", Agent: "agent-secret", Trigger: run.Trigger("schedule"),
		Status: run.Pending, Input: "input-secret", Created: now, Wait: now.Add(run.PendingTimeout)}
	if err := s.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	_, err := run.Claim(ctx, s, r.Tenant, r.ID, "i1", now.Add(15*time.Minute), now)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	now = now.Add(15*time.Minute + run.LeaseGrace + time.Minute) // its invocation is gone
	if n, err := (run.Sweeper{Runs: s, Log: log}).Sweep(ctx, now, 10); err != nil || n != 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one line, got %q", buf.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got["msg"] != "run swept" || got["level"] != "WARN" || got["reason"] != "lease_ran_out" || got["trigger"] != "schedule" {
		t.Fatalf("line %v", got)
	}
	for _, s := range []string{"tenant-secret", "run-secret", "agent-secret", "input-secret"} {
		if strings.Contains(lines[0], s) {
			t.Fatalf("the line carries %q: %s", s, lines[0])
		}
	}
	buf.Reset()
	if n, err := (run.Sweeper{Runs: s, Log: log}).Sweep(ctx, now.Add(time.Hour), 10); err != nil || n != 0 || buf.Len() != 0 {
		t.Fatalf("a second sweep: %d, %v, logged %q", n, err, buf.String())
	}
}

// A run the sweep carries on gets one Info line, "run restarted", with the step it goes on from, which restart it is and its
// trigger, and nothing of whose run it is or what it's for.
func TestTheSweepLogsEachRunItCarriesOn(t *testing.T) {
	ctx := context.Background()
	for from, stopped := range map[string]func(*run.Run){
		"start":  func(*run.Run) {},
		"pause":  func(r *run.Run) { r.Paused = &run.Turn{} },
		"acting": func(r *run.Run) { r.Paused, r.Acting = &run.Turn{}, &run.Turn{} },
	} {
		now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
		s := memory.NewRunsAt(func() time.Time { return now })
		if err := s.Create(ctx, run.Run{Tenant: "tenant-secret", ID: "run-secret", Agent: "agent-secret", Trigger: run.Trigger("schedule"),
			Status: run.Pending, Input: "input-secret", Created: now, Wait: now.Add(run.PendingTimeout)}); err != nil {
			t.Fatal(err)
		}
		r, err := run.Claim(ctx, s, "tenant-secret", "run-secret", "i1", now.Add(15*time.Minute), now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.Change(ctx, s, r, now, func(n *run.Run) error { stopped(n); return nil }); err != nil {
			t.Fatal(err)
		}
		now = now.Add(15*time.Minute + run.LeaseGrace + time.Minute) // its invocation is gone
		var buf bytes.Buffer
		sw := run.Sweeper{Runs: s, Log: slog.New(slog.NewJSONHandler(&buf, nil)), Hold: func(context.Context, run.Run) error { return nil },
			Continue: func(context.Context, string, string) error { return nil }}
		if n, err := sw.Sweep(ctx, now, 10); err != nil || n != 1 {
			t.Fatalf("sweep: %d, %v", n, err)
		}
		var got map[string]any
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("want one line, got %q", buf.String())
		}
		delete(got, "time")
		if want := (map[string]any{"level": "INFO", "msg": "run restarted", "from": from, "restart": 1.0, "trigger": "schedule"}); !maps.Equal(got, want) {
			t.Errorf("line %v, want %v", got, want)
		}
	}
}

func TestSweptReasonCodes(t *testing.T) {
	for why, want := range map[string]string{
		// the literal texts tafs cloud words, so a drift in either constant fails here
		"its lease ran out: the invocation crashed or timed out": "lease_ran_out",
		"no invocation claimed it in time":                       "never_claimed",
		run.NeedsYou:                                             "needs_you",
		run.NeverStarted:                                         "never_started",
		run.CouldNotContinue:                                     "could_not_continue",
		"something new":                                          "other",
	} {
		if got := run.SweptReason(why); got != want {
			t.Errorf("SweptReason(%q) = %q, want %q", why, got, want)
		}
	}
}
