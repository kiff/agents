// Package scheduletest holds the checks every schedule.Schedules store must
// pass. Each store's tests call Run with a function that returns an empty
// store.
package scheduletest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/schedule"
)

// Schedule returns a valid schedule for tenant and id.
func Schedule(tenant, id string) schedule.Schedule {
	return schedule.Schedule{Tenant: tenant, ID: id, Agent: "payouts", Cron: "0 9 * * 1-5",
		TimeZone: "Europe/Paris", Input: "Reconcile yesterday's payouts <and> report.", Enabled: true}
}

// Run runs every check against the stores newStore returns, one per check.
func Run(t *testing.T, newStore func(t *testing.T) schedule.Schedules) {
	ctx := context.Background()
	put := func(t *testing.T, s schedule.Schedules, sc schedule.Schedule) {
		t.Helper()
		if err := s.Put(ctx, sc); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("FollowUpsAreCappedTogether", func(t *testing.T) {
		s := newStore(t)
		put(t, s, Schedule("t1", "morning")) // not a follow-up: doesn't count
		var mu sync.Mutex
		var wg sync.WaitGroup
		set, other := 0, []error{}
		for i := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				f := Schedule("t1", fmt.Sprintf("fu-%d", i))
				f.FollowUp, f.Kind, f.Cron = true, schedule.KindOnce, ""
				err := s.PutFollowUp(ctx, f, 3)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					set++
				case !errors.Is(err, schedule.ErrFollowUpLimit):
					other = append(other, err) // contention, which the caller retries
				}
			}()
		}
		wg.Wait()
		all, err := s.List(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		open := 0
		for _, o := range all {
			if o.FollowUp && o.Enabled {
				open++
			}
		}
		if set > 3 || open != set {
			t.Fatalf("%d follow-ups set, %d stored, past the limit of 3 (other errors %v)", set, open, other)
		}
		for i := 0; open < 3; i++ { // the rest, one at a time
			f := Schedule("t1", fmt.Sprintf("more-%d", i))
			f.FollowUp, f.Kind, f.Cron = true, schedule.KindOnce, ""
			if err := s.PutFollowUp(ctx, f, 3); err != nil {
				t.Fatal(err)
			}
			open++
		}
		f := Schedule("t1", "one-too-many")
		f.FollowUp, f.Kind, f.Cron = true, schedule.KindOnce, ""
		if err := s.PutFollowUp(ctx, f, 3); !errors.Is(err, schedule.ErrFollowUpLimit) {
			t.Fatalf("a fourth: %v", err)
		}
		f.Agent = "refunds" // another agent's: its own three
		if err := s.PutFollowUp(ctx, f, 3); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("TheRulesAreKept", func(t *testing.T) {
		s := newStore(t)
		want := Schedule("t1", "morning")
		want.Missed, want.Busy = schedule.MissedSkip, schedule.BusySkip
		put(t, s, want)
		if got, err := s.Get(ctx, "t1", "morning"); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v (err %v)", got, err)
		}
	})

	t.Run("HistoryKeepsEachFiringOnceNewestFirst", func(t *testing.T) {
		h, ok := newStore(t).(schedule.History)
		if !ok {
			t.Skip("this store keeps no history")
		}
		day := time.Date(2026, 10, 19, 7, 0, 0, 0, time.UTC)
		for i, o := range []string{schedule.FiredRun, schedule.FiredMissed, schedule.FiredBusy} {
			due := day.Add(time.Duration(i) * 24 * time.Hour)
			if err := h.Add(ctx, "t1", "morning", schedule.Fired{Due: due, At: due.Add(time.Minute), Outcome: o}); err != nil {
				t.Fatal(err)
			}
		}
		// The first firing again (a repeated delivery): it replaces itself.
		if err := h.Add(ctx, "t1", "morning", schedule.Fired{Due: day, At: day.Add(2 * time.Minute), Outcome: schedule.FiredRun, Run: "r1"}); err != nil {
			t.Fatal(err)
		}
		if err := h.Add(ctx, "t2", "morning", schedule.Fired{Due: day, At: day, Outcome: schedule.FiredRun}); err != nil {
			t.Fatal(err)
		}
		got, err := h.Firings(ctx, "t1", "morning", 10)
		if err != nil || len(got) != 3 {
			t.Fatalf("%d firings (%v)", len(got), err)
		}
		if got[0].Outcome != schedule.FiredBusy || got[2].Outcome != schedule.FiredRun || got[2].Run != "r1" || !got[2].Due.Equal(day) {
			t.Fatalf("history %+v", got)
		}
		if two, err := h.Firings(ctx, "t1", "morning", 2); err != nil || len(two) != 2 || two[0].Outcome != schedule.FiredBusy {
			t.Fatalf("limited: %+v (%v)", two, err)
		}
	})

	t.Run("GetReturnsWhatWasPut", func(t *testing.T) {
		s := newStore(t)
		want := Schedule("t1", "morning")
		want.Input = strings.Repeat("<&>", schedule.MaxInput/3)
		put(t, s, want)
		if got, err := s.Get(ctx, "t1", "morning"); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v (err %v)\nwant %+v", got, err, want)
		}
	})

	t.Run("PutReplaces", func(t *testing.T) {
		s := newStore(t)
		sc := Schedule("t1", "morning")
		put(t, s, sc)
		sc.Cron, sc.Enabled, sc.TimeZone = "30 7 * * *", false, ""
		put(t, s, sc)
		if got, err := s.Get(ctx, "t1", "morning"); err != nil || !reflect.DeepEqual(got, sc) {
			t.Fatalf("got %+v (err %v), want the replacement %+v", got, err, sc)
		}
	})

	t.Run("MissingIsNotFound", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, "t1", "nothing"); !errors.Is(err, schedule.ErrNotFound) {
			t.Fatalf("got %v, want ErrNotFound", err)
		}
	})

	t.Run("TenantsAreApart", func(t *testing.T) {
		s := newStore(t)
		mine, theirs := Schedule("t1", "morning"), Schedule("t2", "morning")
		theirs.Input = "Another tenant's job."
		put(t, s, mine)
		put(t, s, theirs)
		if got, err := s.Get(ctx, "t1", "morning"); err != nil || !reflect.DeepEqual(got, mine) {
			t.Fatalf("t1 got %+v (err %v), want its own", got, err)
		}
		if _, err := s.Get(ctx, "t3", "morning"); !errors.Is(err, schedule.ErrNotFound) {
			t.Fatalf("a tenant with no schedules found one: %v", err)
		}
		if err := s.Delete(ctx, "t2", "morning"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, "t1", "morning"); err != nil {
			t.Fatalf("deleting t2's schedule removed t1's: %v", err)
		}
	})

	t.Run("ListIsTheTenantsByID", func(t *testing.T) {
		s := newStore(t)
		// Enough schedules that a store returning them unsorted is caught.
		for _, id := range []string{"weekly", "daily", "morning", "close", "audit", "payroll", "taxes", "evening"} {
			put(t, s, Schedule("t1", id))
		}
		put(t, s, Schedule("t2", "other"))
		list, err := s.List(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, sc := range list {
			if sc.Tenant != "t1" || sc.Cron == "" {
				t.Fatalf("t1's list holds %+v", sc)
			}
			ids = append(ids, sc.ID)
		}
		const want = "audit,close,daily,evening,morning,payroll,taxes,weekly"
		if got := strings.Join(ids, ","); got != want {
			t.Fatalf("listed %s, want %s", got, want)
		}
	})

	t.Run("DeleteIsSafeToRepeat", func(t *testing.T) {
		s := newStore(t)
		put(t, s, Schedule("t1", "morning"))
		for i := range 2 {
			if err := s.Delete(ctx, "t1", "morning"); err != nil {
				t.Fatalf("delete %d: %v", i+1, err)
			}
		}
		if _, err := s.Get(ctx, "t1", "morning"); !errors.Is(err, schedule.ErrNotFound) {
			t.Fatalf("got %v after delete, want ErrNotFound", err)
		}
	})
}

