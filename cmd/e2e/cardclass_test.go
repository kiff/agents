package main

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// evalCardView is the Eval account's close_dispute Card as KIFF's Card list
// shows it (GET /v1/me/mandates: kiff/cloud handlers list, mandateView,
// grantsView, aggregatesView, withDraftID, withUnits, withTitles,
// withInForceLines and counted), with the terms read from KIFF on 7 Dec:
// closes up to 10,000 of the amount each and 1,000,000 a calendar day in
// effects, refused over a limit, nothing opened. The holder's id, the draft
// id and the words are stand-ins.
const evalCardView = `{
  "id": "chargebacks-eval-close-dispute-2",
  "subject": "agt_evalHolder0000000000",
  "subjects": ["agt_evalHolder0000000000"],
  "domain": "gateway",
  "environment": "",
  "grants": [{"action": "close_dispute", "entity_states": null, "title": "Close a dispute",
    "per_action_max": [{"quantity": "sum(amount)", "quantity_of": "amount", "max": 10000, "unit": "EUR", "scale": 2}]}],
  "aggregates": [{"quantity": "sum(amount)", "quantity_of": "amount", "limit": 1000000, "window": "calendar_day",
    "measure": "effects", "room_grants": null, "unit": "EUR", "scale": 2}],
  "active": true,
  "location": "",
  "on_exceed": "refuse",
  "hold_expiry_seconds": 86400,
  "title": "Disputes",
  "draft_id": "drf_eval0000",
  "lines": ["Close a dispute: up to €100.00 each", "At most €10,000.00 a day"],
  "counted": [{"tool": "close_dispute", "lines": ["counts the dispute's amount"]}]
}`

// otherCardView is a Card beside it that the revision never touches.
const otherCardView = `{
  "id": "chargebacks-eval-update-dispute-1",
  "subject": "agt_evalHolder0000000000",
  "subjects": ["agt_evalHolder0000000000"],
  "domain": "gateway", "environment": "",
  "grants": [{"action": "update_dispute", "entity_states": null}],
  "aggregates": [], "active": true, "location": "", "on_exceed": "refuse", "hold_expiry_seconds": 86400
}`

// fakeKIFF answers the calls -card-class makes, as KIFF answers them: the
// session's approval mode, the Card list, the preview (KIFF's previewDraft
// keys: agent_id, label, card_title, cards with revises and current,
// openings_digest, contract_digest, revision) and the submit, which a
// critically signed session's widening confirms at once.
type fakeKIFF struct {
	mu       sync.Mutex
	mode     string
	cards    []map[string]any
	previews int
	submits  []map[string]any
	// preview, when set, replaces the preview's cards (a KIFF that answers
	// with another revision than the one asked).
	preview []any
	// status is what a submit answers; "" confirms it.
	status string
	// keep leaves the Card list as it was after a submit.
	keep bool
	// confirmed, when set, changes the Card KIFF keeps at a confirm (a key
	// KIFF fills in itself).
	confirmed func(card map[string]any)
	// posts counts every POST, whatever its path; calls every request.
	posts, calls int
}

func newFakeKIFF(t *testing.T, views ...string) *fakeKIFF {
	t.Helper()
	k := &fakeKIFF{mode: "device_key"}
	for _, v := range views {
		var c map[string]any
		if err := json.Unmarshal([]byte(v), &c); err != nil {
			t.Fatal(err)
		}
		k.cards = append(k.cards, c)
	}
	return k
}

// digestOf stands in for KIFF's openings digest: the same Cards give the
// same digest, and any change gives another.
func (k *fakeKIFF) digestOf(cards any) string {
	b, _ := json.Marshal(cards)
	h := fnv.New64a()
	_, _ = h.Write(b)
	return fmt.Sprintf("od1:%016x", h.Sum64())
}

