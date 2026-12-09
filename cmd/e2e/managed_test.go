package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Eval 47828991686 (7 Dec): 6 of 12 connect runs broke with "the sign-in ended
// at 200", every one on a real app's managed sign-in (Google Sheets, Zendesk,
// Shopify), whose page is the provider's, where only a person signs in. The
// owner now declines such a sign-in in words, as an owner without that app
// would, and Coach is asked for another way; the Eval's own fake connector,
// a key, a connected or signed-in grant, and a run where a person signs in
// are left as they were.
func TestTheOwnerDeclinesARealAppsManagedSignIn(t *testing.T) {
	grants := `{"grants":[
		{"id":"g_sheets","status":"pending","request":{"kind":"provider","connector":{"provider":"composio","toolkit":"googlesheets","title":"Google Sheets"}}},
		{"id":"g_untitled","status":"pending","request":{"kind":"provider","connector":{"provider":"composio","toolkit":"zendesk"}}},
		{"id":"g_fake","status":"pending","request":{"kind":"provider","connector":{"provider":"evalconnect","toolkit":"desk","title":"Desk"}}},
		{"id":"g_key","status":"pending","request":{"kind":"api_key"}},
		{"id":"g_done","status":"connected","request":{"kind":"provider","connector":{"provider":"composio","title":"Shopify"}}},
		{"id":"g_held","status":"pending","signed_in":true,"request":{"kind":"provider","connector":{"provider":"composio","title":"Shopify"}}}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/accounts/t1/grants" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(grants))
	}))
	defer srv.Close()
	tt := &test{tenant: "t1", out: &redacting{w: io.Discard, ci: true}, cfg: config{log: io.Discard},
		phone: &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"}}
	ctx := context.Background()

	words := tt.ownerWords(ctx, component{Type: "approval", ID: "c1", Grant: "g_sheets"})
	if !strings.Contains(words, "I don't use Google Sheets") || !strings.Contains(words, "another way") {
		t.Fatalf("the owner's answer: %q", words)
	}
	if w := tt.ownerWords(ctx, component{Type: "sign_in", ID: "c2", Grant: "g_untitled"}); !strings.Contains(w, "I don't use zendesk") {
		t.Fatalf("an app with no title is named by its toolkit: %q", w)
	}
	for _, g := range []string{"g_fake", "g_key", "g_done", "g_held", "g_missing"} {
		if w := tt.ownerWords(ctx, component{Type: "approval", ID: "c3", Grant: g}); w != "" {
			t.Fatalf("%s was declined: %q", g, w)
		}
	}
	if w := tt.ownerWords(ctx, component{Type: "result", ID: "c4", Grant: "g_sheets"}); w != "" {
		t.Fatalf("a card that isn't an approval was answered: %q", w)
	}
	if got := managedLine(tt.managedOffers); got != "setup managed sign-ins offered and declined: 2 (Google Sheets, zendesk)" {
		t.Fatalf("the public line: %q", got)
	}
	if got := managedLine(nil); got != "setup managed sign-ins offered and declined: 0" {
		t.Fatalf("none: %q", got)
	}
	// A run where a person signs in (the Stripe run) declines nothing.
	tt.cfg.stripeKey = "sk_test_x"
	if w := tt.ownerWords(ctx, component{Type: "approval", ID: "c5", Grant: "g_sheets"}); w != "" {
		t.Fatalf("a person's run declined it: %q", w)
	}
}

// The intros-hold owner holds an app's first approval before anything else
// (holdsFirst): ownerWords asks it first, so a managed app's approval that the
// owner holds is held, not declined, and the next one is declined.
func TestTheOwnersHoldComesBeforeTheDecline(t *testing.T) {
	grants := `{"grants":[{"id":"g_sheets","status":"pending","request":{"kind":"provider","connector":{"provider":"composio","toolkit":"googlesheets","title":"Google Sheets"}}}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(grants))
	}))
	defer srv.Close()
	const hold = "Not this one yet: connect the other app first."
	tt := &test{tenant: "t1", out: &redacting{w: io.Discard, ci: true}, cfg: config{log: io.Discard, replay: &replay{hold: hold}},
		phone: &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"}}
	ctx := context.Background()
	if w := tt.ownerWords(ctx, component{Type: "approval", ID: "c1", Grant: "g_sheets"}); w != hold || len(tt.managedOffers) != 0 {
		t.Fatalf("the first approval: %q, declined %v; want the hold's words", w, tt.managedOffers)
	}
	if w := tt.ownerWords(ctx, component{Type: "approval", ID: "c2", Grant: "g_sheets"}); !strings.Contains(w, "I don't use Google Sheets") {
		t.Fatalf("once held, the managed sign-in is declined: %q", w)
	}
}

