package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// fakeEnrol is KIFF's /v1/me for each key and planque's grants and enrolment for the account t-test. enrolled says
// whether planque already takes the phone; calls counts what reached planque, and sent is the key it was given.
func fakeEnrol(t *testing.T, enrolled bool) (kiffURL string, p *testaccount.Phone, calls *int, sent *string) {
	t.Helper()
	calls, sent = new(int), new(string)
	kiffSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		me := map[string]map[string]any{
			"Bearer kc":      {"tenant_id": "t-test", "roles": []string{"connector"}},
			"Bearer kviewer": {"tenant_id": "t-test", "roles": []string{"viewer"}},
			"Bearer kmore":   {"tenant_id": "t-test", "roles": []string{"connector", "viewer"}},
			"Bearer kother":  {"tenant_id": "t-other", "roles": []string{"connector"}},
		}[r.Header.Get("Authorization")]
		if r.URL.Path != "/v1/me" || me == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(me)
	}))
	t.Cleanup(kiffSrv.Close)
	planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/accounts/t-test/grants":
			if enrolled {
				_, _ = w.Write([]byte(`{"grants":[]}`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
		case "POST /v1/accounts/t-test/enrolment":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			*sent = b["connector_key"]
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(planque.Close)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return kiffSrv.URL, testaccount.NewPhone(key, planque.URL, "t-test", planque.Client()), calls, sent
}

func enrolOn(t *testing.T, enrolled bool, in string) (error, string, int, string) {
	t.Helper()
	kiffURL, p, calls, sent := fakeEnrol(t, enrolled)
	var say bytes.Buffer
	err := enrolWith(context.Background(), kiffURL, p, strings.NewReader(in), http.DefaultClient, &say)
	return err, say.String(), *calls, *sent
}

// A connector key of the phone's own account enrols the phone: planque is given that key, and nothing says it.
func TestEnrolGivesPlanqueTheConnectorKey(t *testing.T) {
	err, said, _, sent := enrolOn(t, false, "kc\n")
	if err != nil || sent != "kc" {
		t.Fatalf("err %v, planque was given %q", err, sent)
	}
	if strings.Contains(said, "kc") {
		t.Errorf("the key was printed: %q", said)
	}
}

// Any other key, or another account's, or none, reaches planque never: KIFF's answer is read first, and no error
// carries the key.
func TestEnrolRefusesAnythingButTheAccountsConnectorKey(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"kviewer\n", "not the connector role alone"},
		{"kmore\n", "not the connector role alone"},
		{"kother\n", "another account's"},
		{"kunknown\n", "doesn't take the key"},
		{"\n", "no connector key"},
		{"", "no connector key"},
		{"kc kviewer\n", "no connector key"},
	} {
		err, _, calls, _ := enrolOn(t, false, c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) || calls != 0 {
			t.Errorf("%q: err %v, %d calls reached planque", c.in, err, calls)
		}
		if k := strings.TrimSpace(c.in); err != nil && k != "" && strings.Contains(err.Error(), k) {
			t.Errorf("%q: the error carries the key: %v", c.in, err)
		}
	}
}

// A phone planque already takes is left as it is: no enrolment is sent, and the key lapses unused.
func TestEnrolLeavesAnEnrolledPhone(t *testing.T) {
	err, said, _, sent := enrolOn(t, true, "kc\n")
	if err != nil || sent != "" || !strings.Contains(said, "already enrolled") {
		t.Errorf("err %v, sent %q, said %q", err, sent, said)
	}
}

// The key is one line of standard input at most 4 KiB long: a longer one is refused before KIFF or planque is asked,
// never sent cut short.
func TestEnrolRefusesAnOverlongLineBeforeAnyRequest(t *testing.T) {
	for _, in := range []string{strings.Repeat("k", 5000), strings.Repeat("k", 4097) + "\n"} {
		_, p, calls, _ := fakeEnrol(t, false)
		asked := 0
		kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++ }))
		err := enrolWith(context.Background(), kiff.URL, p, strings.NewReader(in), http.DefaultClient, &bytes.Buffer{})
		kiff.Close()
		if err == nil || !strings.Contains(err.Error(), "longer than a connector key") || asked != 0 || *calls != 0 {
			t.Errorf("%d bytes: err %v, KIFF asked %d, planque %d", len(in), err, asked, *calls)
		}
	}
	if err, _, _, sent := enrolOn(t, false, "kc"); err != nil || sent != "kc" {
		t.Errorf("a key with no newline at all: err %v, sent %q", err, sent)
	}
}

// -enrol never reads a terminal, where the key would show as it's typed: only a pipe.
func TestEnrolRefusesATerminal(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "fi.Mode()&os.ModeCharDevice != 0 {\n\t\t\treturn errors.New(\"-enrol takes the connector key on a pipe") {
		t.Error("-enrol doesn't refuse a terminal before reading the key")
	}
}