func (k *fakeKIFF) server(t *testing.T) *testaccount.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.mu.Lock()
		defer k.mu.Unlock()
		read := func() map[string]any {
			var in map[string]any
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &in)
			return in
		}
		k.calls++
		if r.Method == http.MethodPost {
			k.posts++
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": "01test", "device_session": true, "approval_mode": k.mode,
				"capabilities": []string{"cards.manage", "keys.manage"}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me/mandates":
			_ = json.NewEncoder(w).Encode(map[string]any{"mandates": k.cards})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/me/agent-drafts/preview":
			k.previews++
			in := read()
			cards := []any{}
			for _, c := range asList(in["cards"]) {
				shown := map[string]any{"id": c["id"], "grants": c["grants"], "aggregates": c["aggregates"],
					"lines": []string{"May close a dispute", "Opens: actions that can't be undone"}}
				for _, cur := range k.cards {
					if cur["id"] == c["id"] {
						shown["revises"], shown["current"] = cur["id"], cur
					}
				}
				cards = append(cards, shown)
			}
			if k.preview != nil {
				cards = k.preview
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"agent_id": in["agent_id"], "label": in["label"], "card_title": "chargebacks-eval",
				"cards": cards, "openings_digest": k.digestOf(in["cards"]), "contract_digest": "cd1:contract", "revision": true})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/me/agent-drafts":
			in := read()
			k.submits = append(k.submits, in)
			if in["openings_digest"] != k.digestOf(in["cards"]) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"read_again"}`))
				return
			}
			status := k.status
			if status == "" {
				status = "confirmed"
				if !k.keep {
					for i, cur := range k.cards {
						for _, c := range asList(in["cards"]) {
							if cur["id"] == c["id"] {
								next := asJSON(c).(map[string]any)
								next["subjects"], next["active"], next["hold_expiry_seconds"] = cur["subjects"], true, cur["hold_expiry_seconds"]
								if k.confirmed != nil {
									k.confirmed(next)
								}
								k.cards[i] = next
							}
						}
					}
				}
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "drf_1", "agent_id": in["agent_id"], "status": status, "version": "v1"})
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	return &testaccount.Client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}
}

var closeOnly = countTotal{}

// Step 1 previews the Card with exactly one opening added and submits
// nothing; step 2, with step 1's digest, submits that and reads it back. The
// public log never names the holder's whole id.
func TestCardClassPreviewsThenSubmitsOneOpening(t *testing.T) {
	k := newFakeKIFF(t, evalCardView, otherCardView)
	kiffc := k.server(t)
	ctx := context.Background()

	var out strings.Builder
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible", closeOnly, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	if k.previews != 1 || len(k.submits) != 0 {
		t.Fatalf("step 1: %d previews, %d submits; want 1 and 0", k.previews, len(k.submits))
	}
	log := out.String()
	for _, want := range []string{`approval_mode: "device_key"`, `"revises": "chargebacks-eval-close-dispute-2"`, "openings_digest: od1:", "nothing submitted"} {
		if !strings.Contains(log, want) {
			t.Fatalf("step 1's log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "agt_evalHolder0000000000") {
		t.Fatalf("the public log names the holder's whole id:\n%s", log)
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(log, "openings_digest: ", 2)[1], "\n", 2)[0])

	out.Reset()
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible", closeOnly, digest, "cd1:contract", &out); err != nil {
		t.Fatalf("step 2: %v\n%s", err, out.String())
	}
	if len(k.submits) != 1 {
		t.Fatalf("step 2 sent %d submits; want 1", len(k.submits))
	}
	sent := k.submits[0]
	if sent["openings_digest"] != digest || sent["contract_digest"] != "cd1:contract" || sent["agent_id"] != "agt_evalHolder0000000000" {
		t.Fatalf("step 2's submit: %v", sent)
	}
	// The body is the Card as a draft takes it, plus the one opening: nothing KIFF's view adds.
	want := asJSON(map[string]any{
		"id": "chargebacks-eval-close-dispute-2", "subject": "agt_evalHolder0000000000", "domain": "gateway", "environment": "",
		"location": "", "on_exceed": "refuse",
		"grants": []any{map[string]any{"action": "close_dispute", "entity_states": nil,
			"per_action_max": []any{map[string]any{"quantity": "sum(amount)", "max": 10000}},
			"opens":          []any{map[string]any{"class": "irreversible"}}}},
		"aggregates": []any{map[string]any{"quantity": "sum(amount)", "limit": 1000000, "window": "calendar_day", "measure": "effects"}},
	})
	if got := asList(sent["cards"]); len(got) != 1 || !reflect.DeepEqual(asJSON(got[0]), want) {
		b, _ := json.MarshalIndent(sent["cards"], "", " ")
		t.Fatalf("the submitted Card:\n%s", b)
	}
	if !strings.Contains(out.String(), "confirmed: Card chargebacks-eval-close-dispute-2 now opens \"irreversible\" on close_dispute") {
		t.Fatalf("step 2's log:\n%s", out.String())
	}
	if other := k.cards[1]; other["id"] != "chargebacks-eval-update-dispute-1" || other["grants"].([]any)[0].(map[string]any)["opens"] != nil {
		t.Fatalf("the Card beside it changed: %v", other)
	}
}

// The count total KIFF needs before it stops asking on each opened call is
// added only when asked, beside the opening, and never on a Card that
// already counts its calls.
func TestCardClassAddsACountTotalOnlyWhenAsked(t *testing.T) {
	k := newFakeKIFF(t, evalCardView)
	kiffc := k.server(t)
	ctx := context.Background()
	daily := countTotal{Limit: 10, Window: "calendar_day"}

	var out strings.Builder
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible", daily, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible", daily, digest, "cd1:contract", &out); err != nil {
		t.Fatalf("step 2: %v\n%s", err, out.String())
	}
	aggs := asList(asList(k.submits[0]["cards"])[0]["aggregates"])
	if len(aggs) != 2 || !reflect.DeepEqual(asJSON(aggs[1]), asJSON(map[string]any{"quantity": "count", "limit": 10, "window": "calendar_day"})) {
		t.Fatalf("the Card's limits after: %v", aggs)
	}
	// Now it counts its calls: another count total is refused, and so is the opening again.
	n := len(k.submits)
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "delete", daily, "", "", &out); err == nil || !strings.Contains(err.Error(), "already has a count total") {
		t.Fatalf("a second count total: %v", err)
	}
	if err := cardClass(ctx, kiffc, "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible", closeOnly, "", "", &out); err == nil || !strings.Contains(err.Error(), "already opens") {
		t.Fatalf("the opening again: %v", err)
	}
	if len(k.submits) != n {
		t.Fatal("a refused revision was submitted")
	}
}

// Every refusal sends nothing: a session whose signature can't confirm a
// widening, a Card the copy doesn't know whole, one not held by one agent or
// not in force, a grant missing or doubled, a digest not step 1's, a preview
// of another revision, a submit left waiting, and a read-back that differs.
func TestCardClassRefusesAndSendsNothing(t *testing.T) {
	ctx := context.Background()
	const card, action, class = "chargebacks-eval-close-dispute-2", "close_dispute", "irreversible"
	edit := func(view string, f func(c map[string]any)) string {
		var c map[string]any
		_ = json.Unmarshal([]byte(view), &c)
		f(c)
		b, _ := json.Marshal(c)
		return string(b)
	}
	for _, c := range []struct {
		name      string
		views     []string
		setup     func(k *fakeKIFF)
		card      string
		count     countTotal
		digest    string
		contract  string
		says      string
		previewed bool
	}{
		{name: "a view-only session", setup: func(k *fakeKIFF) { k.mode = "view" }, says: "can't sign a widening"},
		{name: "a passkey session", setup: func(k *fakeKIFF) { k.mode = "passkey" }, says: "can't sign a widening"},
		{name: "a session with no approval mode", setup: func(k *fakeKIFF) { k.mode = "" }, says: "can't sign a widening"},
		{name: "no such Card", card: "chargebacks-eval-close-dispute-9", says: "has 0 Cards"},
		{name: "a Card held by two", views: []string{edit(evalCardView, func(c map[string]any) {
			c["subjects"] = []any{"agt_evalHolder0000000000", "agt_other00000000"}
		})}, says: "isn't held by one agent"},
		{name: "a Card not in force", views: []string{edit(evalCardView, func(c map[string]any) { c["active"] = false })}, says: "isn't in force"},
		{name: "a Card key the copy doesn't know", views: []string{edit(evalCardView, func(c map[string]any) { c["spend_cap"] = 5 })}, says: `"spend_cap"`},
		{name: "a grant key the copy doesn't know", views: []string{edit(evalCardView, func(c map[string]any) {
			c["grants"].([]any)[0].(map[string]any)["schedule"] = "weekdays"
		})}, says: `"schedule"`},
		{name: "KIFF's own safety ceiling", views: []string{edit(evalCardView, func(c map[string]any) {
			c["aggregates"] = append(c["aggregates"].([]any), map[string]any{"quantity": "count", "limit": 50, "window": "calendar_day", "origin": "kiff"})
		})}, says: "safety ceiling"},
		{name: "no grant for the action", views: []string{edit(evalCardView, func(c map[string]any) {
			c["grants"].([]any)[0].(map[string]any)["action"] = "list_disputes"
		})}, says: "has 0 grants for close_dispute"},
		{name: "two grants for the action", views: []string{edit(evalCardView, func(c map[string]any) {
			c["grants"] = append(c["grants"].([]any), map[string]any{"action": "close_dispute", "entity_states": nil})
		})}, says: "has 2 grants for close_dispute"},
		{name: "a count without its window", count: countTotal{Limit: 10}, says: "go together"},
		{name: "a count too large", count: countTotal{Limit: 5000, Window: "calendar_day"}, says: "go together"},
		{name: "a digest not step 1's", digest: "od1:00000000", says: "isn't step 1's", previewed: true},
		{name: "a digest without its contract", contract: "-", says: "takes both"},
		{name: "a preview of two Cards", setup: func(k *fakeKIFF) {
			k.preview = []any{map[string]any{"revises": card}, map[string]any{"revises": nil}}
		}, says: "alone: 2 Cards", previewed: true},
		{name: "a preview revising another Card", setup: func(k *fakeKIFF) {
			k.preview = []any{map[string]any{"revises": "chargebacks-eval-update-dispute-1"}}
		}, says: "alone: 1 Cards", previewed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			views := c.views
			if views == nil {
				views = []string{evalCardView}
			}
			k := newFakeKIFF(t, views...)
			if c.setup != nil {
				c.setup(k)
			}
			kiffc := k.server(t)
			id := cmp.Or(c.card, card)
			digest := c.digest
			if digest == "" {
				digest = "od1:whatever1"
			}
			var out strings.Builder
			contract := cmp.Or(c.contract, "cd1:contract")
			if contract == "-" {
				contract = ""
			}
			err := cardClass(ctx, kiffc, id, action, class, c.count, digest, contract, &out)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("want %q, got %v\n%s", c.says, err, out.String())
			}
			if len(k.submits) != 0 || (k.previews > 0) != c.previewed {
				t.Fatalf("%d submits and %d previews sent", len(k.submits), k.previews)
			}
			if strings.Contains(err.Error()+out.String(), "agt_evalHolder0000000000") {
				t.Fatalf("the public log names the holder's whole id: %v\n%s", err, out.String())
			}
		})
	}

	// A submit KIFF leaves waiting, and a Card in force that isn't the one
	// previewed, both fail loudly after the submit.
	for _, c := range []struct {
		name  string
		setup func(k *fakeKIFF)
		says  string
	}{
		{"a revision left waiting", func(k *fakeKIFF) { k.status = "draft" }, "not confirmed"},
		{"a read-back that differs", func(k *fakeKIFF) { k.keep = true }, "isn't the one previewed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := newFakeKIFF(t, evalCardView)
			c.setup(k)
			kiffc := k.server(t)
			var out strings.Builder
			if err := cardClass(ctx, kiffc, card, action, class, closeOnly, "", "", &out); err != nil {
				t.Fatal(err)
			}
			digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
			if err := cardClass(ctx, kiffc, card, action, class, closeOnly, digest, "cd1:contract", &out); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("want %q, got %v", c.says, err)
			}
		})
	}
}

// Step 2 is bound to step 1's contract digest as well as its openings: a
// Card whose terms changed between the two dispatches isn't submitted.
func TestCardClassStepTwoTakesStepOnesContract(t *testing.T) {
	ctx := context.Background()
	k := newFakeKIFF(t, evalCardView)
	kiffc := k.server(t)
	var out strings.Builder
	if err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, closeOnly, "", "", &out); err != nil {
		t.Fatal(err)
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	if !strings.Contains(out.String(), "contract_digest: cd1:contract") {
		t.Fatalf("step 1 doesn't print the contract digest:\n%s", out.String())
	}
	err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, closeOnly, digest, "cd1:another", &out)
	if err == nil || !strings.Contains(err.Error(), "contract digest isn't step 1's") || len(k.submits) != 0 {
		t.Fatalf("a contract digest not step 1's: %v, %d submits", err, len(k.submits))
	}
}

// -card-class revises only the Card, action and class the yes was asked
// for, with no count total or the one named: anything else stops before the
// session is read.
func TestCardClassRevisesOnlyTheEvalCard(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		card, action, class string
		count               countTotal
	}{
		"another Card":                           {"chargebacks-eval-update-dispute-1", evalAction, evalClass, countTotal{}},
		"another action":                         {evalCard, "refund_charge", evalClass, countTotal{}},
		"another class":                          {evalCard, evalAction, "delete", countTotal{}},
		"another count":                          {evalCard, evalAction, evalClass, countTotal{Limit: 21, Window: "calendar_day"}},
		"another window":                         {evalCard, evalAction, evalClass, countTotal{Limit: 20, Window: "calendar_month"}},
		"update_dispute without its count total": {"chargebacks-eval-update-dispute-2", "update_dispute", evalClass, countTotal{}},
		"update_dispute with another count":      {"chargebacks-eval-update-dispute-2", "update_dispute", evalClass, countTotal{Limit: 21, Window: "calendar_day"}},
		"update_dispute on the close Card":       {evalCard, "update_dispute", evalClass, evalCount},
		"close_dispute on the update Card":       {"chargebacks-eval-update-dispute-2", evalAction, evalClass, evalCount},
		"update_dispute with another class":      {"chargebacks-eval-update-dispute-2", "update_dispute", "delete", evalCount},
	} {
		var out strings.Builder
		err := runCardClass(ctx, "http://127.0.0.1:1", config{}, c.card, c.action, c.class, c.count, "", "", false, &out)
		if err == nil || !strings.Contains(err.Error(), "revises only Card") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The named ones go on to the session, which this config hasn't got.
	for _, count := range []countTotal{{}, evalCount} {
		err := runCardClass(ctx, "http://127.0.0.1:1", config{}, evalCard, evalAction, evalClass, count, "", "", false, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "are required") {
			t.Errorf("the Eval Card, count %v: %v", count, err)
		}
	}
	err := runCardClass(ctx, "http://127.0.0.1:1", config{}, "chargebacks-eval-update-dispute-2", "update_dispute", evalClass, evalCount, "", "", false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "are required") {
		t.Errorf("the update_dispute Card with its count total: %v", err)
	}
}

// The check behind every revision: one opening added, and the count total
// when asked, or it refuses. Any other change to the Card is caught.
func TestOnlyOpeningAddedCatchesAnyOtherChange(t *testing.T) {
	var before map[string]any
	_ = json.Unmarshal([]byte(evalCardView), &before)
	before, err := draftOfCard(before)
	if err != nil {
		t.Fatal(err)
	}
	after, err := withOpening(before, "close_dispute", "irreversible", closeOnly)
	if err != nil || onlyOpeningAdded(before, after, "close_dispute", "irreversible", closeOnly) != nil {
		t.Fatalf("the one opening: %v", err)
	}
	for name, change := range map[string]func(c map[string]any){
		"a second opening": func(c map[string]any) {
			g := c["grants"].([]any)[0].(map[string]any)
			g["opens"] = append(g["opens"].([]any), map[string]any{"class": "money"})
		},
		"an opening with an argument": func(c map[string]any) {
			g := c["grants"].([]any)[0].(map[string]any)
			g["opens"] = []any{map[string]any{"class": "irreversible", "argument": "dispute", "value": "dp_1"}}
		},
		"a higher per-call limit": func(c map[string]any) {
			c["grants"].([]any)[0].(map[string]any)["per_action_max"].([]any)[0].(map[string]any)["max"] = 20000.0
		},
		"a higher daily total": func(c map[string]any) { c["aggregates"].([]any)[0].(map[string]any)["limit"] = 2000000.0 },
		"a wider window":       func(c map[string]any) { c["aggregates"].([]any)[0].(map[string]any)["window"] = "calendar_month" },
		"a new grant": func(c map[string]any) {
			c["grants"] = append(c["grants"].([]any), map[string]any{"action": "update_dispute"})
		},
		"a resource scope dropped": func(c map[string]any) {
			c["grants"].([]any)[0].(map[string]any)["resources"] = map[string]any{"parameter": "dispute", "values": []any{"*"}}
		},
		"over a limit held, not refused": func(c map[string]any) { c["on_exceed"] = "hold" },
		"another holder":                 func(c map[string]any) { c["subject"] = "agt_other00000000" },
		"an end date dropped":            func(c map[string]any) { c["valid_until"] = "2027-01-01T00:00:00Z" },
	} {
		next := asJSON(after).(map[string]any)
		change(next)
		if onlyOpeningAdded(before, next, "close_dispute", "irreversible", closeOnly) == nil {
			t.Errorf("%s: not caught", name)
		}
	}
	// A count total other than the one asked is caught too.
	daily := countTotal{Limit: 10, Window: "calendar_day"}
	counted, err := withOpening(before, "close_dispute", "irreversible", daily)
	if err != nil || onlyOpeningAdded(before, counted, "close_dispute", "irreversible", daily) != nil {
		t.Fatalf("the opening with its count total: %v", err)
	}
	if onlyOpeningAdded(before, counted, "close_dispute", "irreversible", countTotal{Limit: 100, Window: "calendar_day"}) == nil {
		t.Error("a count total of 10 read as the 100 asked")
	}
	if onlyOpeningAdded(before, counted, "close_dispute", "irreversible", closeOnly) == nil {
		t.Error("a count total no one asked for: not caught")
	}
}

// evalCardViewLive is the Eval account's close_dispute Card as KIFF's Card
// list showed it on 8 Dec, copied from step 1's log (the preview's
// "current"): quantity_of as KIFF's object, USD, Europe/Paris, a 600-second
// hold, domain_id. The holder's id is a stand-in.
const evalCardViewLive = `{
  "active": true,
  "aggregates": [{"limit": 1000000, "measure": "effects", "quantity": "sum(amount)",
    "quantity_of": {"kind": "sum", "parameter": "amount"}, "room_grants": null, "scale": 2, "unit": "USD", "window": "calendar_day"}],
  "domain": "gateway",
  "domain_id": "gateway",
  "environment": "",
  "grants": [{"action": "close_dispute", "entity_states": null,
    "per_action_max": [{"max": 10000, "quantity": "sum(amount)", "quantity_of": {"kind": "sum", "parameter": "amount"}, "scale": 2, "unit": "USD"}],
    "title": "Close dispute"}],
  "hold_expiry_seconds": 600,
  "id": "chargebacks-eval-close-dispute-2",
  "lines": ["Close dispute: up to $100 each", "$10,000 in total a day"],
  "location": "Europe/Paris",
  "on_exceed": "refuse",
  "subject": "agt_evalHolder0000000000",
  "subjects": ["agt_evalHolder0000000000"]
}`

// When the Card KIFF keeps after a confirm isn't the one previewed, step 2
// names each key that differs, both values beside it, and the holder only
// by its first characters.
func TestCardClassStepTwoNamesWhatDiffers(t *testing.T) {
	k := newFakeKIFF(t, evalCardViewLive)
	k.confirmed = func(card map[string]any) {
		card["valid_from"] = "2026-12-08T02:27:00Z"
		aggs, _ := card["aggregates"].([]any)
		aggs[len(aggs)-1].(map[string]any)["measure"] = "calls"
	}
	kiffc := k.server(t)
	ctx := context.Background()
	var out strings.Builder
	if err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, evalCount, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	out.Reset()
	err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, evalCount, digest, "cd1:contract", &out)
	if err == nil || !strings.Contains(err.Error(), "isn't the one previewed") {
		t.Fatalf("step 2: %v\n%s", err, out.String())
	}
	log := out.String()
	for _, want := range []string{
		`card.valid_from: previewed absent, in force "2026-12-08T02:27:00Z"`,
		`card.aggregates[1].measure: previewed "attempts", in force "calls"`,
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("step 2's log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "card.grants") || strings.Contains(log, "agt_evalHolder0000000000") {
		t.Fatalf("step 2's diff names a key that's the same, or the holder's whole id:\n%s", log)
	}
}

// -readback reads the Card in force and prints it, its words and hold, and
// sends nothing: no preview, no submit, no POST at all.
func TestCardClassReadBackSendsNothing(t *testing.T) {
	k := newFakeKIFF(t, evalCardViewLive, otherCardView)
	c := k.cards[0]
	c["grants"].([]any)[0].(map[string]any)["opens"] = []any{map[string]any{"class": "irreversible"}}
	c["aggregates"] = append(c["aggregates"].([]any), map[string]any{"quantity": "count", "quantity_of": map[string]any{"kind": "count"}, "limit": 20, "window": "calendar_day"})
	c["lines"] = []any{"Close dispute: up to $100 each", "May do what can't be undone", "$10,000 in total a day", "20 calls a day"}
	kiffc := k.server(t)
	var out strings.Builder
	if err := cardClassReadBack(context.Background(), kiffc, evalCard, evalAction, evalClass, evalCount, &out); err != nil {
		t.Fatalf("read-back: %v\n%s", err, out.String())
	}
	if k.posts != 0 || k.previews != 0 || len(k.submits) != 0 {
		t.Fatalf("the read-back sent %d POSTs", k.posts)
	}
	log := out.String()
	for _, want := range []string{`"20 calls a day"`, `"hold_expiry_seconds": 600`, `"class": "irreversible"`, "its count total: 20 calls a calendar_day",
		`opens "irreversible" on close_dispute: true; has a count total: true`, "nothing sent"} {
		if !strings.Contains(log, want) {
			t.Fatalf("the read-back's log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "agt_evalHolder0000000000") {
		t.Fatalf("the public log names the holder's whole id:\n%s", log)
	}
}

// A read-back also prints the holder's other Cards, by id and terms, so the
// Card behind a hold the Eval saw is read in the same dispatch; a Card held
// by another agent isn't printed.
func TestCardClassReadBackShowsTheHoldersOtherCards(t *testing.T) {
	k := newFakeKIFF(t, evalCardViewLive, otherCardView, strings.Replace(otherCardView, "chargebacks-eval-update-dispute-1", "someone-elses-card", 1))
	k.cards[2]["subject"] = "agt_someoneElse000000000"
	k.cards[1]["grants"].([]any)[0].(map[string]any)["per_action_max"] = []any{map[string]any{"quantity": "sum(amount)", "max": 5000}}
	kiffc := k.server(t)
	var out strings.Builder
	if err := cardClassReadBack(context.Background(), kiffc, evalCard, evalAction, evalClass, evalCount, &out); err != nil {
		t.Fatalf("read-back: %v\n%s", err, out.String())
	}
	if k.posts != 0 || k.previews != 0 || len(k.submits) != 0 {
		t.Fatalf("the read-back sent %d POSTs", k.posts)
	}
	log := out.String()
	for _, want := range []string{`"id": "chargebacks-eval-update-dispute-1"`, `"action": "update_dispute"`, `"max": 5000`, "other Cards held by taf ", ": 1\n"} {
		if !strings.Contains(log, want) {
			t.Fatalf("the read-back's log lacks %q:\n%s", want, log)
		}
	}
	for _, bad := range []string{"someone-elses-card", "agt_evalHolder0000000000", "agt_someoneElse000000000"} {
		if strings.Contains(log, bad) {
			t.Fatalf("the read-back's log shows %q:\n%s", bad, log)
		}
	}
}

// phoneKeyB64 is a phone key as E2E_PHONE_KEY carries it: base64 PKCS#8.
func phoneKeyB64(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// A dispatch with readback, through runCardClass as main calls it, reads the
// Card and sends nothing: the flag isn't lost on the way to the read-back.
func TestRunCardClassReadBackSendsNothing(t *testing.T) {
	k := newFakeKIFF(t, evalCardViewLive)
	base := k.server(t).Base
	var out strings.Builder
	cfg := config{session: "session", phone: phoneKeyB64(t)}
	if err := runCardClass(context.Background(), base, cfg, evalCard, evalAction, evalClass, evalCount, "", "", true, &out); err != nil {
		t.Fatalf("read-back: %v\n%s", err, out.String())
	}
	if k.posts != 0 || k.previews != 0 || len(k.submits) != 0 {
		t.Fatalf("a read-back dispatch sent %d POSTs:\n%s", k.posts, out.String())
	}
	if !strings.Contains(out.String(), "read-back (nothing previewed or submitted)") || !strings.Contains(out.String(), "nothing sent") {
		t.Fatalf("a read-back dispatch didn't read back:\n%s", out.String())
	}
}

// A read-back with a digest or contract is refused before anything is read
// or sent, with a key that parses and a KIFF that would answer.
func TestCardClassReadBackTakesNoDigest(t *testing.T) {
	for name, dc := range map[string][2]string{"digest": {"sha256:abcdefgh", ""}, "contract": {"", "abcdefgh"}, "both": {"sha256:abcdefgh", "abcdefgh"}} {
		k := newFakeKIFF(t, evalCardViewLive)
		base := k.server(t).Base
		cfg := config{session: "session", phone: phoneKeyB64(t)}
		err := runCardClass(context.Background(), base, cfg, evalCard, evalAction, evalClass, evalCount, dc[0], dc[1], true, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "takes no -digest or -contract") {
			t.Fatalf("%s: %v", name, err)
		}
		if k.posts != 0 || k.calls != 0 {
			t.Fatalf("%s: a refused read-back made %d calls", name, k.calls)
		}
	}
}

func TestJSONDiffNamesEachKey(t *testing.T) {
	want := asJSON(map[string]any{"a": 1, "b": []any{1, 2}, "c": map[string]any{"d": "x"}})
	got := asJSON(map[string]any{"a": 1, "b": []any{1, 3, 4}, "c": map[string]any{"d": "y", "e": true}})
	d := strings.Join(jsonDiff("card", want, got), "\n")
	wantLines := "card.b[1]: previewed 2, in force 3\ncard.b[2]: previewed absent, in force 4\ncard.c.d: previewed \"x\", in force \"y\"\ncard.c.e: previewed absent, in force true"
	if d != wantLines {
		t.Fatalf("jsonDiff:\n%s", d)
	}
	if jsonDiff("card", want, want) != nil {
		t.Fatal("jsonDiff of the same values isn't empty")
	}
}

// KIFF stores a count total's default measure ("attempts") at a confirm, as
// the read-back of 8 Dec showed: step 2 takes that as the term it previewed,
// and still names any other measure.
func TestCardClassStepTwoTakesKIFFsDefaultMeasure(t *testing.T) {
	for name, c := range map[string]struct {
		measure string
		ok      bool
	}{"attempts, KIFF's default": {"attempts", true}, "effects, another term": {"effects", false}} {
		k := newFakeKIFF(t, evalCardViewLive)
		k.confirmed = func(card map[string]any) {
			aggs, _ := card["aggregates"].([]any)
			aggs[len(aggs)-1].(map[string]any)["measure"] = c.measure
		}
		kiffc := k.server(t)
		ctx := context.Background()
		var out strings.Builder
		if err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, evalCount, "", "", &out); err != nil {
			t.Fatalf("%s, step 1: %v\n%s", name, err, out.String())
		}
		digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
		out.Reset()
		err := cardClass(ctx, kiffc, evalCard, evalAction, evalClass, evalCount, digest, "cd1:contract", &out)
		if c.ok && err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out.String())
		}
		if !c.ok && (err == nil || !strings.Contains(out.String(), `card.aggregates[1].measure: previewed "attempts", in force "effects"`)) {
			t.Fatalf("%s: %v\n%s", name, err, out.String())
		}
	}
}

// -card-class on a session KIFF holds to its approval key, with no
// E2E_APPROVAL_KEY: it stops after reading the session, before any signed
// call, since KIFF takes the revision's submit only from the approval key.
func TestCardClassStopsOnAHeldSessionWithNoApprovalKey(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/v1/me" {
			_, _ = w.Write([]byte(`{"tenant_id":"tnt_e2e","approval_mode":"key"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	cfg := config{session: "tok", phone: base64.StdEncoding.EncodeToString(der)}
	err = runCardClass(context.Background(), srv.URL, cfg, evalCard, evalAction, evalClass, evalCount, "", "", false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "E2E_APPROVAL_KEY") {
		t.Fatalf("not stopped for the approval key: %v", err)
	}
	if len(calls) != 1 || calls[0] != "GET /v1/me" {
		t.Fatalf("calls %q, want the session read alone", calls)
	}
}
