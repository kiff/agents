package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The runs read prints codes and counts only: never a taf's or a run's id, a
// name, a report's text, or an error's words past a plain sentence head.
func TestTheRunsReadPrintsCodesAndCountsOnly(t *testing.T) {
	now := time.Date(2026, 12, 10, 23, 0, 0, 0, time.UTC)
	recent, old := now.Add(-2*time.Hour).Format(time.RFC3339), now.Add(-100*time.Hour).Format(time.RFC3339)
	secret := []string{"agt_secretTafOne", "agt_secretTafTwo", "ses_runA", "ses_runB", "ses_runC", "ses_old",
		"Lamp order for Maria", "the page said hunter2", "SECRET", "4242", "https://shop.example/private?token=abc", "Card 4242"}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sess" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/tafs":
			w.Write([]byte(`{"tafs":[{"id":"agt_secretTafOne","name":"Lamp order for Maria","status":"active"},{"id":"agt_secretTafTwo","name":"x","status":"paused"},{"id":"agt_secretTafThree","name":"y","status":"SECRET-STATE hunter2"}]}`))
		case "/v1/tafs/agt_secretTafOne":
			w.Write([]byte(`{"taf":{"id":"agt_secretTafOne","browse":{"way":"cloud","reason":"asked"}}}`))
		case "/v1/tafs/agt_secretTafTwo":
			w.Write([]byte(`{"taf":{"id":"agt_secretTafTwo"}}`))
		case "/v1/tafs/agt_secretTafThree":
			w.Write([]byte(`{"taf":{"id":"agt_secretTafThree","browse":{"way":"SECRET-WAY card 4242"}}}`))
		case "/v1/tafs/agt_secretTafThree/runs":
			var runs []string
			for i := 0; i < 20; i++ {
				runs = append(runs, `{"session":"ses_full`+strconv.Itoa(i)+`","at":"`+recent+`","error":null}`)
			}
			w.Write([]byte(`{"runs":[` + strings.Join(runs, ",") + `]}`))
		case "/v1/tafs/agt_secretTafOne/runs":
			w.Write([]byte(`{"runs":[{"session":"ses_runA","at":"` + recent + `","error":"the run reached its time limit"},` +
				`{"session":"ses_runB","at":"` + recent + `","error":"Lamp order for Maria"},{"session":"ses_old","at":"` + old + `","error":"old"}]}`))
		case "/v1/tafs/agt_secretTafTwo/runs":
			w.Write([]byte(`{"runs":[{"session":"ses_runC","at":"` + recent + `","error":"the page said hunter2 and Card 4242!"}]}`))
		case "/v1/tafs/agt_secretTafOne/runs/ses_runA", "/v1/tafs/agt_secretTafTwo/runs/ses_runC":
			w.Write([]byte(`{"session":"x","report":{"status":"terminated","text":"the page said hunter2"}}`))
		case "/v1/tafs/agt_secretTafOne/runs/ses_runB":
			w.Write([]byte(`{"session":"x","report":{"status":"idle","text":"Lamp order for Maria"}}`))
		case "/v1/tafs/agt_secretTafThree/runs/ses_full0":
			w.Write([]byte(`{"session":"x","report":{"status":"SECRET-END card 4242"}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer cloud.Close()
	c := &client{Base: cloud.URL, HTTP: cloud.Client(), Auth: bearerAuth("sess")}
	tally, err := readRuns(context.Background(), c, now)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	tally.print(&out)
	got := out.String()
	// The whole output, line for line: any added fragment of a status, a way
	// or an error, however short, fails here, whatever it spells.
	want := `runs-read: tafs 3 (states: active 1, other 1, paused 1)
runs-read: runs in the last 72 h: 23 (ended: terminated 2, idle 1, other 1; reports not read: 19)
runs-read: tafs whose runs answer was full (20, its most; their count is a floor): 1
runs-read: runs by the taf's browser way: other 20, cloud 2, none 1
runs-read: causes: other 2, failed_time 1
runs-read: "other" errors (not printed), lengths: [20 36]
runs-read: the runs API names no step a run stopped at and no browser it used
`
	if got != want {
		t.Errorf("the read printed:\n%s\nwant exactly:\n%s", got, want)
	}
	for _, s := range secret {
		if strings.Contains(got, s) {
			t.Errorf("the read printed %q:\n%s", s, got)
		}
	}
	for _, want := range []string{
		"tafs 3 (states: active 1, other 1, paused 1)",
		"runs in the last 72 h: 23 (ended: terminated 2, idle 1, other 1; reports not read: 19)",
		"its most; their count is a floor): 1",
		"by the taf's browser way: other 20, cloud 2, none 1",
		"failed_time 1",
		"other 2",
		"no step a run stopped at and no browser it used",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}

// A refused read says only its status, never the answer's words.
func TestARefusedRunsReadSaysOnlyItsStatus(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		w.Write([]byte(`{"error":"agt_secretTafOne is not yours"}`))
	}))
	defer cloud.Close()
	c := &client{Base: cloud.URL, HTTP: cloud.Client(), Auth: bearerAuth("sess")}
	_, err := readRuns(context.Background(), c, time.Now())
	if err == nil || err.Error() != "runs-read: the tafs: 403" {
		t.Fatalf("%v", err)
	}
}

// The read starts only on a session KIFF takes: without one, or with one KIFF
// refuses, it says so in a fixed line and reads no taf. It needs no phone key
// and sends no device signature: its calls are GETs.
func TestTheRunsReadNeedsThePhonesSession(t *testing.T) {
	var out strings.Builder
	if err := runRunsRead(context.Background(), "http://127.0.0.1:1", "http://127.0.0.1:1", config{}, time.Now(), &out); err == nil || !strings.Contains(err.Error(), "E2E_KIFF_SESSION is required") {
		t.Fatalf("no session: %v", err)
	}
	cloudAsked := false
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { cloudAsked = true }))
	defer cloud.Close()
	signed := false
	kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed = signed || r.Header.Get("KIFF-Device-Signature") != ""
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"agt_secretTafOne session refused"}`))
	}))
	defer kiff.Close()
	cfg := config{session: "sess"}
	err := runRunsRead(context.Background(), kiff.URL, cloud.URL, cfg, time.Now(), &out)
	if err == nil || err.Error() != "runs-read: KIFF didn't take the phone's session" {
		t.Fatalf("a refused session: %v", err)
	}
	if cloudAsked || out.Len() != 0 {
		t.Fatalf("read tafs cloud (%v) or printed %q on a refused session", cloudAsked, out.String())
	}
	if signed {
		t.Fatal("the read sent a device signature: it holds no phone key")
	}
}
