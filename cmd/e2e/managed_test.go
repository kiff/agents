package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
