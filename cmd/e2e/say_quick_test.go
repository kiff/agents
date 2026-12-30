package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// lineIDShape is what tafs cloud takes as a line's id.
var lineIDShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// quickCloud is tafs cloud and the files' storage, as far as a second line meets them.
type quickCloud struct {
	run      string // the run the second line goes into
	session  string // and its chat
	put      int    // what storage answers
	lines    []map[string]any
	at       []time.Time
	declared map[string]any
	stored   []byte
	auth     string // what storage was sent as a sign-in
	// takesFiles puts a line with a file into the run at work, which can't read it.
	takesFiles bool
}

func (q *quickCloud) serve(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/messages"):
			var m map[string]any
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				t.Error(err)
			}
			q.lines, q.at = append(q.lines, m), append(q.at, time.Now())
			if len(q.lines) == 1 {
				fmt.Fprint(w, `{"session":"chat-1","new_session":true,"run":"run-1"}`)
				return
			}
			// A line with no id of its own never joins: tafs cloud begins another run for it.
			if id, _ := m["client_message_id"].(string); !lineIDShape.MatchString(id) || id == q.lines[0]["client_message_id"] {
				fmt.Fprintf(w, `{"session":%q,"new_session":false,"run":"run-of-its-own"}`, q.session)
				return
			}
			if m["attachments"] != nil && !q.takesFiles { // a run at work can't take a file
				fmt.Fprintf(w, `{"session":%q,"new_session":false,"run":"run-after"}`, q.session)
				return
			}
			fmt.Fprintf(w, `{"session":%q,"new_session":false,"run":%q,"joined":true}`, q.session, q.run)
		case strings.HasSuffix(r.URL.Path, "/attachments"):
			if err := json.NewDecoder(r.Body).Decode(&q.declared); err != nil {
				t.Error(err)
			}
			fmt.Fprintf(w, `{"attachment":{"id":"att-1"},"upload":{"url":%q,"method":"PUT","headers":{"X-Sum":"s"}}}`, srv.URL+"/storage?key=secret-link")
		case r.URL.Path == "/storage":
			q.stored, _ = io.ReadAll(r.Body)
			q.auth = r.Header.Get("Authorization")
			if r.Method != http.MethodPut || r.Header.Get("X-Sum") != "s" {
				t.Errorf("the file went up by %s, X-Sum %q", r.Method, r.Header.Get("X-Sum"))
			}
			w.WriteHeader(q.put)
		default:
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (q *quickCloud) start(t *testing.T, line quickLine) (string, string, error) {
	t.Helper()
	srv := q.serve(t)
	var said bytes.Buffer
	line.out = &said
	tt := &test{hc: srv.Client(), cfg: config{cloud: srv.URL, session: "s"}, out: &redacting{w: &said}}
	s, err := (&liveWeeklyChat{t: tt, coach: "coach", quick: &line}).Start(context.Background(), "Every evening.")
	return s, said.String(), err
}

func TestASecondLineGoesToTheSameCoach(t *testing.T) {
	q := &quickCloud{run: "run-1", session: "chat-1"}
	s, said, err := q.start(t, quickLine{text: "At 8, please.", after: 30 * time.Millisecond})
	if err != nil || s != "chat-1" {
		t.Fatalf("%q, %v", s, err)
	}
	if len(q.lines) != 2 || q.lines[1]["text"] != "At 8, please." || q.lines[1]["session"] != "chat-1" || q.lines[1]["new_chat"] != nil {
		t.Fatalf("sent %v", q.lines)
	}
	if d := q.at[1].Sub(q.at[0]); d < 30*time.Millisecond {
		t.Errorf("the second line came %s after the first", d)
	}
	if strings.Contains(said, "30ms after") {
		t.Errorf("the seconds are the plan's and not the ones that passed: %q", said)
	}
	if _, has := q.lines[1]["attachments"]; has {
		t.Error("a line without a photo carried one")
	}
	if !strings.Contains(said, "the same Coach true") {
		t.Errorf("said %q", said)
	}
}

// Two Coaches in one chat is what the line is there to find.
func TestASecondLineToAnotherCoachFails(t *testing.T) {
	for name, q := range map[string]*quickCloud{
		"another run":  {run: "run-2", session: "chat-1"},
		"no run":       {run: "", session: "chat-1"},
		"another chat": {run: "run-1", session: "chat-2"},
	} {
		if _, _, err := q.start(t, quickLine{text: "At 8, please."}); err == nil {
			t.Errorf("%s: the run went on", name)
		}
	}
}

func TestAPhotoGoesUpBeforeItsLine(t *testing.T) {
	q := &quickCloud{run: "run-1", session: "chat-1", put: http.StatusOK}
	if _, _, err := q.start(t, quickLine{text: "It looks like this.", photo: true}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(q.stored)
	if !bytes.Equal(q.stored, jobSheet) || q.declared["sha256"] != hex.EncodeToString(sum[:]) || q.declared["size"] != float64(len(jobSheet)) || q.declared["media_type"] != "image/jpeg" {
		t.Errorf("declared %v, stored %d bytes", q.declared, len(q.stored))
	}
	if http.DetectContentType(jobSheet) != "image/jpeg" {
		t.Error("the photo isn't a JPEG")
	}
	if got := fmt.Sprint(q.lines[1]["attachments"]); got != "[att-1]" {
		t.Errorf("the line carried %s", got)
	}
	if q.auth != "" {
		t.Error("storage was sent the person's sign-in")
	}
}

// A photo said to have joined the run at work was lost there, and one in another chat is out of its person's sight.
func TestAPhotoWithNoRunOfItsOwnFails(t *testing.T) {
	for name, q := range map[string]*quickCloud{
		"it joined":    {run: "run-1", session: "chat-1", put: http.StatusOK, takesFiles: true},
		"another chat": {run: "run-1", session: "chat-2", put: http.StatusOK},
	} {
		if _, _, err := q.start(t, quickLine{text: "It looks like this.", photo: true}); err == nil {
			t.Errorf("%s: the run went on", name)
		}
	}
}

func TestAPhotoThatStaysBehindEndsTheRun(t *testing.T) {
	q := &quickCloud{run: "run-1", session: "chat-1", put: http.StatusForbidden}
	_, said, err := q.start(t, quickLine{text: "It looks like this.", photo: true})
	if err == nil || len(q.lines) != 1 {
		t.Fatalf("%v, %d lines sent", err, len(q.lines))
	}
	if strings.Contains(err.Error()+said, "secret-link") {
		t.Error("the file's link was said")
	}
}

func TestAPlanSaysItsSecondLine(t *testing.T) {
	read := func(more string) (sayPlan, error) {
		return readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"Every evening.","fact":"None.",` + more + `}`))
	}
	for more, want := range map[string]time.Duration{`"quick":"At 8."`: 2 * time.Second, `"quick":"At 8.","quick_after":40`: 40 * time.Second} {
		p, err := read(more)
		if err != nil {
			t.Fatalf("%s: %v", more, err)
		}
		if q := p.quickLine(io.Discard); q == nil || q.after != want || q.text != "At 8." {
			t.Errorf("%s: %+v", more, q)
		}
	}
	if p, err := read(`"quick":""`); err != nil || p.quickLine(io.Discard) != nil {
		t.Errorf("a plan with no second line has one: %v", err)
	}
	for _, bad := range []string{`"quick_after":3`, `"quick_photo":true`, `"quick":"At 8.","quick_after":-1`, `"quick":"At 8.","quick_after":121`, `"quick":"At 8.","go_on":true`} {
		if _, err := read(bad); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}
