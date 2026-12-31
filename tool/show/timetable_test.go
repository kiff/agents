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
// from its check or its being timed. A timed taf's says it can't keep to only what's new; a checked one's, only what's new
// since the yes; a timetable no words fit is said to be one, with its fields, and never in words of Coach's.
func TestANewTafsDraftReadsBackWhatItWillDo(t *testing.T) {
	yes := true
	for name, c := range map[string]struct {
		taf      Taf
		want     []string
		wantNone []string
	}{
		"timed, daily": {Taf{Cron: "0 20 * * *", Timed: &yes},
			[]string{"it works every day at 20:00, in the owner's own time", "each run reads everything that's there and is told nothing of what's new", "so it can't keep to only what's new: that takes a check"},
			[]string{"each run gets only what's new"}},
		"a check, weekdays": {Taf{Cron: "0 9 * * 1-5", Check: &Check{Tool: "t", Cursor: "received"}},
			[]string{"it works weekdays at 09:00", "each run gets only what's new since the owner's yes, and nothing older"},
			[]string{"everything that's there"}},
		"a check that takes the queue": {Taf{Cron: "0 9 * * *", Check: &Check{Tool: "t", Cursor: "received", First: "all"}},
			[]string{"its first run gets everything its read lists then"}, nil},
		"hourly": {Taf{Cron: "0 * * * *", Timed: &yes},
			[]string{"it works every hour, in the owner's own time", "each run reads everything that's there"},
			[]string{"can't say in words"}},
		"no words": {Taf{Cron: "0 20-23 * * *", Timed: &yes},
			[]string{"on a timetable the card can't say in words (0 20-23 * * *)", "draft one of the forms it can say"},
			[]string{"every hour"}},
		"once": {Taf{Once: "2027-01-07T09:00"},
			[]string{"it works once, on 2027-01-07T09:00, in the owner's own time."}, []string{"each run"}},
		"unscheduled": {Taf{Unscheduled: true},
			[]string{"it has no timetable, and works when they write to it"}, []string{"each run"}},
	} {
		for _, typ := range []string{"approval", "result"} {
			taf := c.taf
			got := readsBack(Component{Type: typ, Taf: &taf})
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("%s, %s: %q, want %q", name, typ, got, w)
				}
			}
			for _, w := range c.wantNone {
				if strings.Contains(got, w) {
					t.Errorf("%s, %s: %q says %q", name, typ, got, w)
				}
			}
		}
	}
	if got := readsBack(Component{Type: "questions"}); got != "" {
		t.Errorf("a component with no new taf reads back %q", got)
	}
}
