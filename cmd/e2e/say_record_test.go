package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Each thing the person does in tafs cloud is in the try's record as it went, by the one way the run reaches tafs cloud: a line
// to Coach that starts a chat, with the chat tafs cloud gave it; a card answered; an approval tapped; a line to a taf. A read
// isn't an act, and nothing sent to another service is the person's in tafs cloud.
func TestEachActOfThePersonIsInTheTrysRecordAsItWent(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") && strings.Contains(r.URL.Path, "coach-1") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session":"chat-1","run":"run-1"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer cloud.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer other.Close()
	u, _ := url.Parse(cloud.URL)
	var out bytes.Buffer
	clock := time.Date(2026, 12, 30, 2, 40, 0, 0, time.UTC)
	rec := &sayRecord{w: &out, host: u.Host, now: func() time.Time { clock = clock.Add(time.Second); return clock }}
	rec.setCoach("coach-1")
	hc := rec.recording(cloud.Client())
	tafs := &client{Base: cloud.URL, HTTP: hc}
	elsewhere := &client{Base: other.URL, HTTP: hc}
	ctx := context.Background()
	for _, step := range []struct {
		c          *client
		method, at string
		body       any
	}{
		{tafs, http.MethodPost, "/v1/tafs/coach-1/messages", map[string]any{"text": "Tell me each morning what's due today.", "new_chat": true}},
		{tafs, http.MethodGet, "/v1/tafs/coach-1/conversation/chat-1", nil},
		{tafs, http.MethodPost, "/v1/tafs/coach-1/components/q1/answer", map[string]any{"answer": map[string]string{"which": "Mine."}, "session": "chat-1"}},
		{tafs, http.MethodPost, "/v1/tafs/coach-1/components/a1/approval", map[string]any{"session": "chat-1"}},
		{elsewhere, http.MethodPost, "/v1/tafs/coach-1/messages", map[string]any{"text": "not tafs cloud"}},
		{tafs, http.MethodPost, "/v1/tafs/taf-9/messages", map[string]any{"text": "What's due today?", "session": "chat-2"}},
	} {
		if _, err := step.c.Do(ctx, step.method, step.at, step.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := rec.Err(); err != nil {
		t.Fatal(err)
	}
	var got []recordedAct
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var a recordedAct
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got = append(got, a)
	}
	want := []recordedAct{
		{To: "coach", Taf: "coach-1", Chat: "chat-1", Act: "line", Text: "Tell me each morning what's due today.", Status: 201},
		{To: "coach", Taf: "coach-1", Chat: "chat-1", Act: "answer", Answer: json.RawMessage(`{"which":"Mine."}`), Status: 200},
		{To: "coach", Taf: "coach-1", Chat: "chat-1", Act: "approval", Status: 200},
		{To: "taf", Taf: "taf-9", Chat: "chat-2", Act: "line", Text: "What's due today?", Status: 200},
	}
	if len(got) != len(want) {
		t.Fatalf("recorded %d acts, want %d:\n%s", len(got), len(want), out.String())
	}
	for i, w := range want {
		g := got[i]
		if g.To != w.To || g.Taf != w.Taf || g.Chat != w.Chat || g.Act != w.Act || g.Text != w.Text || g.Status != w.Status || string(g.Answer) != string(w.Answer) {
			t.Errorf("act %d: %+v, want %+v", i, g, w)
		}
		if g.At.IsZero() || g.At.Location() != time.UTC || i > 0 && !g.At.After(got[i-1].At) {
			t.Errorf("act %d at %v: each is kept as it went, in UTC", i, g.At)
		}
	}
}

// Each yes the person's phone gives is in the try's record as it went: to a connection at planque, by approving it, confirming
// it or giving its key, and to a Card at KIFF. It says what it said yes to and how the service answered, and keeps no body: what
// was signed, and a key above all, never reach the record. Any other call to those services isn't a yes.
func TestATrysRecordHoldsItsYeses(t *testing.T) {
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	planque, kiff := httptest.NewServer(answer), httptest.NewServer(answer)
	defer planque.Close()
	defer kiff.Close()
	var out bytes.Buffer
	rec := &sayRecord{w: &out, host: "cloud.test", planque: hostOf(planque.URL), kiff: hostOf(kiff.URL), now: time.Now}
	hc := rec.recording(http.DefaultClient)
	ctx := context.Background()
	at := &client{Base: planque.URL, HTTP: hc}
	card := &client{Base: kiff.URL, HTTP: hc}
	for _, step := range []struct {
		c    *client
		path string
		body any
	}{
		{at, "/v1/accounts/ten_1/grants/g1/approve", map[string]string{"digest": "the-signed-digest"}},
		{at, "/v1/accounts/ten_1/grants/g1/key", map[string]string{"key_sha256": "the-key-sha"}},
		{at, "/v1/accounts/ten_1/grants/g1/confirm", map[string]string{"confirm": "123456"}},
		{at, "/v1/accounts/ten_1/grants/g2/sign-in/open", map[string]string{"digest": "the-tapped-digest"}},
		{at, "/v1/accounts/ten_1/grants/g2/sign-in/confirm", map[string]string{"confirm": "654321"}},
		{at, "/v1/accounts/ten_1/grants/g2/sign-in", map[string]string{"asked": "not a yes"}},
		{at, "/v1/accounts/ten_1/grants", map[string]string{"asked": "not a yes"}},
		{card, "/v1/me/agent-drafts/d1/confirm", map[string]string{"signature": "the-signature"}},
		{card, "/v1/me/device/approval-key", map[string]string{"key": "not a yes"}},
	} {
		if _, err := step.c.Do(ctx, http.MethodPost, step.path, step.body); err != nil {
			t.Fatal(err)
		}
	}
	var got []recordedAct
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var a recordedAct
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got = append(got, a)
	}
	want := []recordedAct{{To: "planque", Of: "g1", Act: "approve"}, {To: "planque", Of: "g1", Act: "key"}, {To: "planque", Of: "g1", Act: "confirm"},
		{To: "planque", Of: "g2", Act: "sign-in open"}, {To: "planque", Of: "g2", Act: "sign-in confirm"}, {To: "kiff", Of: "d1", Act: "card"}}
	if len(got) != len(want) {
		t.Fatalf("recorded %d yeses, want %d:\n%s", len(got), len(want), out.String())
	}
	for i, w := range want {
		if g := got[i]; g.To != w.To || g.Of != w.Of || g.Act != w.Act || g.Status != 200 || g.At.IsZero() {
			t.Errorf("yes %d: %+v, want %+v", i, g, w)
		}
	}
	for _, never := range []string{"the-signed-digest", "the-key-sha", "123456", "the-signature", "the-tapped-digest", "654321"} {
		if strings.Contains(out.String(), never) {
			t.Errorf("the record kept %q", never)
		}
	}
}

