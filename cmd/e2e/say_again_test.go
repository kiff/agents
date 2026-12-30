package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// The person says their one fact when they're asked. Where Coach then ends with nothing to answer, a fair try stops, and never
// says it once more: saying it again is helping Coach along, and the first run that did so read as green, over nine refusals
// and "nothing is set up".
func TestARunWhereThePersonSaysItAgainFails(t *testing.T) {
	inWords := func(words string) weeklyThread { return weeklyThread{Said: []weeklyLine{{"taf", words}}} }
	asked := weeklyThread{Cards: []weeklyThreadCard{card("questions", "q1")}}
	yesOrNo := card("confirm", "which-app")
	yesOrNo.Card.Options = []option{{Value: "stripe_new", Label: "Yes, use Stripe"}, {Value: "other", Label: "No, another app"}}
	for name, c := range map[string]struct {
		chat  []weeklyThread
		again int
	}{
		"asked once, in words":                {[]weeklyThread{inWords("Which account?"), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 0},
		"asked in words, then nothing stood":  {[]weeklyThread{inWords("Which account?"), inWords("Nothing is set up."), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 1},
		"asked yes or no, then nothing stood": {[]weeklyThread{{Cards: []weeklyThreadCard{yesOrNo}}, inWords("Nothing is set up."), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 1},
		"asked on a card, then nothing stood": {[]weeklyThread{asked, inWords("Nothing is set up."), {Cards: []weeklyThreadCard{handedBack(t, "r1", "job-deposits")}}}, 1},
	} {
		chat := &fakeChat{threads: c.chat}
		f := sayFamily("")
		f.GoesOn, f.InWords = true, true
		r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{version: "v1"}, f, "t1", noWait)
		if (c.again > 0) != errors.Is(err, errSaidItAlready) || c.again == 0 && err != nil || r.Again != c.again {
			t.Errorf("%s: stopped %d times, %v; wrote %q", name, r.Again, err, chat.sent)
		}
		for i, line := range chat.sent {
			if slices.Contains(chat.sent[:i], line) {
				t.Errorf("%s: said %q twice", name, line)
			}
		}
		var out strings.Builder
		if err := saidOnce(&out, r.Again); (err != nil) != (c.again > 0) || strings.Contains(out.String(), "STOPPED HERE") != (c.again > 0) {
			t.Errorf("%s: %v, printed %q", name, err, out.String())
		}
	}
}

// Somebody who has no more to say than their one fact says it when they're asked, and never again: one of eight turns said the
// same thing six times more, and its page read as if Coach had gone round. Answered on a card, they've said it there.
func TestNobodySaysItASecondTime(t *testing.T) {
	said := card("questions", "q1")
	said.Answered = true
	other := card("questions", "q0")
	other.Session = "another"
	after := func() weeklyThread {
		return weeklyThread{Said: []weeklyLine{{"taf", "A shop's address is the one thing missing."}}, Cards: []weeklyThreadCard{other, said}}
	}
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{card("questions", "q1")}}, after(), after(), after(), after()}}
	f := sayFamily("")
	f.InWords, f.MaxTurn = true, 8
	r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
	if !errors.Is(err, errSaidItAlready) || r.Again != 1 || len(chat.sent) != 0 || r.Turns != 2 {
		t.Errorf("%v after %d turns, said again %d times, wrote %q", err, r.Turns, r.Again, chat.sent)
	}
	if n := asked(r.Chat, r.Session); n != 1 {
		t.Errorf("counted %d question cards of one", n)
	}
}
