package show

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// A new taf's timetable reads, for Coach, in the words its card uses: the shared cases (testdata/cron-words.json, tafs
// cloud's own), and none for a timetable no words fit.
func TestATimetableReadsAsItsCardSaysIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/cron-words.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct{ Cron, Words string }
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Cases) == 0 {
		t.Fatalf("cases: %v", err)
	}
	for _, c := range file.Cases {
		if got := cronWords(c.Cron); got != c.Words {
			t.Errorf("%q reads %q, want %q", c.Cron, got, c.Words)
		}
	}
}

// What Coach is told to say of a new taf is what it drafted: its timetable in the card's words, and what each run gets,
// from its check, its approval's first run, or its being timed. A timed taf's says it can't keep to only what's new; a
// checked one's, only what's new since the yes, unless its approval works at setup on what's there; a result's, that its
// first run is as its approval said; a timetable no words fit is said to be one, with its fields.
func TestANewTafsDraftReadsBackWhatItWillDo(t *testing.T) {
	yes := true
	check := &Check{Tool: "t", Cursor: "received"}
	for name, c := range map[string]struct {
		card     Component
		want     []string
		wantNone []string
	}{
		"timed, daily": {Component{Type: "approval", Taf: &Taf{Cron: "0 20 * * *", Timed: &yes}},
			[]string{"it works every day at 20:00, in the owner's own time", "each run reads everything that's there and is told nothing of what's new", "so it can't keep to only what's new: that takes a check"},
			[]string{"each run gets only what's new"}},
		"a check, no first run": {Component{Type: "approval", AtSetup: &AtSetup{Runs: false}, Taf: &Taf{Cron: "0 9 * * 1-5", Check: check}},
			[]string{"it works weekdays at 09:00", "each run gets only what's new since the owner's yes, and nothing older"},
			[]string{"everything"}},
		"a check that works at setup": {Component{Type: "approval", AtSetup: &AtSetup{Runs: true, On: "this week's orders"}, Taf: &Taf{Cron: "0 20 * * *", Check: check}},
			[]string{"its first run, as soon as it's set up, gets everything its read lists then, and each run after only what's new since the last"},
			[]string{"nothing older"}},
		"a result with a check": {Component{Type: "result", Taf: &Taf{Cron: "0 9 * * *", Check: check}},
			[]string{"its first run is as its approval said, and each run after gets only what's new since the last"},
			[]string{"nothing older"}},
		"an approval's own cron": {Component{Type: "approval", Cron: "0 9 * * 1-5"},
			[]string{"it works weekdays at 09:00, in the owner's own time."}, []string{"each run"}},
		"hourly": {Component{Type: "approval", Taf: &Taf{Cron: "0 * * * *", Timed: &yes}},
			[]string{"it works every hour, in the owner's own time", "each run reads everything that's there"},
			[]string{"can't say in words"}},
		"no words": {Component{Type: "approval", Taf: &Taf{Cron: "0 20-23 * * *", Timed: &yes}},
			[]string{"on a timetable the card can't say in words (0 20-23 * * *)", "draft one of the forms it can say"},
			[]string{"every hour"}},
		"once": {Component{Type: "result", Taf: &Taf{Once: "2027-01-07T09:00"}},
			[]string{"it works once, on 2027-01-07T09:00, in the owner's own time."}, []string{"each run"}},
		"unscheduled": {Component{Type: "result", Taf: &Taf{Unscheduled: true}},
			[]string{"it has no timetable, and works when they write to it"}, []string{"each run"}},
	} {
		got := readsBack(c.card)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q, want %q", name, got, w)
			}
		}
		for _, w := range c.wantNone {
			if strings.Contains(got, w) {
				t.Errorf("%s: %q says %q", name, got, w)
			}
		}
	}
	for _, c := range []Component{{Type: "questions"}, {Type: "result"}, {Type: "approval", Draft: "d"}} {
		if got := readsBack(c); got != "" {
			t.Errorf("%s with no time reads back %q", c.Type, got)
		}
	}
}
