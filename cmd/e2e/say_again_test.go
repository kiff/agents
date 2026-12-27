package main

import (
	"context"
	"strings"
	"testing"
)

// The person says their one fact when they're asked. Said once more after a turn that set nothing up, it fails the run: the
// first such run read as green, over nine refusals and "nothing is set up".
func TestARunWhereThePersonSaysItAgainFails(t *testing.T) {
	inWords := func(words string) weeklyThread { return weeklyThread{Said: []weeklyLine{{"taf", words}}} }
	asked := weeklyThread{Cards: []weeklyThreadCard{card("questions", "q1")}}
	for name, c := range map[string]struct {
		chat  []weeklyThread
		again int
	}{
		"asked once, in words":                {[]weeklyThread{inWords("Which account?"), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 0},
		"asked in words, then nothing stood":  {[]weeklyThread{inWords("Which account?"), inWords("Nothing is set up."), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 1},
		"asked on a card, then nothing stood": {[]weeklyThread{asked, inWords("Nothing is set up."), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 1},
	} {
		chat := &fakeChat{threads: c.chat}
		f := sayFamily("")
		f.GoesOn = true
		r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if err != nil || r.Again != c.again {
			t.Errorf("%s: said again %d times, %v; wrote %q", name, r.Again, err, chat.sent)
		}
		var out strings.Builder
		if err := saidOnce(&out, r.Again); (err != nil) != (c.again > 0) || strings.Contains(out.String(), "SAID AGAIN") != (c.again > 0) {
			t.Errorf("%s: %v, printed %q", name, err, out.String())
		}
	}
}
