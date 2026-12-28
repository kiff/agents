// Package registrytest holds the checks every registry.Agents store must pass.
// Each store's tests call Run with a function that returns an empty store.
package registrytest

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/session"
)

// Definition returns a valid definition for tenant and id.
func Definition(tenant, id string) registry.Definition {
	keep := session.DefaultPolicy(30 * 24 * time.Hour)
	keep[session.Usage] = session.Rule{Keep: session.Kept, Retention: 90 * 24 * time.Hour}
	return registry.Definition{
		Tenant: tenant, ID: id,
		Instructions: "You reconcile payouts.\n\nKIFF's skill: every write goes through KIFF.",
		Model:        "a-model", Price: model.Price{Input: 3_000_000, Output: 15_000_000, CacheRead: 300_000, CacheWrite: 3_750_000},
		MaxTokens: 8192, Effort: "high", Gateway: "https://gateway.test/mcp", KeyRef: "agents/" + id,
		Keep: keep, MaxCost: 500_000, MaxTurns: 20, History: 5,
	}
}

// Largest returns the largest definition Check accepts for tenant and id,
// its instructions made of what encoding makes longest: control characters,
// six bytes each once stored.
func Largest(tenant, id string) registry.Definition {
	d := Definition(tenant, id)
	d.Instructions = ""
	b, err := registry.Encode(d)
	if err != nil {
		panic(err)
	}
	d.Instructions = strings.Repeat("\x01", (registry.MaxSize-len(b))/6)
	return d
}

// Run runs every check against the stores newStore returns, one per check.
func Run(t *testing.T, newStore func(t *testing.T) registry.Agents) {
	ctx := context.Background()
	put := func(t *testing.T, s registry.Agents, d registry.Definition) {
		t.Helper()
		if err := s.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("GetReturnsWhatWasPut", func(t *testing.T) {
		s := newStore(t)
		want := Definition("t1", "payouts")
		put(t, s, want)
		got, err := s.Get(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v\nwant %+v", got, want)
		}
	})

	t.Run("TheLargestDefinitionFits", func(t *testing.T) {
		s := newStore(t)
		want := Largest("t1", "payouts")
		if err := want.Check(); err != nil {
			t.Fatalf("Largest is refused: %v", err)
		}
		put(t, s, want)
		got, err := s.Get(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		if got.Instructions != want.Instructions {
			t.Fatalf("got %d bytes of instructions back, want %d", len(got.Instructions), len(want.Instructions))
		}
	})

	// Instructions are full of '<', '>' and '&'; a store that escapes them
	// stores six bytes for each.
	t.Run("MarkupIsStoredAsIs", func(t *testing.T) {
		s := newStore(t)
		want := Largest("t1", "payouts")
		want.Instructions = strings.Repeat("<", len(want.Instructions)*5)
		if err := want.Check(); err != nil {
			t.Fatalf("refused: %v", err)
		}
		put(t, s, want)
		if got, err := s.Get(ctx, "t1", "payouts"); err != nil || got.Instructions != want.Instructions {
			t.Fatalf("got %d bytes of instructions back (err %v), want %d", len(got.Instructions), err, len(want.Instructions))
		}
	})

	t.Run("PutReplaces", func(t *testing.T) {
		s := newStore(t)
		d := Definition("t1", "payouts")
		put(t, s, d)
		d.Instructions, d.MaxCost = "New instructions.", 1_000_000
		d.Keep = session.DefaultPolicy(time.Hour)
		put(t, s, d)
		got, err := s.Get(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, d) {
			t.Fatalf("got %+v\nwant the replacement %+v", got, d)
		}
	})

	t.Run("MissingIsNotFound", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(ctx, "t1", "nobody"); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("got %v, want ErrNotFound", err)
		}
	})

	t.Run("TenantsAreApart", func(t *testing.T) {
		s := newStore(t)
		mine, theirs := Definition("t1", "payouts"), Definition("t2", "payouts")
		theirs.Instructions = "Another tenant's agent."
		put(t, s, mine)
		put(t, s, theirs)
		if got, err := s.Get(ctx, "t1", "payouts"); err != nil || got.Instructions != mine.Instructions {
			t.Fatalf("t1 got %q (err %v), want its own agent", got.Instructions, err)
		}
		if _, err := s.Get(ctx, "t3", "payouts"); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("a tenant with no agents found one: %v", err)
		}
		if err := s.Delete(ctx, "t2", "payouts"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, "t1", "payouts"); err != nil {
			t.Fatalf("deleting t2's agent removed t1's: %v", err)
		}
		if list, err := s.List(ctx, "t2"); err != nil || len(list) != 0 {
			t.Fatalf("t2 lists %d agents (err %v) after deleting its only one", len(list), err)
		}
	})

	t.Run("ListIsTheTenantsByID", func(t *testing.T) {
		s := newStore(t)
		// Enough agents that a store returning them unsorted is caught.
		for _, id := range []string{"refunds", "chargebacks", "payouts", "e-invoices", "disputes", "tax", "billing", "vendors"} {
			put(t, s, Definition("t1", id))
		}
		put(t, s, Definition("t2", "other"))
		list, err := s.List(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, d := range list {
			if d.Tenant != "t1" {
				t.Fatalf("t1's list holds an agent of %q", d.Tenant)
			}
			ids = append(ids, d.ID)
		}
		const want = "billing,chargebacks,disputes,e-invoices,payouts,refunds,tax,vendors"
		if got := strings.Join(ids, ","); got != want {
			t.Fatalf("listed %s, want %s", got, want)
		}
		if list[0].Keep == nil || list[0].Price != Definition("t1", "x").Price {
			t.Fatalf("a listed definition is incomplete: %+v", list[0])
		}
	})

	t.Run("DeleteIsSafeToRepeat", func(t *testing.T) {
		s := newStore(t)
		put(t, s, Definition("t1", "payouts"))
		for i := range 2 {
			if err := s.Delete(ctx, "t1", "payouts"); err != nil {
				t.Fatalf("delete %d: %v", i+1, err)
			}
		}
		if _, err := s.Get(ctx, "t1", "payouts"); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("got %v after delete, want ErrNotFound", err)
		}
	})

	t.Run("StoredIsACopy", func(t *testing.T) {
		s := newStore(t)
		d := Definition("t1", "payouts")
		put(t, s, d)
		d.Keep[session.ToolResult] = session.Rule{Keep: session.Kept}
		got, _ := s.Get(ctx, "t1", "payouts")
		got.Keep[session.ToolResult] = session.Rule{Keep: session.Kept}
		again, err := s.Get(ctx, "t1", "payouts")
		if err != nil {
			t.Fatal(err)
		}
		if again.Keep[session.ToolResult].Keep == session.Kept {
			t.Fatal("changing a definition after Put, or one Get returned, changed the stored keep rules")
		}
	})
	versions(t, newStore)
	switching(t, newStore)
	cards(t, newStore)
	trials(t, newStore)

}

