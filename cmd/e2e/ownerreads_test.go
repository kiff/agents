package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDraftKIFF is KIFF's draft view, its preview with picks and its confirm,
// as the harness calls them.
type fakeDraftKIFF struct {
	mu       sync.Mutex
	view     map[string]any // GET with no picks
	preview  map[string]any // GET with kind=<action>:read
	picked   []string       // the kind= values of the preview read
	confirm  map[string]any // the confirm's body
	previews int
	confirms int
}

func (f *fakeDraftKIFF) world(t *testing.T) *test {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && len(r.URL.Query()["kind"]) > 0:
			f.previews++
			f.picked = r.URL.Query()["kind"]
			_ = json.NewEncoder(w).Encode(f.preview)
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(f.view)
		default:
			f.confirms++
			f.confirm = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&f.confirm)
			_, _ = w.Write([]byte(`{"status":"confirmed","agent_id":"refunds-x"}`))
		}
	}))
	t.Cleanup(srv.Close)
	out := &redacting{w: &strings.Builder{}}
	return &test{out: out, cfg: config{log: out}, kiff: &client{Base: srv.URL, HTTP: srv.Client()}}
}

// Setup's Card as KIFF's view of the draft shows it: Stripe's describing read,
// which KIFF holds as unknown and its vendor marks read-only (a read floor);
// a read KIFF classes read already; and the refund, money, whose floor is its
// class.
func setupDraftView() map[string]any {
	return map[string]any{"version": "v3", "agent_id": "refunds-x", "cards": []any{
		map[string]any{"id": "crd_setup", "kinds_said": "sha256:shown-without-picks", "grants": []any{
			map[string]any{"action": "stripe_api_details_xen4", "kind": "irreversible", "tool_class": "irreversible", "kind_floor": "read", "kind_unknown": true},
			map[string]any{"action": "stripe_api_read_ab12", "kind": "read", "tool_class": "read", "kind_floor": "read"},
			map[string]any{"action": "create_refund", "kind": "money", "tool_class": "money", "kind_floor": "money"},
		}},
	}}
}

// Eval 49164030356: Setup's Card held Stripe's describing read closed, and the
// test owner, who never said it only reads, answered "go ahead" nine times. The
// owner now says it only reads on the draft's confirm, where KIFF's view offers
// it and nowhere else, with the digest of KIFF's preview read with exactly
// those picks, at the version confirmed.
func TestTheOwnerSaysOnlyReadsWhereKIFFOffersIt(t *testing.T) {
	f := &fakeDraftKIFF{view: setupDraftView(), preview: map[string]any{"version": "v3", "cards": []any{
		map[string]any{"id": "crd_setup", "kinds_said": "sha256:read-with-picks"},
	}}}
	tt := f.world(t)
	ctx := context.Background()
	if v, err := tt.draftVersion(ctx, "drf_setup"); err != nil || v != "v3" {
		t.Fatal(v, err)
	}
	if err := tt.confirmDraft(ctx, "drf_setup", "v3"); err != nil {
		t.Fatal(err)
	}
	// The preview is read with the one pick KIFF offers: not the read KIFF
	// classes read already, never the refund.
	if strings.Join(f.picked, ",") != "stripe_api_details_xen4:read" || f.previews != 1 {
		t.Fatalf("preview picks %v (%d previews)", f.picked, f.previews)
	}
	// No kinds: the same red as Eval 49164030356.
	kinds, _ := f.confirm["kinds"].(map[string]any)
	if !maps.Equal(kinds, map[string]any{"stripe_api_details_xen4": "read"}) {
		t.Fatalf("confirm kinds %v (body %v)", kinds, f.confirm)
	}
	// The kinds go with kinds_said, KIFF refuses them alone (400), and it's
	// the preview's with the picks, never the view's without them (KIFF
	// refuses another preview's digest).
	said, _ := f.confirm["kinds_said"].(map[string]any)
	if !maps.Equal(said, map[string]any{"crd_setup": "sha256:read-with-picks"}) {
		t.Fatalf("confirm kinds_said %v", said)
	}
	if f.confirm["version"] != "v3" || f.confirms != 1 {
		t.Fatalf("confirm %v (%d)", f.confirm, f.confirms)
	}
	if strings.Join(tt.ownerReads, ",") != "stripe_api_details_xen4" || !strings.Contains(tt.out.w.(*strings.Builder).String(), "the owner said only reads, where KIFF offered it: stripe_api_details_xen4") {
		t.Fatalf("owner reads %v, log %q", tt.ownerReads, tt.out.w.(*strings.Builder).String())
	}
}

