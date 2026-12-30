package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// sayRecord is a try's own record: each thing the person did, kept as it went, with its UTC time. In tafs cloud, a line
// written or a card answered, with the chat it went into and whether it went to Coach or to a taf; on their phone, each yes,
// to a connection at planque or to a Card at KIFF, with what it said yes to. It's written by the one way the run reaches those
// services, its HTTP client (transport), so nothing the run sends is left out of it, and nothing is added after. It's
// private: it names the chats, the tafs and the connections, so it goes where the transcript goes. A yes keeps no body: what
// was signed, and any key, stay out of it.
type sayRecord struct {
	mu      sync.Mutex
	w       io.Writer
	host    string // tafs cloud's, as the run's addresses name it
	planque string // planque's, where a connection is said yes to
	kiff    string // KIFF's, where a Card is said yes to
	coach   string // Coach's taf id, once it's known: a line to any other taf went to a taf
	now     func() time.Time
	err     error // the first write that failed: a record with a hole isn't the try's record
}

// recordedAct is one line of the record.
type recordedAct struct {
	At time.Time `json:"at"`
	// To is "coach", or "taf" for any other taf, or "" before Coach is known; "planque" or "kiff" for a yes.
	To   string `json:"to"`
	Taf  string `json:"taf,omitempty"`
	Chat string `json:"chat,omitempty"`
	// Of is what a yes was said to: the connection's id at planque, the Card's draft at KIFF, or the Card that was ended.
	Of string `json:"of,omitempty"`
	// Act is "line" (a message written) or "answer" (a card answered) in tafs cloud, or the route's last word there;
	// "approve", "confirm" or "key" for a yes to a connection, "sign-in open" and "sign-in confirm" for one given by a
	// tap, "card" for a yes to a Card, and "end" for a Card ended.
	Act    string          `json:"act"`
	Text   string          `json:"text,omitempty"`
	Answer json.RawMessage `json:"answer,omitempty"`
	// Status is the service's answer's, 0 where none came.
	Status int `json:"status"`
}

// hostOf is the host of the address raw, or "".
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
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
	if to, of, act, ok := personsYes(req, t.r.planque, t.r.kiff); ok {
		at := t.r.now().UTC()
		resp, err := t.next.RoundTrip(req)
		status := 0
		if err == nil {
			status = resp.StatusCode
		}
		t.r.write(recordedAct{At: at, To: to, Of: of, Act: act, Status: status})
		return resp, err
	}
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

// personsYes is where and to what req says yes, when it's a yes the person's phone gives: a POST to planque that approves,
// confirms or gives a key to a connection, or a POST to KIFF that confirms a Card's draft.
func personsYes(req *http.Request, planque, kiff string) (to, of, act string, ok bool) {
	if req.Method != http.MethodPost {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	switch {
	case planque != "" && req.URL.Host == planque && len(parts) == 6 && parts[0] == "v1" && parts[1] == "accounts" && parts[3] == "grants" &&
		(parts[5] == "approve" || parts[5] == "confirm" || parts[5] == "key"):
		return "planque", parts[4], parts[5], true
	case planque != "" && req.URL.Host == planque && len(parts) == 7 && parts[0] == "v1" && parts[1] == "accounts" && parts[3] == "grants" &&
		parts[5] == "sign-in" && (parts[6] == "open" || parts[6] == "confirm"):
		// A tap opens a sign-in and confirms it: two yeses of the person's, as a signature's approve is one.
		return "planque", parts[4], "sign-in " + parts[6], true
	case kiff != "" && req.URL.Host == kiff && len(parts) == 5 && parts[0] == "v1" && parts[1] == "me" && parts[2] == "agent-drafts" && parts[4] == "confirm":
		return "kiff", parts[3], "card", true
	case kiff != "" && req.URL.Host == kiff && len(parts) == 5 && parts[0] == "v1" && parts[1] == "me" && parts[2] == "mandates" && parts[4] == "revoke":
		// A Card the person ended: an act of theirs, as a yes is.
		return "kiff", parts[3], "end", true
	}
	return "", "", "", false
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
	r.writeLocked(recordedAct{At: at, To: to, Taf: taf, Chat: cmp.Or(in.Session, out.Session), Act: act, Text: in.Text, Answer: in.Answer, Status: status})
}

// write writes one act, as it went.
func (r *sayRecord) write(a recordedAct) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeLocked(a)
}

func (r *sayRecord) writeLocked(a recordedAct) {
	line, err := json.Marshal(a)
	if err == nil {
		_, err = fmt.Fprintf(r.w, "%s\n", line)
	}
	if err != nil && r.err == nil {
		r.err = fmt.Errorf("the try's record: %w", err)
	}
}

// errNoRecord says that a try ran without its record whole.
var errNoRecord = errors.New("the try's record couldn't be written whole, so the try has no result of its own")