// versions checks the agent's versions (kiff/tafs#107): kept apart from
// what's live until switched, every one listed, any one live again.
func versions(t *testing.T, newStore func(t *testing.T) registry.Agents) {
	ctx := context.Background()

	t.Run("APutVersionIsntLiveUntilSwitched", func(t *testing.T) {
		s := newStore(t)
		v1 := Definition("t1", "refunds")
		if err := s.Put(ctx, v1); err != nil {
			t.Fatal(err)
		}
		v2 := v1
		v2.Instructions = "Read the payment before you refund it."
		n, err := s.PutVersion(ctx, v2, registry.Version{Note: "reads first", By: "setup", Revisions: []string{"rev_2"}, Draft: "drf_2"})
		if err != nil || n != 2 {
			t.Fatalf("PutVersion = %d, %v; want 2 (the live one kept as 1)", n, err)
		}
		live, err := s.Get(ctx, "t1", "refunds")
		if err != nil || live.Instructions != v1.Instructions || live.Version != 1 {
			t.Fatalf("live after PutVersion = v%d %q, %v; want v1, unchanged", live.Version, live.Instructions, err)
		}
		vs, err := s.Versions(ctx, "t1", "refunds")
		if err != nil || len(vs) != 2 {
			t.Fatalf("Versions = %+v, %v", vs, err)
		}
		if !vs[0].Live || vs[0].Note != registry.NoteFirst || vs[1].Live || vs[1].N != 2 || vs[1].Note != "reads first" || vs[1].By != "setup" ||
			len(vs[1].Revisions) != 1 || vs[1].Revisions[0] != "rev_2" || vs[1].Draft != "drf_2" || vs[1].Created.IsZero() {
			t.Fatalf("Versions = %+v", vs)
		}
		if d1, _ := registry.Digest(v1); vs[0].Digest != d1 {
			t.Fatalf("v1's digest %q, want the live definition's %q", vs[0].Digest, d1)
		}
		got, err := s.GetVersion(ctx, "t1", "refunds", 2)
		if err != nil || got.Instructions != v2.Instructions || got.Version != 2 {
			t.Fatalf("GetVersion(2) = %+v, %v", got, err)
		}
	})

	t.Run("SwitchGoesForwardAndBack", func(t *testing.T) {
		s := newStore(t)
		v1 := Definition("t1", "refunds")
		if err := s.Put(ctx, v1); err != nil {
			t.Fatal(err)
		}
		v2 := v1
		v2.Instructions = "Version two."
		if _, err := s.PutVersion(ctx, v2, registry.Version{Note: "two"}); err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{2, 1, 2} {
			if err := s.Switch(ctx, "t1", "refunds", n); err != nil {
				t.Fatalf("Switch(%d): %v", n, err)
			}
			live, _ := s.Get(ctx, "t1", "refunds")
			vs, _ := s.Versions(ctx, "t1", "refunds")
			if live.Version != n || !vs[n-1].Live || vs[2-n].Live {
				t.Fatalf("after Switch(%d): live v%d, versions %+v", n, live.Version, vs)
			}
		}
		if err := s.Switch(ctx, "t1", "refunds", 3); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("Switch(3) = %v, want ErrNoVersion", err)
		}
		if _, err := s.GetVersion(ctx, "t1", "refunds", 9); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("GetVersion(9) = %v, want ErrNoVersion", err)
		}
	})

	t.Run("PutOnAVersionedAgentIsItsNextVersionLive", func(t *testing.T) {
		s := newStore(t)
		d := Definition("t1", "refunds")
		if err := s.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutVersion(ctx, d, registry.Version{Note: "same"}); err != nil {
			t.Fatal(err)
		}
		d.Instructions = "An upgrade."
		if err := s.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		live, _ := s.Get(ctx, "t1", "refunds")
		vs, _ := s.Versions(ctx, "t1", "refunds")
		if live.Version != 3 || live.Instructions != "An upgrade." || len(vs) != 3 || !vs[2].Live || vs[2].Note != registry.NotePut {
			t.Fatalf("live v%d %q, versions %+v; want the upgrade as v3, live", live.Version, live.Instructions, vs)
		}
	})

	t.Run("VersionsAreTheirAgentsAndTenants", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.PutVersion(ctx, Definition("t1", "nobody"), registry.Version{}); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("PutVersion for an agent not stored = %v, want ErrNotFound", err)
		}
		d := Definition("t1", "refunds")
		if err := s.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutVersion(ctx, d, registry.Version{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetVersion(ctx, "t2", "refunds", 1); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("another tenant's version = %v, want ErrNoVersion", err)
		}
		if err := s.Switch(ctx, "t2", "refunds", 1); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("Switch in another tenant = %v, want ErrNotFound", err)
		}
		if err := s.Delete(ctx, "t1", "refunds"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetVersion(ctx, "t1", "refunds", 1); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("a version after Delete = %v, want ErrNoVersion", err)
		}
	})
}