// A draft whose view offers no read floor is confirmed as it always was: its
// version alone, and nothing more asked of KIFF. A floor above read (KIFF's
// kind_below_floor if picked), a read KIFF classes read already, or a grant
// KIFF gave no class are never picked.
func TestNoReadIsPickedWhereKIFFOffersNone(t *testing.T) {
	view := map[string]any{"version": "v3", "cards": []any{
		map[string]any{"id": "crd_taf", "grants": []any{
			map[string]any{"action": "stripe_api_details_xen4", "tool_class": "irreversible", "kind_floor": "irreversible", "kind_unknown": true},
			map[string]any{"action": "stripe_api_read_ab12", "tool_class": "read", "kind_floor": "read"},
			map[string]any{"action": "create_refund", "tool_class": "money", "kind_floor": "money"},
			map[string]any{"action": "unclassed_tool", "kind_floor": "read"},
			// A read floor on a tool KIFF marks as known: the apps don't draw it
			// "not known", so it isn't picked.
			map[string]any{"action": "known_tool", "tool_class": "irreversible", "kind_floor": "read", "kind_unknown": false},
		}},
	}}
	f := &fakeDraftKIFF{view: view}
	tt := f.world(t)
	ctx := context.Background()
	if _, err := tt.draftVersion(ctx, "drf_taf"); err != nil {
		t.Fatal(err)
	}
	if err := tt.confirmDraft(ctx, "drf_taf", "v3"); err != nil {
		t.Fatal(err)
	}
	if f.previews != 0 || len(f.confirm) != 1 || f.confirm["version"] != "v3" || len(tt.ownerReads) != 0 {
		t.Fatalf("previews %d, confirm %v, owner reads %v", f.previews, f.confirm, tt.ownerReads)
	}
	// A draft never read (no view kept) is confirmed by its version alone too.
	f.confirm = nil
	if err := tt.confirmDraft(ctx, "drf_unread", "v1"); err != nil || len(f.confirm) != 1 || f.previews != 0 {
		t.Fatalf("an unread draft: confirm %v, previews %d, err %v", f.confirm, f.previews, err)
	}
}

// The picks are confirmed only with a preview read at the version confirmed,
// and only with its digest: a preview at another version, or one with no
// kinds_said, fails the step with nothing confirmed.
func TestPicksAreConfirmedOnlyWithTheirOwnPreviewAtTheVersion(t *testing.T) {
	for name, preview := range map[string]map[string]any{
		"another version": {"version": "v4", "cards": []any{map[string]any{"id": "crd_setup", "kinds_said": "sha256:read-with-picks"}}},
		"no kinds_said":   {"version": "v3", "cards": []any{map[string]any{"id": "crd_setup"}}},
		"no cards":        {"version": "v3"},
	} {
		f := &fakeDraftKIFF{view: setupDraftView(), preview: preview}
		tt := f.world(t)
		ctx := context.Background()
		if _, err := tt.draftVersion(ctx, "drf_setup"); err != nil {
			t.Fatal(err)
		}
		if err := tt.confirmDraft(ctx, "drf_setup", "v3"); err == nil || !strings.Contains(err.Error(), "not confirmed") {
			t.Errorf("%s: %v", name, err)
		}
		if f.confirms != 0 || len(tt.draftIDs) != 0 || len(tt.ownerReads) != 0 {
			t.Errorf("%s: confirmed %d times, drafts %v, owner reads %v", name, f.confirms, tt.draftIDs, tt.ownerReads)
		}
	}
}

// Every confirm of a draft the owner approves says it only reads where KIFF
// offers it, not the setup's alone: a version's draft (confirmChecked) and the
// weekly proof's (ConfirmDraft) carry the picks and their preview's digest,
// and a trial, which KIFF refuses kinds on, carries its version alone.
func TestEveryConfirmSaysOnlyReadsWhereKIFFOffersIt(t *testing.T) {
	picked := map[string]any{"version": "v3", "cards": []any{map[string]any{"id": "crd_setup", "kinds_said": "sha256:read-with-picks"}}}
	wantKinds := map[string]any{"stripe_api_details_xen4": "read"}
	wantSaid := map[string]any{"crd_setup": "sha256:read-with-picks"}
	ctx := context.Background()

	// A version's draft: checked by tafs cloud, then confirmed with the picks.
	tt, f := checkWorld(t, map[string]any{"outcome": "ok", "version": "v3"})
	f.preview = picked
	if a, err := tt.confirmChecked(ctx, "drf_1", setupDraftView(), ""); err != nil || a.Err() != nil {
		t.Fatal(err, a.Err())
	}
	kinds, _ := f.confirm["kinds"].(map[string]any)
	said, _ := f.confirm["kinds_said"].(map[string]any)
	if !maps.Equal(kinds, wantKinds) || !maps.Equal(said, wantSaid) || strings.Join(f.picked, ",") != "stripe_api_details_xen4:read" {
		t.Fatalf("a version's confirm: %v, picked %v", f.confirm, f.picked)
	}
	if strings.Join(tt.ownerReads, ",") != "stripe_api_details_xen4" {
		t.Fatalf("owner reads %v", tt.ownerReads)
	}
	// A trial: its version alone, and no preview read for picks.
	f.confirm, f.picked = nil, nil
	if a, err := tt.confirmChecked(ctx, "drf_1", setupDraftView(), "trial"); err != nil || a.Err() != nil {
		t.Fatal(err, a.Err())
	}
	if _, ok := f.confirm["kinds"]; ok || f.confirm["as"] != "trial" || f.picked != nil || len(tt.ownerReads) != 1 {
		t.Fatalf("a trial's confirm: %v, picked %v, owner reads %v", f.confirm, f.picked, tt.ownerReads)
	}

	// The weekly proof's confirm, at the version its phone read.
	w := &fakeDraftKIFF{view: setupDraftView(), preview: picked}
	wt := w.world(t)
	phone := liveWeeklyPhone{t: wt}
	if v, err := phone.DraftVersion(ctx, "drf_weekly"); err != nil || v != "v3" {
		t.Fatal(v, err)
	}
	if err := phone.ConfirmDraft(ctx, "drf_weekly", "v3"); err != nil {
		t.Fatal(err)
	}
	kinds, _ = w.confirm["kinds"].(map[string]any)
	said, _ = w.confirm["kinds_said"].(map[string]any)
	if !maps.Equal(kinds, wantKinds) || !maps.Equal(said, wantSaid) || w.confirms != 1 {
		t.Fatalf("the weekly proof's confirm: %v (%d)", w.confirm, w.confirms)
	}
}
