package main

import (
	"context"
	"testing"
	"time"

	"github.com/kiff/agents/schedule"
	"github.com/kiff/agents/store/memory"
)

// A scheduled run's question waits until its schedule's next firing, read
// from the store as it is now: the agent's own schedule only. Another agent's
// schedule, one that's gone, or one that's off gives the zero time, so the
// question keeps run.ReplyWait.
func TestNextFiringReadsTheRunsOwnScheduleAsItIsNow(t *testing.T) {
	ctx := context.Background()
	store := memory.NewSchedules()
	now := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	for _, s := range []schedule.Schedule{
		{Tenant: "t1", ID: "daily", Agent: "rae", Cron: "0 8 * * *", Enabled: true},
		{Tenant: "t1", ID: "off", Agent: "rae", Cron: "0 8 * * *"},
	} {
		if err := store.Put(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	next := nextFiring(store)
	if got, want := next(ctx, "t1", "rae", "daily", now), time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("the daily job's next run: %s, want %s", got, want)
	}
	for name, c := range map[string][3]string{
		"another agent's":  {"t1", "bo", "daily"},
		"gone":             {"t1", "rae", "removed"},
		"off":              {"t1", "rae", "off"},
		"another tenant's": {"t2", "rae", "daily"},
	} {
		if got := next(ctx, c[0], c[1], c[2], now); !got.IsZero() {
			t.Errorf("%s schedule: %s, want the zero time", name, got)
		}
	}
}