// switching checks the mark an agent carries while it switches versions
// (kiff/tafs#107).
func switching(t *testing.T, newStore func(t *testing.T) registry.Agents) {
	ctx := context.Background()
	at := time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)

	t.Run("OneSwitchAtATime", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 2, At: at}); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("BeginSwitch on no agent = %v; want ErrNotFound", err)
		}
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Switching(ctx, "t1", "refunds"); ok || err != nil {
			t.Fatalf("Switching before any = %v, %v; want none", ok, err)
		}
		got, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 2, Draft: "drf_2", At: at})
		if err != nil || got.N != 2 || got.Draft != "drf_2" || !got.At.Equal(at) {
			t.Fatalf("BeginSwitch = %+v, %v", got, err)
		}
		again, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 2, Draft: "drf_x", At: at.Add(time.Hour)})
		if err != nil || again.Draft != "drf_2" || !again.At.Equal(at) {
			t.Fatalf("BeginSwitch to the same version again = %+v, %v; want the first mark kept", again, err)
		}
		other, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 3, At: at})
		if !errors.Is(err, registry.ErrSwitching) || other.N != 2 {
			t.Fatalf("BeginSwitch to another version = %+v, %v; want ErrSwitching with the mark", other, err)
		}
		if sw, ok, err := s.Switching(ctx, "t1", "refunds"); !ok || err != nil || sw.N != 2 {
			t.Fatalf("Switching = %+v, %v, %v", sw, ok, err)
		}
		// Its draft replaced in place: the same mark, begun when it was.
		if _, err := s.SwitchDraft(ctx, "t1", "refunds", 3, "drf_3"); !errors.Is(err, registry.ErrNoSwitch) {
			t.Fatalf("SwitchDraft for another version = %v; want ErrNoSwitch", err)
		}
		if _, err := s.SwitchDraft(ctx, "t2", "refunds", 2, "drf_3"); !errors.Is(err, registry.ErrNoSwitch) {
			t.Fatalf("SwitchDraft in another tenant = %v; want ErrNoSwitch", err)
		}
		if sw, err := s.SwitchDraft(ctx, "t1", "refunds", 2, "drf_2b"); err != nil || sw.N != 2 || sw.Draft != "drf_2b" || !sw.At.Equal(at) {
			t.Fatalf("SwitchDraft = %+v, %v; want version 2 waiting for drf_2b, begun at %v", sw, err, at)
		}
		if sw, ok, err := s.Switching(ctx, "t1", "refunds"); !ok || err != nil || sw.Draft != "drf_2b" || !sw.At.Equal(at) {
			t.Fatalf("Switching after SwitchDraft = %+v, %v, %v", sw, ok, err)
		}
		if _, ok, _ := s.Switching(ctx, "t2", "refunds"); ok {
			t.Fatal("another tenant's agent of the same id is switching")
		}
		if err := s.EndSwitch(ctx, "t1", "refunds"); err != nil {
			t.Fatal(err)
		}
		if err := s.EndSwitch(ctx, "t1", "refunds"); err != nil {
			t.Fatalf("EndSwitch with none = %v; want nil", err)
		}
		if _, err := s.SwitchDraft(ctx, "t1", "refunds", 2, "drf_2c"); !errors.Is(err, registry.ErrNoSwitch) {
			t.Fatalf("SwitchDraft after the end = %v; want ErrNoSwitch", err)
		}
		if _, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 3, At: at}); err != nil {
			t.Fatalf("BeginSwitch after the end = %v", err)
		}
	})

	t.Run("APlainSwitchLapses", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		late := at.Add(registry.SwitchHalfway)
		underWay := func(now time.Time) bool {
			t.Helper()
			_, on, err := registry.SwitchUnderWay(ctx, s, "t1", "refunds", now)
			if err != nil {
				t.Fatal(err)
			}
			return on
		}
		if _, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 2, Draft: "drf_2", Plain: true, At: at}); err != nil {
			t.Fatal(err)
		}
		if !underWay(late.Add(-time.Second)) || underWay(late) {
			t.Fatalf("a plain switch holds for %v, and no longer", registry.SwitchHalfway)
		}
		if other, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 3, At: late.Add(-time.Second)}); !errors.Is(err, registry.ErrSwitching) || other.N != 2 {
			t.Fatalf("BeginSwitch before it lapses = %+v, %v; want ErrSwitching with the mark", other, err)
		}
		// Lapsed, it's written over: by another version's switch, or by its own begun again.
		if sw, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 3, Plain: true, At: late}); err != nil || sw.N != 3 || !sw.At.Equal(late) {
			t.Fatalf("BeginSwitch over a lapsed one = %+v, %v; want version 3's", sw, err)
		}
		later := late.Add(registry.SwitchHalfway)
		if sw, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 3, Plain: true, At: later}); err != nil || !sw.At.Equal(later) {
			t.Fatalf("the same switch begun again after it lapsed = %+v, %v; want begun at %v", sw, err, later)
		}
		// Waiting for a Card from here on, it stands until it's done or dropped.
		if sw, err := s.SwitchDraft(ctx, "t1", "refunds", 3, "drf_3"); err != nil || sw.Plain {
			t.Fatalf("SwitchDraft = %+v, %v; want it to wait for the draft", sw, err)
		}
		if !underWay(later.Add(48 * time.Hour)) {
			t.Fatal("a switch that waits for a Card's confirmation lapsed")
		}
	})

	t.Run("DeleteEndsTheSwitch", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.BeginSwitch(ctx, "t1", "refunds", registry.Switching{N: 2, At: at}); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, "t1", "refunds"); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Switching(ctx, "t1", "refunds"); ok || err != nil {
			t.Fatalf("Switching after Delete = %v, %v; want none", ok, err)
		}
	})

	// A halt keeps its first At, a resume keeps it too,
	// and the tenant's own halt is apart from every agent's.
	t.Run("Halt", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Halt(ctx, "t1", "refunds", at); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("Halt on no agent = %v; want ErrNotFound", err)
		}
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		if h, err := s.Halted(ctx, "t1", "refunds"); err != nil || h != (registry.Halt{}) {
			t.Fatalf("Halted before any = %+v, %v; want the zero Halt", h, err)
		}
		if h, err := s.Halt(ctx, "t1", "refunds", at); err != nil || !h.On || !h.At.Equal(at) {
			t.Fatalf("Halt = %+v, %v", h, err)
		}
		if h, err := s.Halt(ctx, "t1", "refunds", at.Add(time.Hour)); err != nil || !h.On || !h.At.Equal(at) {
			t.Fatalf("Halt again = %+v, %v; want the first halt's At kept", h, err)
		}
		if h, err := s.Halt(ctx, "t1", "refunds", at.Add(time.Minute)); err != nil || !h.Pressed().Equal(at.Add(time.Hour)) {
			t.Fatalf("Halt told late = %+v, %v; want the last press kept", h, err)
		}
		if h, lifted, err := s.Resume(ctx, "t1", "refunds", at.Add(time.Hour)); err != nil || lifted || !h.On {
			t.Fatalf("Resume from the hour of the last press = %+v, %v, %v; want it still halted", h, lifted, err)
		}
		if h, err := s.Halted(ctx, "t1", "refunds"); err != nil || !h.On || !h.At.Equal(at) || !h.Pressed().Equal(at.Add(time.Hour)) {
			t.Fatalf("Halted = %+v, %v; want both hours as stored", h, err)
		}
		if h, lifted, err := s.Resume(ctx, "t1", "refunds", at.Add(time.Hour+time.Second)); err != nil || !lifted || h.On {
			t.Fatalf("Resume from after the last press = %+v, %v, %v; want it lifted", h, lifted, err)
		}
		if h, lifted, err := s.Resume(ctx, "t1", "refunds", at.Add(2*time.Hour)); err != nil || lifted || h.On {
			t.Fatalf("Resume of none = %+v, %v, %v", h, lifted, err)
		}
		if h, err := s.Halt(ctx, "t1", "refunds", at); err != nil || !h.On || !h.Pressed().Equal(at) {
			t.Fatalf("Halt anew = %+v, %v; want nothing of the halt before it", h, err)
		}
		if h, _ := s.Halted(ctx, "t2", "refunds"); h.On {
			t.Fatal("another tenant's agent of the same id is halted")
		}
		if h, _ := s.Halted(ctx, "t1", registry.Tenant); h.On {
			t.Fatal("halting an agent halted its tenant")
		}
		if h, lifted, err := s.Resume(ctx, "t1", "refunds", time.Time{}); err != nil || h.On || !lifted || !h.At.Equal(at) {
			t.Fatalf("Resume = %+v, %v; want off, its At kept", h, err)
		}
		if h, lifted, err := s.Resume(ctx, "t1", "refunds", time.Time{}); err != nil || h.On || lifted {
			t.Fatalf("Resume again = %+v, %v; want no error", h, err)
		}
		later := at.Add(2 * time.Hour)
		if h, err := s.Halt(ctx, "t1", "refunds", later); err != nil || !h.On || !h.At.Equal(later) {
			t.Fatalf("Halt after a resume = %+v, %v; want a new halt from %v", h, err, later)
		}

		if h, err := s.Halt(ctx, "t1", registry.Tenant, at); err != nil || !h.On || !h.At.Equal(at) {
			t.Fatalf("Halt of the tenant = %+v, %v", h, err)
		}
		if h, err := registry.Halts(ctx, s, "t1", "refunds"); err != nil || !h.On || !h.At.Equal(later) {
			t.Fatalf("Halts = %+v, %v; want halted, from the later halt", h, err)
		}
		if _, _, err := s.Resume(ctx, "t1", "refunds", time.Time{}); err != nil {
			t.Fatal(err)
		}
		if h, _ := registry.Halts(ctx, s, "t1", "refunds"); !h.On {
			t.Fatal("an agent resumed on its own runs while its tenant is halted")
		}
		if _, _, err := s.Resume(ctx, "t1", registry.Tenant, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if h, _ := registry.Halts(ctx, s, "t1", "refunds"); h.On || !h.Before(later) || h.Before(later.Add(time.Second)) {
			t.Fatalf("Halts after both resumed = %+v; want off, with what came before %v left behind", h, later)
		}

		if _, err := s.Halt(ctx, "t1", "refunds", later); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, "t1", "refunds"); err != nil {
			t.Fatal(err)
		}
		if h, err := s.Halted(ctx, "t1", "refunds"); err != nil || h.On {
			t.Fatalf("Halted after Delete = %+v, %v; want none", h, err)
		}
		if h, _ := s.Halted(ctx, "t1", registry.Tenant); !h.At.Equal(at) {
			t.Fatalf("the tenant's halt after an agent's Delete = %+v; want it kept", h)
		}
	})
}