// A record that can't be written isn't the try's record, and says so.
func TestARecordWithAHoleSaysSo(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer cloud.Close()
	u, _ := url.Parse(cloud.URL)
	rec := &sayRecord{w: failingWriter{}, host: u.Host, now: time.Now}
	tafs := &client{Base: cloud.URL, HTTP: rec.recording(cloud.Client())}
	if _, err := tafs.Do(context.Background(), http.MethodPost, "/v1/tafs/coach-1/messages", map[string]any{"text": "Hello."}); err != nil {
		t.Fatal(err)
	}
	if rec.Err() == nil {
		t.Fatal("a record that couldn't be written read as whole")
	}
	if got := recordPath("out/say.md"); got != "out/say.record.jsonl" {
		t.Fatalf("the record of out/say.md goes to %s", got)
	}
}

// A line that couldn't be read before it went is a hole in the record, and the record says so.
func TestALineThatCouldntBeReadIsAHole(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer cloud.Close()
	u, _ := url.Parse(cloud.URL)
	var out bytes.Buffer
	rec := &sayRecord{w: &out, host: u.Host, now: time.Now}
	req, _ := http.NewRequest(http.MethodPost, cloud.URL+"/v1/tafs/coach-1/messages", failingReader{})
	if _, err := rec.recording(cloud.Client()).Do(req); err == nil {
		t.Fatal("a line that couldn't be read went")
	}
	if rec.Err() == nil {
		t.Fatalf("the record reads whole: %q", out.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
