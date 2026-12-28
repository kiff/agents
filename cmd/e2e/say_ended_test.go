package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// failingChat is a chat whose run ended as raw says.
type failingChat struct {
	weeklyChat
	raw string
}

func (c failingChat) Start(context.Context, string) (string, error) { return "s1", nil }
func (c failingChat) Thread(context.Context, string) (weeklyThread, error) {
	return threadOf([]byte(c.raw))
}

// A chat whose run ended in an error keeps the notes of its work, which read like an answer. The run that waited for it
// is red all the same, and the public log has the code of that end and none of the chat's words.
func TestARunThatEndedInAnErrorIsNoAnswer(t *testing.T) {
	const notes = `"messages":[{"id":"o1","from":"owner","text":"Which came in?"},{"id":"r1.2","from":"taf","text":"Notes so far: 40."}]`
	noWait := func(context.Context) error { return nil }
	for name, c := range map[string]struct{ raw, ended string }{
		"answered":               {`{` + notes + `,"failed":null}`, ""},
		"an older tafs cloud":    {`{` + notes + `}`, ""},
		"it failed":              {`{` + notes + `,"failed":{"run":"r1","code":"failed","words":"This stopped on an error."}}`, "failed"},
		"out of time":            {`{` + notes + `,"failed":{"run":"r1","code":"timeout"}}`, "timeout"},
		"a code that's no code":  {`{` + notes + `,"failed":{"run":"r1","code":"See Ana's list"}}`, "failed"},
		"a failure with no code": {`{` + notes + `,"failed":{"run":"r1"}}`, "failed"},
	} {
		th, waiting, err := askTaf(context.Background(), failingChat{raw: c.raw}, "Which came in?", 1e9, noWait)
		if err != nil || waiting || th.Ended != c.ended {
			t.Fatalf("%s: ended %q (%v, waiting %v), want %q", name, th.Ended, err, waiting, c.ended)
		}
		var public strings.Builder
		err = sayToCoach(context.Background(), failingChat{raw: c.raw}, []string{"Which came in?"}, 100, noWait, &public, io.Discard)
		if errors.Is(err, errRunFailed) != (c.ended != "") {
			t.Errorf("%s: %v", name, err)
		}
		if said := strings.Contains(public.String(), "ENDED IN AN ERROR ("+c.ended+")"); said != (c.ended != "") {
			t.Errorf("%s: the public log says %q", name, public.String())
		}
		if strings.Contains(public.String(), "Ana") || strings.Contains(public.String(), "Notes") {
			t.Errorf("%s: the public log holds words of the chat: %q", name, public.String())
		}
	}
}

// handedOver is Coach's chat with the taf it handed over in it.
type handedOver struct{ weeklyChat }

func (handedOver) Thread(context.Context, string) (weeklyThread, error) {
	return threadOf([]byte(`{"components":[{"session":"s0","component":{"type":"result","taf":{"agent":"agt_1"}},"answer":{"outcome":{"taf_id":"taf_1"}}}]}`))
}

// The finished taf's own runs are judged the same way: one that ended in an error fails the check and names the request, also
// where its call went out and was allowed.
func TestATafsRunThatEndedInAnErrorFailsTheCheck(t *testing.T) {
	const ask = "Which came in?"
	for name, c := range map[string]struct{ failed, ended string }{
		"answered": {`null`, ""},
		"it broke": {`{"run":"r1","code":"provider_error"}`, "provider_error"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/tafs/taf_1/messages":
					_, _ = io.WriteString(w, `{"session":"s1","run":"r1"}`)
				case "GET /v1/tafs/taf_1/conversation/s1":
					_, _ = io.WriteString(w, `{"messages":[{"id":"r1.2","from":"taf","text":"Notes so far: 40."}],"failed":`+c.failed+`}`)
				case "GET /v1/me/activity":
					_, _ = io.WriteString(w, `{"calls":[{"actor_id":"agt_1","action_name":"list_payments","outcome":"allowed","kind":"done","created_at":"`+time.Now().UTC().Add(time.Minute).Format(time.RFC3339)+`"}]}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			var public strings.Builder
			out := &redacting{w: &public}
			run := &test{cfg: config{cloud: srv.URL}, out: out, hc: srv.Client(), phone: testaccount.NewPhone(key, srv.URL, "t-test", srv.Client()),
				kiff: &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}}
			_, err = sayThen(context.Background(), run, sayPlan{Then: []string{ask}}, weeklyResult{Session: "s0", Taf: "agt_1"}, handedOver{}, 100, out, io.Discard)
			if c.ended == "" {
				if err != nil || strings.Contains(public.String(), "ENDED IN AN ERROR") {
					t.Fatalf("an answered request: %v\n%s", err, public.String())
				}
				return
			}
			if !errors.Is(err, errRunFailed) || !strings.Contains(err.Error(), ask) || !strings.Contains(public.String(), "ENDED IN AN ERROR ("+c.ended+")") {
				t.Fatalf("%v\n%s", err, public.String())
			}
		})
	}
}