// cards checks that a version records the Cards it runs under
// (kiff/tafs#107).
func cards(t *testing.T, newStore func(t *testing.T) registry.Agents) {
	ctx := context.Background()
	t.Run("WhatATenantKeepsInOnePlaceIsReadAtOnce", func(t *testing.T) {
		s := newStore(t)
		at := time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)
		// "t1" begins "t1|x" and "t10" begins with it: none is read for another.
		for _, tenant := range []string{"t1", "t10", "t1|x"} {
			for _, id := range []string{"a", "b"} {
				if err := s.Put(ctx, Definition(tenant, id)); err != nil {
					t.Fatal(err)
				}
			}
		}
		halts, err := s.TenantHalts(ctx, "t1")
		trials, err2 := s.TenantTrials(ctx, "t1")
		marks, err3 := s.TenantSwitching(ctx, "t1")
		if err := errors.Join(err, err2, err3); err != nil || len(halts)+len(trials)+len(marks) != 0 {
			t.Fatalf("before any: %v, %v, %v, %v; want none of each", halts, trials, marks, err)
		}
		for _, tenant := range []string{"t1", "t10", "t1|x"} {
			if _, err := s.Halt(ctx, tenant, "a", at); err != nil {
				t.Fatal(err)
			}
			if err := s.OpenTrial(ctx, registry.Trial{Tenant: tenant, Agent: "a", ID: "tr_" + tenant, N: 2, Started: at, Used: at}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.PutVersion(ctx, Definition(tenant, "b"), registry.Version{}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.BeginSwitch(ctx, tenant, "b", registry.Switching{N: 2, At: at}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Halt(ctx, "t1", registry.Tenant, at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if halts, err = s.TenantHalts(ctx, "t1"); err != nil || len(halts) != 2 {
			t.Fatalf("TenantHalts = %+v, %v; want a's and the tenant's own", halts, err)
		}
		for _, id := range []string{"a", registry.Tenant} {
			if one, err := s.Halted(ctx, "t1", id); err != nil || halts[id] != one || !one.On {
				t.Fatalf("TenantHalts[%q] = %+v; Halted = %+v, %v", id, halts[id], one, err)
			}
		}
		one, _, err := s.Trial(ctx, "t1", "a")
		if trials, err2 = s.TenantTrials(ctx, "t1"); err != nil || err2 != nil || len(trials) != 1 || !reflect.DeepEqual(trials["a"], one) || one.ID != "tr_t1" {
			t.Fatalf("TenantTrials = %+v, %v; Trial = %+v, %v", trials, err2, one, err)
		}
		mark, _, err := s.Switching(ctx, "t1", "b")
		if marks, err3 = s.TenantSwitching(ctx, "t1"); err != nil || err3 != nil || len(marks) != 1 || !reflect.DeepEqual(marks["b"], mark) || mark.N != 2 {
			t.Fatalf("TenantSwitching = %+v, %v; Switching = %+v, %v", marks, err3, mark, err)
		}
		// The live version is the one its caller read.
		live, err := s.Get(ctx, "t1", "b")
		if err != nil {
			t.Fatal(err)
		}
		vs, err := s.VersionsOf(ctx, live)
		if want, err2 := s.Versions(ctx, "t1", "b"); err != nil || err2 != nil || len(vs) != 2 || !vs[0].Live || !reflect.DeepEqual(vs, want) {
			t.Fatalf("VersionsOf = %+v, %v; Versions = %+v, %v", vs, err, want, err2)
		}
	})
	t.Run("AVersionRecordsItsCards", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		v2 := Definition("t1", "refunds")
		v2.Instructions = "Version two."
		if _, err := s.PutVersion(ctx, v2, registry.Version{Note: "two"}); err != nil {
			t.Fatal(err)
		}
		want := []registry.CardRevision{{ID: "card_refund", Revision: 3}, {ID: "card_read", Revision: 1}}
		if err := s.SetCards(ctx, "t1", "refunds", 2, want); err != nil {
			t.Fatal(err)
		}
		vs, err := s.Versions(ctx, "t1", "refunds")
		if err != nil || len(vs) != 2 || !reflect.DeepEqual(vs[1].Cards, want) || len(vs[0].Cards) != 0 || vs[1].Note != "two" {
			t.Fatalf("Versions = %+v, %v", vs, err)
		}
		if d, err := s.GetVersion(ctx, "t1", "refunds", 2); err != nil || d.Instructions != "Version two." {
			t.Fatalf("the definition changed with its Cards: %q, %v", d.Instructions, err)
		}
		if err := s.SetCards(ctx, "t1", "refunds", 9, want); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("SetCards on no version = %v", err)
		}
	})
}

// trials checks an agent's open trial (kiff/tafs#173): one per agent, opened
// only where none is, touched and ended only by its own ID, listed across
// tenants for the sweep, and summed up on its version once ended.
func trials(t *testing.T, newStore func(t *testing.T) registry.Agents) {
	ctx := context.Background()
	at := time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)

	t.Run("OneOpenTrialPerAgent", func(t *testing.T) {
		s := newStore(t)
		first := registry.Trial{Tenant: "t1", Agent: "refunds", ID: "tr_1", N: 2, Draft: "drf_2", Started: at, Used: at}
		if err := s.OpenTrial(ctx, first); !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("OpenTrial on no agent = %v; want ErrNotFound", err)
		}
		for _, k := range [][2]string{{"t1", "refunds"}, {"t2", "refunds"}} {
			if err := s.Put(ctx, Definition(k[0], k[1])); err != nil {
				t.Fatal(err)
			}
		}
		if _, ok, err := s.Trial(ctx, "t1", "refunds"); ok || err != nil {
			t.Fatalf("Trial before any = %v, %v; want none", ok, err)
		}
		if err := s.OpenTrial(ctx, first); err != nil {
			t.Fatal(err)
		}
		// One open trial per agent: another open, even the same, is refused.
		for _, again := range []registry.Trial{first, {Tenant: "t1", Agent: "refunds", ID: "tr_x", N: 3, Draft: "drf_3", Started: at, Used: at}} {
			if err := s.OpenTrial(ctx, again); !errors.Is(err, registry.ErrTrialOpen) {
				t.Fatalf("OpenTrial over an open one = %v; want ErrTrialOpen", err)
			}
		}
		if got, ok, err := s.Trial(ctx, "t1", "refunds"); !ok || err != nil || !reflect.DeepEqual(got, first) {
			t.Fatalf("Trial = %+v, %v, %v; want %+v", got, ok, err, first)
		}
		if _, ok, _ := s.Trial(ctx, "t2", "refunds"); ok {
			t.Fatal("another tenant's agent of the same id has the trial")
		}
		// A message marks when it was used, only by its own ID.
		used := first
		used.Used = at.Add(time.Hour)
		if err := s.TouchTrial(ctx, "t1", "refunds", "tr_1", used.Used); err != nil {
			t.Fatal(err)
		}
		if err := s.TouchTrial(ctx, "t1", "refunds", "tr_other", at.Add(2*time.Hour)); !errors.Is(err, registry.ErrNoTrial) {
			t.Fatalf("TouchTrial by another ID = %v; want ErrNoTrial", err)
		}
		other := registry.Trial{Tenant: "t2", Agent: "refunds", ID: "tr_9", N: 3, Draft: "drf_9", Started: at, Used: at}
		if err := s.OpenTrial(ctx, other); err != nil {
			t.Fatal(err)
		}
		all, err := s.Trials(ctx)
		if err != nil || len(all) != 2 || !reflect.DeepEqual(all[0], used) || !reflect.DeepEqual(all[1], other) {
			t.Fatalf("Trials = %+v, %v", all, err)
		}
		// Once it ends, another may open; the old one's ID neither ends nor touches it.
		if err := s.EndTrial(ctx, "t1", "refunds", "tr_1"); err != nil {
			t.Fatal(err)
		}
		if err := s.TouchTrial(ctx, "t1", "refunds", "tr_1", at.Add(3*time.Hour)); !errors.Is(err, registry.ErrNoTrial) {
			t.Fatalf("TouchTrial of an ended one = %v; want ErrNoTrial", err)
		}
		if _, ok, _ := s.Trial(ctx, "t1", "refunds"); ok {
			t.Fatal("touching an ended trial brought it back")
		}
		second := registry.Trial{Tenant: "t1", Agent: "refunds", ID: "tr_2", N: 3, Draft: "drf_3", Started: at, Used: at}
		if err := s.OpenTrial(ctx, second); err != nil {
			t.Fatal(err)
		}
		if err := s.EndTrial(ctx, "t1", "refunds", "tr_1"); err != nil {
			t.Fatalf("EndTrial of an earlier one = %v; want nil", err)
		}
		if err := s.TouchTrial(ctx, "t1", "refunds", "tr_1", at.Add(4*time.Hour)); !errors.Is(err, registry.ErrNoTrial) {
			t.Fatalf("TouchTrial by an earlier one's ID = %v; want ErrNoTrial", err)
		}
		if got, ok, _ := s.Trial(ctx, "t1", "refunds"); !ok || got.ID != "tr_2" {
			t.Fatalf("after ending the replaced one, Trial = %+v, %v; want tr_2 open", got, ok)
		}
		if err := s.EndTrial(ctx, "t1", "refunds", "tr_2"); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Trial(ctx, "t1", "refunds"); ok || err != nil {
			t.Fatalf("Trial after EndTrial = %v, %v; want none", ok, err)
		}
		if err := s.EndTrial(ctx, "t1", "refunds", "tr_2"); err != nil {
			t.Fatalf("EndTrial with none = %v; want nil", err)
		}
		if err := s.Delete(ctx, "t2", "refunds"); err != nil {
			t.Fatal(err)
		}
		if all, err := s.Trials(ctx); err != nil || len(all) != 0 {
			t.Fatalf("Trials after Delete = %+v, %v; want none", all, err)
		}
	})

	t.Run("AVersionKeepsItsEndedTrials", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, Definition("t1", "refunds")); err != nil {
			t.Fatal(err)
		}
		v2 := Definition("t1", "refunds")
		v2.Instructions = "Version two."
		if _, err := s.PutVersion(ctx, v2, registry.Version{Note: "two"}); err != nil {
			t.Fatal(err)
		}
		want := []registry.TrialSummary{
			{Started: at, Ended: at.Add(time.Hour), Why: registry.TrialBack, Calls: 3, Held: 1},
			{Started: at.Add(2 * time.Hour), Ended: at.Add(3 * time.Hour), Why: registry.TrialInstalled, Calls: 2, Refused: 1},
		}
		for _, sum := range want {
			if err := s.AddTrialSummary(ctx, "t1", "refunds", 2, sum); err != nil {
				t.Fatal(err)
			}
		}
		vs, err := s.Versions(ctx, "t1", "refunds")
		if err != nil || len(vs) != 2 || !reflect.DeepEqual(vs[1].Trials, want) || len(vs[0].Trials) != 0 || vs[1].Note != "two" {
			t.Fatalf("Versions = %+v, %v", vs, err)
		}
		if err := s.AddTrialSummary(ctx, "t1", "refunds", 9, want[0]); !errors.Is(err, registry.ErrNoVersion) {
			t.Fatalf("AddTrialSummary on no version = %v", err)
		}
	})
}
