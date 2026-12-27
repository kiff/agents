package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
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

// unreadSchedules is a store whose list can't be read.
type unreadSchedules struct{ schedule.Schedules }

func (unreadSchedules) List(context.Context, string) ([]schedule.Schedule, error) {
	return nil, errors.New("throttled")
}

// An agent's hours are read from its account's schedules at each run. Hours that couldn't be read aren't "none": nothing is
// said of them, and the log says why.
func TestAnAgentsHoursAreReadAtEachRun(t *testing.T) {
	ctx := context.Background()
	store := memory.NewSchedules()
	now := time.Date(2026, 12, 27, 5, 0, 0, 0, time.UTC)
	s := schedule.Schedule{Tenant: "t1", ID: "week", Agent: "rae", Cron: "0 9 * * 1", Enabled: true}
	var lines bytes.Buffer
	told := timetable(store, slog.New(slog.NewJSONHandler(&lines, nil)))
	for _, cron := range []string{"0 9 * * 1", "0 8 * * 1"} {
		s.Cron = cron
		if err := store.Put(ctx, s); err != nil {
			t.Fatal(err)
		}
		if got := told(ctx, "t1", "rae", now); !strings.Contains(got, cron) {
			t.Errorf("%s isn't said: %q", cron, got)
		}
	}
	if got := told(ctx, "t2", "rae", now); got != "" || lines.Len() > 0 {
		t.Errorf("another account's agent is told %q, logged %s", got, lines.String())
	}
	if got := timetable(unreadSchedules{store}, slog.New(slog.NewJSONHandler(&lines, nil)))(ctx, "t1", "rae", now); got != "" || !strings.Contains(lines.String(), "own hours") {
		t.Errorf("hours that couldn't be read: %q, logged %s", got, lines.String())
	}
}
