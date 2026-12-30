package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What a yes began is watched to its end and held to its card: once where the card says that the taf works as soon as it's set
// up, and never where it doesn't.
func TestTheChatIsWatchedAfterTheYes(t *testing.T) {
	const before, end, after = "2026-12-21T09:00:03.000Z", "2026-12-21T09:00:04.000Z", "2026-12-21T09:00:06.000Z"
	was := weeklyThread{Said: []weeklyLine{{"owner", "List them, and every Monday."}, {"taf", "Set up."}},
		At: []string{"2026-12-21T09:00:00.000Z", "2026-12-21T09:00:02.000Z"}}
	working := weeklyThread{Said: was.Said, At: was.At, Working: true}
	saidAt := func(from, at string) weeklyThread {
		return weeklyThread{Said: append(was.Said[:2:2], weeklyLine{from, "Three payments came in this week."}), At: append(was.At[:2:2], at)}
	}
	told, early := saidAt("taf", after), saidAt("taf", before)
	run := func(states ...string) []selfRun {
		var rs []selfRun
		for _, s := range states {
			rs = append(rs, selfRun{Session: "sess-private", Status: s})
			if s == "COMPLETED" {
				rs[len(rs)-1].Answered = end
			}
		}
		return rs
	}
	for name, c := range map[string]struct {
		works bool
		runs  [][]selfRun
		chat  []weeklyThread
		log   string
		wrong string
		// had is how many messages the chat had at the hand-over: 2, unless one says otherwise.
		had int
	}{
		"it works once, and the chat says so": {true, [][]selfRun{nil, run("RUNNING"), run("COMPLETED")}, []weeklyThread{was, was, was, working, told},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "", 2},
		"it works once, and nobody is told": {true, [][]selfRun{nil, run("RUNNING"), run("COMPLETED")}, []weeklyThread{was},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 0 more message(s)", "had no word of it", 2},
		"its word is there at the first look": {true, [][]selfRun{run("COMPLETED")}, []weeklyThread{told},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "", 3},
		"what's there at the first look came before its end": {true, [][]selfRun{run("COMPLETED")}, []weeklyThread{early},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 0 more message(s)", "had no word of it", 3},
		"what Coach said came before its end, and is seen with it": {true, [][]selfRun{nil, run("RUNNING"), run("COMPLETED")}, []weeklyThread{was, was, early},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "had no word of it", 2},
		"its owner writes after it, and Coach doesn't": {true, [][]selfRun{run("COMPLETED")}, []weeklyThread{saidAt("owner", after)},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "had no word of it", 2},
		"it ends, and its own chat has no answer": {true, [][]selfRun{{{Session: "sess-private", Status: "COMPLETED"}}}, []weeklyThread{told},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "no answer of it", 2},
		"it waits for its hour":                {false, [][]selfRun{nil}, []weeklyThread{was}, "ran by itself 0 time(s); Coach's chat has 0 more", "", 2},
		"it works, and its card says it won't": {false, [][]selfRun{nil, nil, run("COMPLETED")}, []weeklyThread{was, was, told}, "1 time(s): COMPLETED; Coach's chat has 1 more", "its card says that it doesn't", 2},
		"it never works, and its card says so": {true, [][]selfRun{nil}, []weeklyThread{was}, "ran by itself 0 time(s)", "never began", 2},
		"it works twice":                       {true, [][]selfRun{run("COMPLETED"), run("COMPLETED", "COMPLETED")}, []weeklyThread{told}, "2 time(s): COMPLETED COMPLETED", "more than once", 2},
		"its first run fails":                  {true, [][]selfRun{run("ERROR")}, []weeklyThread{told}, "1 time(s): ERROR", "first run ended ERROR", 2},
		"its first run waits for a yes":        {true, [][]selfRun{run("PAUSED")}, []weeklyThread{was}, "1 time(s): PAUSED", "still going on", 2},
		"Coach never comes to an end":          {false, [][]selfRun{nil}, []weeklyThread{working}, "0 time(s)", "still going on", 2},
	} {
		chat, reads := &fakeChat{threads: c.chat}, 0
		runs := func(context.Context) ([]selfRun, error) {
			reads++
			return c.runs[min(reads, len(c.runs))-1], nil
		}
		var log, private strings.Builder
		err := sayStay(context.Background(), chat, "s1", c.had, c.works, runs, noWait, &log, &private)
		if (err == nil) != (c.wrong == "") || err != nil && !strings.Contains(err.Error(), c.wrong) {
			t.Errorf("%s: %v, want %q", name, err, c.wrong)
		}
		if !strings.Contains(log.String(), c.log) {
			t.Errorf("%s: the log says %q, want %q", name, log.String(), c.log)
		}
		if strings.Contains(log.String(), "payments") || strings.Contains(log.String(), "sess-private") {
			t.Errorf("%s: the public log has the chat's words or an id: %q", name, log.String())
		}
		if strings.Contains(log.String(), "1 more") != strings.Contains(private.String(), ": Three payments") || strings.Contains(private.String(), "Set up.") {
			t.Errorf("%s: what came after the yes is kept as %q", name, private.String())
		}
		over := c.wrong != "still going on" && c.wrong != "never began"
		if strings.Contains(private.String(), "nothing moved for 2m0s") != over {
			t.Errorf("%s: when it stopped looking is kept as %q", name, private.String())
		}
		if quiet := int(stayQuiet / stayEvery); reads < quiet || reads > int(stayMost/stayEvery)+1 {
			t.Errorf("%s: read %d times, want at least %d with nothing moving", name, reads, quiet)
		}
	}
	gone := errors.New("gone")
	if err := sayStay(context.Background(), &fakeChat{threads: []weeklyThread{was}}, "s1", 2, false, func(context.Context) ([]selfRun, error) { return nil, gone }, noWait, new(strings.Builder), new(strings.Builder)); !errors.Is(err, gone) {
		t.Errorf("a list that can't be read is taken for no run: %v", err)
	}
}

// The list says no end of a run, so it's read where the taf answered: once for each run that came to its end, and never for one at work.
func TestARunsEndIsWhenItsTafAnswered(t *testing.T) {
	status, reads := "RUNNING", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tafs/taf-1/runs":
			_, _ = fmt.Fprintf(w, `{"runs":[{"session":"s 9","status":%q}]}`, status)
		case "/v1/tafs/taf-1/conversation":
			reads++
			_, _ = w.Write([]byte(`{"messages":[{"session":"s 9","from":"owner","text":"Your hour.","at":"2026-12-21T09:00:01.000Z"},{"session":"s 9","from":"taf","text":"I look.","at":"2026-12-21T09:00:02.000Z"},
				{"session":"s 9","from":"taf","text":"Three came in.","at":"2026-12-21T09:00:04.000Z"},{"session":"s 9","from":"owner","text":"Thanks.","at":"2026-12-21T09:00:08.000Z"},
				{"session":"s 10","from":"taf","text":"Hello.","at":"2026-12-21T09:00:09.000Z"}]}`))
		default: // a job's run asked for as a chat of its own is among them: "no such chat"
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	runs := tafRuns(&client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}, "taf-1")
	for i, want := range []selfRun{{"s 9", "RUNNING", ""}, {"s 9", "COMPLETED", "2026-12-21T09:00:04.000Z"}, {"s 9", "COMPLETED", "2026-12-21T09:00:04.000Z"}} {
		status = want.Status
		if got, err := runs(context.Background()); err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("read %d: %+v, %v, want %+v", i, got, err, want)
		}
	}
	if reads != 1 {
		t.Errorf("the taf's chat was read %d times", reads)
	}
}

