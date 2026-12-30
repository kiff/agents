package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// sayRecord is a try's own record: each thing the person did in tafs cloud, a line written, a card answered, an approval
// tapped, kept as it went, with its UTC time, the chat it went into, and whether it went to Coach or to a taf. It's written by
// the one way the run reaches tafs cloud, its HTTP client (transport), so nothing the run sends to a chat is left out of it, and
// nothing is added after. It's private: it names the chats and the tafs, so it goes where the transcript goes.
type sayRecord struct {
	mu    sync.Mutex
	w     io.Writer
	host  string // tafs cloud's, as the run's addresses name it
	coach string // Coach's taf id, once it's known: a line to any other taf went to a taf
	now   func() time.Time
	err   error // the first write that failed: a record with a hole isn't the try's record
}

// recordedAct is one line of the record.
type recordedAct struct {
	At time.Time `json:"at"`
	// To is "coach", or "taf" for any other taf, or "" before Coach is known.
	To   string `json:"to"`
	Taf  string `json:"taf"`
	Chat string `json:"chat,omitempty"`
	// Act is "line" (a message written), "answer" (a card answered), "approval" (an approval tapped), or the route's last word.
	Act    string          `json:"act"`
	Text   string          `json:"text,omitempty"`
	Answer json.RawMessage `json:"answer,omitempty"`
	// Status is tafs cloud's answer's, 0 where none came.
	Status int `json:"status"`
}

// recordPath is where the record of a try whose transcript is at transcript goes: beside it.
func recordPath(transcript string) string {
	return strings.TrimSuffix(transcript, filepath.Ext(transcript)) + ".record.jsonl"
}

// recording is hc, with each request to tafs cloud that acts for the person kept in r.
func (r *sayRecord) recording(hc *http.Client) *http.Client {
	out := *hc
	out.Transport = recordTripper{r: r, next: cmp.Or[http.RoundTripper](hc.Transport, http.DefaultTransport)}
	return &out
}

// setCoach names Coach's taf, so the record tells a line to Coach from a line to a taf.
func (r *sayRecord) setCoach(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.coach = id
}

// Err is the first write of the record that failed.
func (r *sayRecord) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

type recordTripper struct {
	r    *sayRecord
	next http.RoundTripper
}

func (t recordTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	taf, act, ok := personsAct(req, t.r.host)
	if !ok {
		return t.next.RoundTrip(req)
	}
	var sent []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			t.r.hole(fmt.Errorf("a %s to %s couldn't be read before it went: %w", act, taf, err))
			return nil, err
		}
		sent = b
		req.Body = io.NopCloser(bytes.NewReader(b))
	}
	at := t.r.now().UTC()
	resp, err := t.next.RoundTrip(req)
	var got []byte
	status := 0
	if err == nil {
		status = resp.StatusCode
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, testaccount.MaxAnswer+1))
		_ = resp.Body.Close()
		if rerr != nil {
			// It went, and its answer was lost: kept as it went, with no answer, and the record says it has a hole.
			t.r.keep(at, taf, act, sent, nil, status)
			t.r.hole(fmt.Errorf("the answer to a %s to %s couldn't be read: %w", act, taf, rerr))
			return nil, rerr
		}
		got = b
		resp.Body = io.NopCloser(bytes.NewReader(b))
	}
	t.r.keep(at, taf, act, sent, got, status)
	return resp, err
}

// personsAct is the taf and the act of req when it's one the person makes in tafs cloud: a POST under /v1/tafs/ to host.
func personsAct(req *http.Request, host string) (taf, act string, ok bool) {
	if req.Method != http.MethodPost || req.URL.Host != host {
		return "", "", false
	}
	rest, found := strings.CutPrefix(req.URL.Path, "/v1/tafs/")
	parts := strings.Split(rest, "/")
	if !found || len(parts) < 2 || parts[0] == "" {
		return "", "", false
	}
	act = parts[len(parts)-1]
	if act == "messages" {
		act = "line"
	}
	return parts[0], act, true
}

// hole marks the record as missing what err says.
func (r *sayRecord) hole(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = fmt.Errorf("the try's record: %w", err)
	}
}

// keep writes one act, as it went.
func (r *sayRecord) keep(at time.Time, taf, act string, sent, got []byte, status int) {
	var in struct {
		Text    string          `json:"text"`
		Session string          `json:"session"`
		Answer  json.RawMessage `json:"answer"`
	}
	_ = json.Unmarshal(sent, &in)
	var out struct {
		Session string `json:"session"`
	}
	_ = json.Unmarshal(got, &out)
	r.mu.Lock()
	defer r.mu.Unlock()
	to := ""
	switch {
	case r.coach == "":
	case taf == r.coach:
		to = "coach"
	default:
		to = "taf"
	}
	line, err := json.Marshal(recordedAct{At: at, To: to, Taf: taf, Chat: cmp.Or(in.Session, out.Session), Act: act, Text: in.Text, Answer: in.Answer, Status: status})
	if err == nil {
		_, err = fmt.Fprintf(r.w, "%s\n", line)
	}
	if err != nil && r.err == nil {
		r.err = fmt.Errorf("the try's record: %w", err)
	}
}

// errNoRecord says that a try ran without its record whole.
var errNoRecord = errors.New("the try's record couldn't be written whole, so the try has no result of its own")