// The declined sign-ins reach the public log: scenario prints managedLine to
// the run's log, beside the drafts tafs cloud's check refused.
func TestTheDeclinedSignInsAreInThePublicLog(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	_, body, ok := strings.Cut(s, "\nfunc (t *test) scenario(ctx context.Context, m model.Model) error {\n")
	if !ok {
		t.Fatal("main.go has no scenario")
	}
	body, _, _ = strings.Cut(body, "\n}\n")
	refused := strings.Index(body, "fmt.Fprintln(t.cfg.log, refusalsLine(t.draftRefusals))")
	managed := strings.Index(body, "fmt.Fprintln(t.cfg.log, managedLine(t.managedOffers))")
	if refused < 0 || managed < 0 {
		t.Fatalf("scenario doesn't print the declined sign-ins to the run's log beside the refused drafts (refused %d, managed %d)", refused, managed)
	}
}

// Connect, Eval part 1: the same pending grant was declined again at every
// turn (a run's cards carry on across the owner's turns), so the public log
// counted turns, not offers. A declined card is answered by its grant now;
// a new grant for the same app is a new offer, still declined and counted.
func TestADeclinedSignInIsAnsweredByItsGrantAndANewOfferIsStillShown(t *testing.T) {
	grants := `{"grants":[
		{"id":"g_sheets","status":"pending","request":{"kind":"provider","connector":{"provider":"composio","toolkit":"googlesheets","title":"Google Sheets"}}},
		{"id":"g_sheets_2","status":"pending","request":{"kind":"provider","connector":{"provider":"composio","toolkit":"googlesheets","title":"Google Sheets"}}}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(grants))
	}))
	defer srv.Close()
	tt := &test{tenant: "t1", out: &redacting{w: io.Discard, ci: true}, cfg: config{log: io.Discard},
		phone: &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"}}
	ctx := context.Background()
	first := component{Type: "approval", ID: "c1", Grant: "g_sheets"}
	if tt.declinedAlready(first) {
		t.Fatal("declined before the owner said anything")
	}
	if w := tt.ownerWords(ctx, first); !strings.Contains(w, "I don't use Google Sheets") {
		t.Fatalf("the owner's answer: %q", w)
	}
	// Shown again next turn, by the same id or another card for the same grant: answered
	// already, as the card loop asks it, with no owner's words and no second offer counted.
	for _, again := range []component{first, {Type: "sign_in", ID: "c9", Grant: "g_sheets"}} {
		if !tt.declinedAlready(again) {
			t.Fatalf("%+v not answered by its grant", again)
		}
		if declined, words := tt.answeredByOwner(ctx, again); !declined || words != "" || len(tt.managedOffers) != 1 {
			t.Fatalf("%+v: declined %v, words %q, offers %v", again, declined, words, tt.managedOffers)
		}
	}
	// A new grant for the same app is a new offer: not answered, declined again, counted again.
	second := component{Type: "approval", ID: "c2", Grant: "g_sheets_2"}
	if tt.declinedAlready(second) {
		t.Fatal("a new grant was taken for the declined one")
	}
	if declined, w := tt.answeredByOwner(ctx, second); declined || !strings.Contains(w, "I don't use Google Sheets") {
		t.Fatalf("the owner's answer to the new offer: declined %v, %q", declined, w)
	}
	if len(tt.managedOffers) != 2 || !tt.declinedAlready(second) {
		t.Fatalf("offers %v", tt.managedOffers)
	}
	// A card that isn't an approval or a sign-in, or carries no grant, is never taken for one.
	for _, c := range []component{{Type: "result", ID: "r1", Grant: "g_sheets"}, {Type: "approval", ID: "c3"}} {
		if tt.declinedAlready(c) {
			t.Fatalf("%+v taken as declined", c)
		}
	}
}
