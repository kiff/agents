package agent_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/drafts"
	"github.com/kiff/agents/tool/show"
)

const questionsCard = `{"type":"questions","id":"q","text":"Two things first","questions":[{"id":"keep","text":"Keep the ones that ended?","options":[{"value":"a","label":"Yes"},{"value":"b","label":"No"}]}]}`

// stepNudged counts the requests whose last message is the step nudge.
func stepNudged(m *script) int {
	n := 0
	for _, r := range m.reqs {
		last := r.Messages[len(r.Messages)-1]
		if slices.ContainsFunc(last.Blocks, func(b model.Block) bool { return b.Text == agent.StepNudge }) {
			n++
		}
	}
	return n
}

// A turn that ends in words after the owner answered the agent's questions, with nothing shown or drafted since, is asked once
// more, read from its calls and cards and never from its words: told so, it makes the call it named. A turn that showed or
// drafted something, or ended after an approval's yes, isn't; and none is asked twice. Asked once more with nothing to add, what
// it said stands.
func TestATurnThatEndsInWordsAfterAnAnswerIsAskedOnceForItsStep(t *testing.T) {
	answer := `{"answer":{"keep":{"value":"a","own":"I don't know."}},"words":"I don't know."}`
	for name, c := range map[string]struct {
		card    string
		answer  string
		after   []model.Reply
		nudged  int
		drafted int
		text    string
	}{
		"a named step, then its call": {questionsCard, answer, []model.Reply{say("Next, I'll set up the new taf's rules for you to approve."), use("c2", drafts.Name, `{}`), say("Here are its rules.")}, 1, 1, "Here are its rules."},
		"asked once, never twice":     {questionsCard, answer, []model.Reply{say("Next, I'll set up its rules."), say("I'll do that next.")}, 1, 0, "I'll do that next."},
		"nothing to add":              {questionsCard, answer, []model.Reply{say("That's all it needs for now."), {Stop: model.EndTurn}}, 1, 0, "That's all it needs for now."},
		"a card shown since":          {questionsCard, answer, []model.Reply{use("c2", "show", stepsCard), say("Setting it up.")}, 0, 0, "Setting it up."},
		"a draft made since":          {questionsCard, answer, []model.Reply{use("c2", drafts.Name, `{}`), say("Its rules are drafted.")}, 0, 1, "Its rules are drafted."},
		"a draft refused since":       {questionsCard, answer, []model.Reply{use("c2", drafts.Name, `{}`), say("Next, I'll set up the new taf's rules for you to approve."), say("The rules couldn't be drafted: the shop's tool is missing.")}, 1, 1, "The rules couldn't be drafted: the shop's tool is missing."},
		"after an approval's yes":     {approvalCard, `{"answer":"approved","words":"Approved"}`, []model.Reply{say("It's set up.")}, 0, 0, "It's set up."},
	} {
		t.Run(name, func(t *testing.T) {
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			draft := &fakeTool{name: drafts.Name, access: tool.Write, gateway: true, result: tool.Result{Text: `{"draft":"drf_1"}`}}
			if strings.Contains(name, "refused") {
				// KIFF refused the draft: nothing was made, and the person meets the same stop.
				draft.result = tool.Result{Text: "the draft names a tool the shop doesn't have", IsError: true}
			}
			m := &script{replies: append([]model.Reply{use("c1", "show", c.card), say("Two things first.")}, c.after...)}
			a := newAgent(m, show.New(), draft)
			stored, s := paused(t, store, rec, a)
			// The card is answered as the app answers it (run.AnswerCard), which stamps when.
			stored.Requirements[len(stored.Requirements)-1].Answered = time.Now()
			out, _ := answers(t, store, rec, a, stored, s, c.answer)
			if got := stepNudged(m); got != c.nudged || out.Stepped != c.nudged {
				t.Errorf("asked once more %d times (Stepped %d), want %d", got, out.Stepped, c.nudged)
			}
			if draft.calls != c.drafted || out.Stop != agent.Answered || out.Text != c.text {
				t.Errorf("drafted %d, %+v; want %d and %q", draft.calls, out, c.drafted, c.text)
			}
		})
	}
}

// The recipe's own shape: one run shows a questions card, then a second once the first is answered, and after the second's
// answer in the person's own words it ends in words. The cards shown before that answer don't count, so it's asked once more,
// and makes the call it named.
func TestTheTurnAfterASecondAnswerIsAskedOnceForItsStep(t *testing.T) {
	const second = `{"type":"questions","id":"q2","text":"One more","questions":[{"id":"which","text":"Which mail?","options":[{"value":"a","label":"Outlook"},{"value":"b","label":"Gmail"}]}]}`
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	draft := &fakeTool{name: drafts.Name, access: tool.Write, gateway: true, result: tool.Result{Text: `{"draft":"drf_1"}`}}
	m := &script{replies: []model.Reply{
		use("c1", "show", questionsCard), say("Two things first."),
		use("c2", "show", second), say("One more."),
		say("Next, I'll set up the new taf's rules for you to approve."), use("c3", drafts.Name, `{}`), say("Here are its rules."),
	}}
	a := newAgent(m, show.New(), draft)
	stored, s := paused(t, store, rec, a)
	stored.Requirements[len(stored.Requirements)-1].Answered = time.Now()
	out, stored := answers(t, store, rec, a, stored, s, `{"answer":{"keep":{"value":"a"}},"words":"Yes"}`)
	if out.Stop != agent.Paused || out.Stepped != 0 {
		t.Fatalf("after the first answer: %+v; want the second card shown, and nothing asked", out)
	}
	stored.Requirements[len(stored.Requirements)-1].Answered = time.Now()
	out, _ = answers(t, store, rec, a, stored, s, `{"answer":{"which":{"own":"I don't know."}},"words":"I don't know."}`)
	if out.Stepped != 1 || stepNudged(m) != 1 || draft.calls != 1 || out.Text != "Here are its rules." {
		t.Errorf("after the second answer: %+v, asked %d, drafted %d; want one turn more and its draft", out, stepNudged(m), draft.calls)
	}
}