// What the card said is read off the one its person approved: a card they never answered, or that one of an app alone, says nothing.
func TestWhetherATafWorksAtSetupIsItsApprovedCards(t *testing.T) {
	const yes, no, unsaid = `,"at_setup":{"runs":true,"on":"this week's"}`, `,"at_setup":{"runs":false}`, ``
	draft := func(at, answer string) string {
		return `{"session":"s1","component":{"type":"approval","id":"a","draft":"d1"` + at + `},"answer":` + answer + `}`
	}
	const approved, open = `{"outcome":{}}`, `null`
	for name, c := range map[string]struct {
		cards string
		works bool
	}{
		"as soon as it's set up":         {draft(yes, approved), true},
		"at its hour alone":              {draft(no, approved), false},
		"not said":                       {draft(unsaid, approved), false},
		"the last one says":              {draft(yes, approved) + "," + draft(no, approved), false},
		"never answered":                 {draft(no, approved) + "," + draft(yes, open), false},
		"an app's own approval after it": {draft(yes, approved) + `,{"session":"s1","component":{"type":"approval","id":"b","grant":"g1"},"answer":{"outcome":{}}}`, true},
	} {
		th, err := threadOf([]byte(`{"components":[` + c.cards + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := worksAtSetup(th.Cards); got != c.works {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestStayIsSaidInThePlan(t *testing.T) {
	plan := func(more string) error {
		p, err := readSayPlan([]byte(`{"row":"r1","zone":"Europe/Paris","say":"List this week's payments.","fact":"Mine.","stay":true` + more + `}`))
		if err == nil && !p.Stay {
			return errors.New("not read")
		}
		return err
	}
	if err := plan(""); err != nil {
		t.Fatal(err)
	}
	if err := plan(`,"first_turn":true`); err == nil {
		t.Fatal("a run that ends at the first answer stays in the chat")
	}
}
