package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// What a yes began is watched to its end and held to its card: once where the card says that the taf works as soon as it's set
// up, and never where it doesn't.
func TestTheChatIsWatchedAfterTheYes(t *testing.T) {
	was := weeklyThread{Said: []weeklyLine{{"owner", "List them, and every Monday."}, {"taf", "Set up."}}}
	working := weeklyThread{Said: was.Said, Working: true}
	told := weeklyThread{Said: append(was.Said[:2:2], weeklyLine{"taf", "Three payments came in this week."})}
	run := func(states ...string) []selfRun {
		var rs []selfRun
		for _, s := range states {
			rs = append(rs, selfRun{Session: "sess-private", Status: s})
		}
		return rs
	}
	for name, c := range map[string]struct {
		works bool
		runs  [][]selfRun
		chat  []weeklyThread
		log   string
		wrong string
	}{
		"it works once, and the chat says so": {true, [][]selfRun{nil, run("RUNNING"), run("COMPLETED")}, []weeklyThread{was, was, was, working, told},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", ""},
		"it works once, and nobody is told": {true, [][]selfRun{nil, run("RUNNING"), run("COMPLETED")}, []weeklyThread{was},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 0 more message(s)", "had no word of it"},
		"what Coach said came before its end": {true, [][]selfRun{nil, run("RUNNING"), run("RUNNING"), run("COMPLETED")}, []weeklyThread{was, was, told},
			"ran by itself 1 time(s): COMPLETED; Coach's chat has 1 more message(s)", "had no word of it"},
		"it waits for its hour":                {false, [][]selfRun{nil}, []weeklyThread{was}, "ran by itself 0 time(s); Coach's chat has 0 more", ""},
		"it works, and its card says it won't": {false, [][]selfRun{nil, nil, run("COMPLETED")}, []weeklyThread{was, was, told}, "1 time(s): COMPLETED; Coach's chat has 1 more", "its card says that it doesn't"},
		"it never works, and its card says so": {true, [][]selfRun{nil}, []weeklyThread{was}, "ran by itself 0 time(s)", "never began"},
		"it works twice":                       {true, [][]selfRun{run("COMPLETED"), run("COMPLETED", "COMPLETED")}, []weeklyThread{told}, "2 time(s): COMPLETED COMPLETED", "more than once"},
		"its first run fails":                  {true, [][]selfRun{run("ERROR")}, []weeklyThread{told}, "1 time(s): ERROR", "first run ended ERROR"},
		"its first run waits for a yes":        {true, [][]selfRun{run("PAUSED")}, []weeklyThread{was}, "1 time(s): PAUSED", "still going on"},
		"Coach never comes to an end":          {false, [][]selfRun{nil}, []weeklyThread{working}, "0 time(s)", "still going on"},
	} {
		chat, reads := &fakeChat{threads: c.chat}, 0
		runs := func(context.Context) ([]selfRun, error) {
			reads++
			return c.runs[min(reads, len(c.runs))-1], nil
		}
		var log, private strings.Builder
		err := sayStay(context.Background(), chat, "s1", 2, c.works, runs, noWait, &log, &private)
		if (err == nil) != (c.wrong == "") || err != nil && !strings.Contains(err.Error(), c.wrong) {
			t.Errorf("%s: %v, want %q", name, err, c.wrong)
		}
		if !strings.Contains(log.String(), c.log) {
			t.Errorf("%s: the log says %q, want %q", name, log.String(), c.log)
		}
		if strings.Contains(log.String(), "payments") || strings.Contains(log.String(), "sess-private") {
			t.Errorf("%s: the public log has the chat's words or an id: %q", name, log.String())
		}
		if last := c.chat[len(c.chat)-1]; len(last.Said) > 2 != strings.Contains(private.String(), "taf: Three payments") || strings.Contains(private.String(), "Set up.") {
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
		p, err := readSayPlan([]byte(`{"zone":"Europe/Paris","say":"List this week's payments.","fact":"Mine.","stay":true` + more + `}`))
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
