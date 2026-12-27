package show

import (
	"strings"
	"testing"
)

// Somebody who says that they give the figure each time was asked how it's worked out, and the taf made from the answer
// stopped to ask which job the figure was for: a name it wanted for a field of words that the app lets a call leave out.
// Both sides are told: Coach what a question is for and what a taf starts on, the taf what it writes by itself. And
// what a tool lets out isn't always free of meaning: with no amount, some calls take the whole. So that is still asked,
// and a taf that can't ask stops there. A draft that its person sends themselves is asked about no further: an app requires
// a field that they never think of, and they can change it there. What its person asked to have written is never dropped in silence.
func TestNobodyIsAskedForWordsThatOnlyDescribeTheWork(t *testing.T) {
	coach := New().Spec()
	taf, mute := New(AskCoach, AskOwner).Spec(), New(AskCoach).Spec()
	const neverGuessed = "How much (a tax or a discount changes it), to whom and which one you never guess or leave out: when neither the request nor what you can look up says, "
	const draft = "take a usual value for anything else it needs, and say in your answer which you took, since they can still change it there; a date of theirs is never such a value."
	for _, c := range []struct{ who, words, says string }{
		{"Coach, of a question", coach.Description, "Ask only what their words leave open and the job can't be done without: what they said they give with each request is settled"},
		{"Coach, of a new taf's instructions", string(coach.InputSchema), "It starts on what the owner said they give with each request, and names nothing more to wait for."},
		{"Coach, of what a taf writes", string(coach.InputSchema), "Words that only describe the work (a title, a note) it writes from the request, with what the owner asked to have written there. How much (a tax or a discount changes it), to whom and which one it never guesses"},
		{"a taf, of its question", taf.Description, "are never such a thing, nor what a draft of theirs takes a usual value for: go on without asking."},
		{"a taf, of what it writes", taf.Description, "you write from the request, or leave out where the tool lets you."},
		{"a taf, of what it was asked to write", taf.Description, "is part of the job: if you can't find it, go on, and say in your answer that it's missing."},
		{"a taf, of what it asks for", taf.Description, neverGuessed + "ask."},
		{"a taf that can't ask, of what it writes", mute.Description, "is part of the job: if you can't find it, go on, and say in your answer that it's missing."},
		{"a taf that can't ask, of what it stops at", mute.Description, neverGuessed + "do nothing with it, and say in your answer what's missing."},
		{"Coach, of what a draft needs", coach.Description, "stays a draft that they send or finish themselves, anything else it needs isn't asked, here or at each job"},
		{"Coach, of what a usual value never is", coach.Description, "That's never so of how much (a tax or a discount changes it), to whom, which one or a date of theirs;"},
		{"Coach, of instructions that make a draft", string(coach.InputSchema), "How much (a tax or a discount changes it), to whom and which one it never guesses. Where what it makes stays a draft that they send or finish themselves, it takes a usual value for anything else it needs, but for a date of theirs, and says which it took"},
		{"a taf, of a draft", taf.Description, draft},
		{"a taf that can't ask, of a draft", mute.Description, draft},
	} {
		if !strings.Contains(c.words, c.says) {
			t.Errorf("%s isn't told: %q", c.who, c.says)
		}
	}
	if strings.Contains(mute.Description, neverGuessed+"ask") {
		t.Error("a taf with no question of its own is told to ask one")
	}
}
