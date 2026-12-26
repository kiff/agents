package show

import (
	"strings"
	"testing"
)

// Somebody who says that they give the figure each time was asked how it's worked out, and the taf made from the answer
// stopped to ask which job the figure was for: a name it wanted for a field of words that the app lets a call leave out.
// Both sides are told: Coach what a question is for and what a taf starts on, the taf what it writes by itself. And
// what a tool lets out isn't always free of meaning: with no amount, some calls take the whole. So that is still asked.
func TestNobodyIsAskedForWordsThatOnlyDescribeTheWork(t *testing.T) {
	coach := New().Spec()
	taf := New(AskCoach, AskOwner).Spec()
	for _, c := range []struct{ who, words, says string }{
		{"Coach, of a question", coach.Description, "Ask only what their words leave open and the job can't be done without: what they said they give with each request is settled"},
		{"Coach, of a new taf's instructions", string(coach.InputSchema), "It starts on what the owner said they give with each request, and names nothing more to wait for."},
		{"Coach, of what a taf writes", string(coach.InputSchema), "Words that only describe the work (a title, a note) it writes from the request. How much, to whom and which one it never guesses"},
		{"the taf, of what it writes", taf.Description, "write them from the request, or leave them out where the tool lets you, and go on."},
		{"the taf, of what it asks for", taf.Description, "How much, to whom and which one you never guess or leave out so: when neither the request nor what you can look up says, ask."},
	} {
		if !strings.Contains(c.words, c.says) {
			t.Errorf("%s isn't told: %q", c.who, c.says)
		}
	}
	// A taf that can't ask is told nothing of asking.
	if s := New(AskCoach).Spec().Description; strings.Contains(s, "never guess") {
		t.Error("a taf with no question of its own is told when to ask one")
	}
}