// RunWaitings runs every check against the schedule.Waitings stores
// newStore returns, one per check.
func RunWaitings(t *testing.T, newStore func(t *testing.T) schedule.Waitings) {
	ctx := context.Background()
	due := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	w := func(tenant, agent, id string, d time.Duration) schedule.Waiting {
		return schedule.Waiting{Tenant: tenant, Agent: agent, Schedule: id, Due: due.Add(d)}
	}
	t.Run("a firing that comes late doesn't replace a later one", func(t *testing.T) {
		st := newStore(t)
		if _, _, err := st.Swap(ctx, w("t1", "refunds", "inbox", 15*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Swap(ctx, w("t1", "refunds", "morning", 0)); !errors.Is(err, schedule.ErrNewerWaiting) {
			t.Fatalf("an older firing: %v", err)
		}
		if _, replaced, err := st.Swap(ctx, w("t1", "refunds", "inbox", 15*time.Minute)); err != nil || !replaced { // the same, again
			t.Fatalf("a repeated delivery: replaced %v, %v", replaced, err)
		}
		got, ok, err := st.Take(ctx, "t1", "refunds")
		if err != nil || !ok || got.Schedule != "inbox" {
			t.Fatalf("took %+v (%v), %v", got, ok, err)
		}
	})
	t.Run("one per agent, the latest", func(t *testing.T) {
		st := newStore(t)
		if _, replaced, err := st.Swap(ctx, w("t1", "refunds", "morning", 0)); err != nil || replaced {
			t.Fatalf("first: replaced %v, %v", replaced, err)
		}
		prev, replaced, err := st.Swap(ctx, w("t1", "refunds", "inbox", time.Minute))
		if err != nil || !replaced || prev != w("t1", "refunds", "morning", 0) {
			t.Fatalf("second: replaced %+v (%v), %v", prev, replaced, err)
		}
		if _, _, err := st.Swap(ctx, w("t2", "refunds", "morning", 0)); err != nil { // another tenant's agent: its own place
			t.Fatal(err)
		}
		got, ok, err := st.Take(ctx, "t1", "refunds")
		if err != nil || !ok || !got.Due.Equal(due.Add(time.Minute)) || got.Schedule != "inbox" {
			t.Fatalf("took %+v (%v), %v", got, ok, err)
		}
		if _, ok, err := st.Take(ctx, "t1", "refunds"); err != nil || ok {
			t.Fatalf("taken twice: %v, %v", ok, err)
		}
		all, err := st.List(ctx, 10)
		if err != nil || len(all) != 1 || all[0].Tenant != "t2" {
			t.Fatalf("listed %+v, %v", all, err)
		}
	})
}

// RunHelds runs every check against the schedule.Helds stores newStore
// returns, one per check.
func RunHelds(t *testing.T, newStore func(t *testing.T) schedule.Helds) {
	ctx := context.Background()
	due := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	h := func(tenant, id, mark string, d time.Duration) schedule.Held {
		return schedule.Held{Tenant: tenant, Schedule: id, Due: due.Add(d), Mark: mark}
	}
	hold := func(t *testing.T, st schedule.Helds, all ...schedule.Held) {
		t.Helper()
		for _, x := range all {
			if err := st.Hold(ctx, x); err != nil {
				t.Fatal(err)
			}
		}
	}
	list := func(t *testing.T, st schedule.Helds, limit int) []schedule.Held {
		t.Helper()
		all, err := st.List(ctx, limit)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	t.Run("the longest due first, each firing once", func(t *testing.T) {
		st := newStore(t)
		hold(t, st, h("t1", "morning", "a", time.Hour), h("t2", "morning", "b", 0), h("t1", "inbox", "c", time.Minute), h("t2", "morning", "d", 0))
		want := []schedule.Held{h("t2", "morning", "d", 0), h("t1", "inbox", "c", time.Minute), h("t1", "morning", "a", time.Hour)}
		if got := list(t, st, 10); !slices.Equal(got, want) {
			t.Fatalf("held %+v, want %+v", got, want)
		}
		if got := list(t, st, 2); !slices.Equal(got, want[:2]) {
			t.Fatalf("two of them: %+v", got)
		}
	})
	t.Run("one held again since isn't let go", func(t *testing.T) {
		st := newStore(t)
		hold(t, st, h("t1", "morning", "a", 0), h("t1", "morning", "b", 0))
		if err := st.LetGo(ctx, h("t1", "morning", "a", 0)); err != nil {
			t.Fatal(err)
		}
		if got := list(t, st, 10); len(got) != 1 || got[0].Mark != "b" {
			t.Fatalf("held %+v, want the second", got)
		}
		for range 2 { // gone already: no error
			if err := st.LetGo(ctx, h("t1", "morning", "b", 0)); err != nil {
				t.Fatal(err)
			}
		}
		if got := list(t, st, 10); len(got) != 0 {
			t.Fatalf("still held: %+v", got)
		}
	})
}
