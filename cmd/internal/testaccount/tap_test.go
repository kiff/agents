package testaccount

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// Invariant: a tap signs nothing, and a sign-in that was only opened reads as pending, in planque's answer and in its list
// Category: truth
// Attack: planque says "approved" of a page that was opened, and the run goes on as if it had said the right thing
// Refused: the run stops there, before the person signs in; and a connection that takes no tap is never tapped
func TestATapOpensASignInThatReadsAsPending(t *testing.T) {
	for name, c := range map[string]struct {
		opened, listed, confirmed string
		noTap, noSession, fails   bool
		sent                      []string
	}{
		"as it should":              {opened: "pending", listed: "pending", confirmed: "listed", sent: []string{"open", "confirm"}},
		"said to be approved":       {opened: "approved", listed: "pending", fails: true, sent: []string{"open"}},
		"approved in the list":      {opened: "pending", listed: "approved", fails: true, sent: []string{"open"}},
		"connected by it":           {opened: "pending", listed: "pending", confirmed: "connected", fails: true, sent: []string{"open", "confirm"}},
		"one approved by signature": {noTap: true, fails: true},
		"a phone with no session":   {noSession: true, fails: true},
	} {
		view := digestCases(t)[0]
		view.View["id"], view.View["digest"] = json.RawMessage(`"g_02"`), json.RawMessage(fmt.Sprintf("%q", *view.Digest))
		view.View["status"], view.View["sign_in_tap"] = json.RawMessage(`"pending"`), json.RawMessage(fmt.Sprint(!c.noTap))
		var sent []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{"grants": []any{view.View}})
				return
			}
			if r.Header.Get("Authorization") != "Bearer s_1" || r.Header.Get("Planque-Device-Signature") != "" {
				t.Errorf("%s: a tap is its person's session and no signature", name)
			}
			b, _ := io.ReadAll(r.Body)
			switch r.URL.Path {
			case "/v1/accounts/tnt/grants/g_02/sign-in/open":
				sent = append(sent, "open")
				view.View["status"] = json.RawMessage(fmt.Sprintf("%q", c.listed))
				fmt.Fprintf(w, `{"status":%q,"sign_in_url":"https://app.example.com/in"}`, c.opened)
			case "/v1/accounts/tnt/grants/g_02/sign-in/confirm":
				sent = append(sent, "confirm")
				if string(b) != `{"confirm":"c0de"}`+"\n" && string(b) != `{"confirm":"c0de"}` {
					t.Errorf("%s: confirmed with %s", name, b)
				}
				fmt.Fprintf(w, `{"status":%q}`, c.confirmed)
			default:
				t.Errorf("%s: called %s", name, r.URL.Path)
			}
		}))
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		p := NewPhone(key, srv.URL, "tnt", srv.Client())
		p.SignIn = func(context.Context, string) (string, error) { return "c0de", nil }
		if !c.noSession {
			p.Session = "s_1"
		}
		g, err := p.Grant(context.Background(), "g_02")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.TapSignIn(context.Background(), g); (err != nil) != c.fails || !slices.Equal(sent, c.sent) {
			t.Errorf("%s: %v, sent %v", name, err, sent)
		}
		srv.Close()
	}
}
