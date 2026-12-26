package show

import (
	"strings"
	"testing"
)

// Somebody who says that they give the figure each time was asked how it's worked out, and the taf made from the answer
// stopped to ask which job the figure was for: a name it wanted for a field of words that the app lets a call leave out.
// Both sides are told: Coach what a question is for and what a taf starts on, the taf what it writes by itself. And
// what a tool lets out isn't always free of meaning: with no amount, some calls take the whole. So that is still asked,
// and a taf that can't ask stops there. What its person asked to have written is never dropped in silence.
func TestNobodyIsAskedForWordsThatOnlyDescribeTheWork(t *testing.T) {
	coach := New().Spec()
	taf, mute := New(AskCoach, AskOwner).Spec(), New(AskCoach).Spec()
	const neverGuessed = "How much, to whom and which one you never guess or leave out: when neither the request nor what you can look up says, "
	for _, c := range []struct{ who, words, says string }{
		{"Coach, of a question", coach.Description, "Ask only what their words leave open and the job can't be done without: what they said they give with each request is settled"},
		{"Coach, of a new taf's instructions", string(coach.InputSchema), "It starts on what the owner said they give with each request, and names nothing more to wait for."},
		{"Coach, of what a taf writes", string(coach.InputSchema), "Words that only describe the work (a title, a note) it writes from the request, with what the owner asked to have written there. How much, to whom and which one it never guesses"},
		{"a taf, of its question", taf.Description, "are never such a thing: go on without asking."},
		{"a taf, of what it writes", taf.Description, "you write from the request, or leave out where the tool lets you."},
		{"a taf, of what it was asked to write", taf.Description, "is part of the job: if you can't find it, go on, and say in your answer that it's missing."},
		{"a taf, of what it asks for", taf.Description, neverGuessed + "ask."},
		{"a taf that can't ask, of what it writes", mute.Description, "is part of the job: if you can't find it, go on, and say in your answer that it's missing."},
		{"a taf that can't ask, of what it stops at", mute.Description, neverGuessed + "do nothing with it, and say in your answer what's missing."},
	} {
		if !strings.Contains(c.words, c.says) {
			t.Errorf("%s isn't told: %q", c.who, c.says)
		}
	}
	if strings.Contains(mute.Description, neverGuessed+"ask") {
		t.Error("a taf with no question of its own is told to ask one")
	}
}
