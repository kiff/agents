package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

const (
	approvalCard = `{"type":"approval","id":"approval-1","draft":"drf_7"}`
	resultCard   = `{"type":"result","id":"result-1","taf":{"agent":"notes","name":"Meeting action items","draft":"drf_7","unscheduled":true,"kickoff":"List each action item."},"text":"Meeting action items is ready."}`
	stepsCard    = `{"type":"steps","id":"plan-1","title":"Setting it up","steps":[{"label":"Approve it","status":"done"},{"label":"Set it up","status":"active"}]}`
)

// answers continues a's paused run with text as its card's result: what the owner, or the service, answered.
func answers(t *testing.T, store *memory.Store, rec *session.Recorder, a agent.Agent, stored run.Run, s session.Session, text string) (agent.Outcome, run.Run) {
	t.Helper()
	call := stored.Requirements[len(stored.Requirements)-1].CallID
	r, err := rec.Resume(member(), s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := agent.Continue(member(), a, r, nil, stored, []agent.ToolResultBody{{CallID: call, Tool: "show", Result: tool.Result{Text: text}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Stop == agent.Paused {
		if err := r.Pause(member()); err != nil {
			t.Fatal(err)
		}
	}
	stored.Requirements, stored.Paused, stored.Turns = out.Requirements, out.Turn, out.Turns
	return out, stored
}

// step is a tool that reads its call's context and, while it goes, does during.
type step struct {
	fakeTool
	told   []bool // whether each call was told that a message waits
	during func()
}

func (s *step) Call(ctx context.Context, in json.RawMessage) (tool.Result, error) {
	s.told = append(s.told, tool.SteeringWaitsFrom(ctx)(ctx))
	if s.during != nil {
		s.during()
	}
	return s.fakeTool.Call(ctx, in)
}

func newStep() *step {
	return &step{fakeTool: fakeTool{name: "step", access: tool.Read, result: tool.Result{Text: "ok"}}}
}

// writes is an owner's messages that wait on a run: Steer takes them once.
type writes struct{ waiting []string }

func (w *writes) on(a agent.Agent) agent.Agent {
	a.Steer = func(context.Context) ([]run.Steering, error) {
		took := written(w.waiting...)
		w.waiting = nil
		return took, nil
	}
	a.SteerWaiting = func(context.Context) bool { return len(w.waiting) > 0 }
	return a
}

// read says whether the model read text in its request n, the owner's note beside it.
func read(m *script, n int, text string) bool {
	for _, msg := range m.reqs[n].Messages {
		for _, b := range msg.Blocks {
			if b.Kind == model.Text && strings.Contains(b.Text, agent.SteerNote+text) {
				return true
			}
		}
	}
	return false
}

// What the owner approved is handed over before the agent reads what they typed after the yes: it waits from the approved
// card to the hand-over's answer, whatever that answer is, with every call between them, a plan's step included.
func TestWhatWasApprovedIsHandedOverBeforeTheNextMessage(t *testing.T) {
	for name, ended := range map[string]string{
		"made":        `{"answer":{"taf_id":"taf_1"},"words":"Set up"}`,
		"failed":      `{"answer":{"failed":"Stripe didn't answer."},"words":"Not set up"}`,
		"no answer":   "The owner didn't answer this card.",
		"first check": `{"answer":{"taf_id":"taf_1","check":"the first look failed"},"words":"Set up"}`,
	} {
		t.Run(name, func(t *testing.T) {
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			m := &script{replies: []model.Reply{
				use("c1", "show", approvalCard), say("Waiting for your yes."),
				use("c2", "show", stepsCard),
				use("c3", "show", resultCard),
				say("Set up, and which Thursday one?"),
			}}
			said := &writes{}
			a := said.on(newAgent(m, show.New()))
			stored, s := paused(t, store, rec, a)
			said.waiting = []string{"and my two Thursday ones?"}
			out, stored := answers(t, store, rec, a, stored, s, `{"answer":"approved","words":"Approved"}`)
			if out.Stop != agent.Paused || len(m.reqs) != 4 || len(said.waiting) != 1 {
				t.Fatalf("after the yes: %+v, %d turns, waiting %v; want the hand-over shown and the message where it was", out, len(m.reqs), said.waiting)
			}
			for n := 2; n < 4; n++ {
				if read(m, n, "and my two Thursday ones?") {
					t.Fatalf("turn %d read the next message before the hand-over", n+1)
				}
			}
			out, _ = answers(t, store, rec, a, stored, s, ended)
			if out.Stop != agent.Answered || !read(m, 4, "and my two Thursday ones?") || len(said.waiting) != 0 {
				t.Fatalf("after the hand-over: %+v, still waiting %v; want the message read at once", out, said.waiting)
			}
		})
	}
}

// A card that a service answers is told to nobody: no turn of the model goes to what the run waits for, and no line says it.
// One that the owner answers beside it is told, as always.
func TestAWaitThatAServiceEndsIsToldToNobody(t *testing.T) {
	yes := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Set it up."}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "show", Input: []byte(approvalCard)}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: `{"answer":"approved","words":"Approved"}`}}},
	}
	const question = `{"type":"confirm","id":"when","text":"Mondays?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}]}`
	for name, c := range map[string]struct {
		cards []string
		says  string
	}{
		"the hand-over alone":        {[]string{resultCard}, ""},
		"a question of the owner's":  {[]string{question}, "I'm waiting for you."},
		"the two of them, in a turn": {[]string{resultCard, question}, "I'm waiting for you."},
	} {
		t.Run(name, func(t *testing.T) {
			var shown model.Reply
			for i, card := range c.cards {
				u := use(fmt.Sprintf("s%d", i), "show", card)
				u.Blocks = append(shown.Blocks, u.Blocks...)
				shown = u
			}
			m := &script{replies: []model.Reply{shown, say("I'm waiting for you.")}}
			_, r := start(t, session.KindChat)
			out, _, err := agent.Run(member(), newAgent(m, show.New()), r, yes, "Go on.", nil)
			if err != nil || out.Stop != agent.Paused || len(out.Requirements) != len(c.cards) {
				t.Fatalf("%+v, %v; want it to wait for each card", out, err)
			}
			turns := 1
			if c.says != "" {
				turns = 2
			}
			if out.Text != c.says || len(m.reqs) != turns {
				t.Errorf("said %q in %d turns; want %q in %d", out.Text, len(m.reqs), c.says, turns)
			}
		})
	}
}

// Anything but a yes that has a hand-over to come leaves the next message where it was read before: at the next checkpoint.
func TestOnlyAYesWithItsHandOverToComeHoldsTheNextMessage(t *testing.T) {
	for name, c := range map[string]struct{ card, answer string }{
		"a no":                    {approvalCard, `{"answer":"declined","words":"Declined"}`},
		"no answer":               {approvalCard, "The owner didn't answer this card."},
		"a yes that failed":       {approvalCard, `{"answer":"failed","words":"Not approved"}`},
		"a connection's approval": {`{"type":"approval","id":"approval-1","grant":"grt_1"}`, `{"answer":"approved","words":"Approved"}`},
	} {
		t.Run(name, func(t *testing.T) {
			store := memory.New()
			rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			m := &script{replies: []model.Reply{use("c1", "show", c.card), say("Waiting for your yes."), say("As you say.")}}
			said := &writes{}
			a := said.on(newAgent(m, show.New()))
			stored, s := paused(t, store, rec, a)
			said.waiting = []string{"make it Tuesday"}
			if out, _ := answers(t, store, rec, a, stored, s, c.answer); out.Stop != agent.Answered || !read(m, 2, "make it Tuesday") {
				t.Fatalf("%+v; want the message read at once", out)
			}
		})
	}
}

// What stands between the yes and the hand-over ends no wait: a card show refused, a connection's own approval or sign-in,
// a card asked in the same turn as the approval. A question asked after the yes, once answered, does.
func TestOnlyACardAnsweredAfterTheYesEndsTheWait(t *testing.T) {
	yes := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Set it up."}}},
		{Role: model.Assistant, Blocks: []model.Block{
			{Kind: model.ToolUse, CallID: "c1", Tool: "show", Input: []byte(approvalCard)},
			{Kind: model.ToolUse, CallID: "c2", Tool: "show", Input: []byte(`{"type":"confirm","id":"when","text":"Mondays?","options":[{"value":"y","label":"Yes"},{"value":"n","label":"No"}]}`)},
		}},
		{Role: model.User, Blocks: []model.Block{
			{Kind: model.ToolResult, CallID: "c1", Tool: "show", Result: `{"answer":"approved","words":"Approved"}`},
			{Kind: model.ToolResult, CallID: "c2", Tool: "show", Result: `{"answer":"y","words":"Yes"}`},
		}},
	}
	for name, c := range map[string]struct {
		card  string
		res   model.Block
		waits bool
	}{
		"refused":       {resultCard, model.Block{Result: "result result-1 can't be shown", IsError: true}, true},
		"still waiting": {resultCard, model.Block{Result: "shown: result result-1", State: tool.StateAwaiting}, true},
		"steps":         {stepsCard, model.Block{Result: "shown: steps plan-1"}, true},
		"a connection":  {`{"type":"approval","id":"a2","grant":"grt_1"}`, model.Block{Result: `{"answer":"approved","words":"Approved"}`}, true},
		"a sign-in":     {`{"type":"sign_in","id":"s1","grant":"grt_1","service":"Stripe"}`, model.Block{Result: `{"answer":"signed in","words":"Signed in"}`}, true},
		"a question":    {`{"type":"confirm","id":"which","text":"Which?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}`, model.Block{Result: `{"answer":"a","words":"A"}`}, false},
		"handed over":   {resultCard, model.Block{Result: `{"answer":{"taf_id":"taf_1"},"words":"Set up"}`}, false},
	} {
		c.res.Kind, c.res.CallID, c.res.Tool = model.ToolResult, "c3", "show"
		msgs := append(slices.Clone(yes),
			model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c3", Tool: "show", Input: []byte(c.card)}}},
			model.Message{Role: model.User, Blocks: []model.Block{c.res}})
		if got := agent.HandsOver(msgs); got != c.waits {
			t.Errorf("%s: waits %v, want %v", name, got, c.waits)
		}
	}
	if !agent.HandsOver(yes) {
		t.Error("a card answered with the approval ended the wait")
	}
}

// With no hand-over shown after the yes, the message is read once the agent has answered, before the run ends: it's never
// left behind. And what's written from then on is read at the next checkpoint.
func TestAMessageAfterAYesWithNoHandOverIsReadBeforeTheEnd(t *testing.T) {
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	said := &writes{}
	look := newStep()
	m := &script{replies: []model.Reply{
		use("c1", "show", approvalCard), say("Waiting for your yes."),
		say("Approved."),
		use("c2", "step", `{}`), say("Both done."),
	}}
	a := said.on(newAgent(m, show.New(), look))
	stored, s := paused(t, store, rec, a)
	r, err := rec.Resume(member(), s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	said.waiting = []string{"make it Tuesday"}
	out, msgs, err := agent.Continue(member(), a, r, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "show", Result: tool.Result{Text: `{"answer":"approved","words":"Approved"}`}}}, nil)
	if err != nil || out.Stop != agent.Answered || read(m, 2, "make it Tuesday") || len(said.waiting) != 1 {
		t.Fatalf("%+v, %v, waiting %v; want the answer first, the message still there", out, err, said.waiting)
	}
	look.during = func() { said.waiting = []string{"and Thursday"} }
	if out, _, err = agent.More(member(), a, r, msgs, out, nil); err != nil || out.Text != "Both done." || !read(m, 3, "make it Tuesday") || !read(m, 4, "and Thursday") {
		t.Fatalf("%+v, %v; want the message read, and the next one at its checkpoint", out, err)
	}
}

// A yes of an earlier run holds nothing in the next one, and Stop is heard while a message waits for a hand-over.
func TestAnEarlierYesHoldsNothingAndStopIsHeard(t *testing.T) {
	history := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Set it up."}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c0", Tool: "show", Input: []byte(approvalCard)}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c0", Result: `{"answer":"approved","words":"Approved"}`}}},
	}
	said := &writes{waiting: []string{"make it Tuesday"}}
	m := &script{replies: []model.Reply{say("Tuesday it is.")}}
	_, r := start(t, session.KindChat)
	if _, _, err := agent.Run(context.Background(), said.on(newAgent(m, show.New())), r, history, "Go on.", nil); err != nil || !read(m, 0, "make it Tuesday") {
		t.Fatalf("%v; want the message read at the first checkpoint", err)
	}

	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	m = &script{replies: []model.Reply{use("c1", "show", approvalCard), say("Waiting for your yes.")}}
	a := said.on(newAgent(m, show.New()))
	stored, s := paused(t, store, rec, a)
	said.waiting = []string{"no, stop"}
	a.Cancel = func(context.Context) (bool, error) { return true, nil }
	if out, _ := answers(t, store, rec, a, stored, s, `{"answer":"approved","words":"Approved"}`); out.Stop != agent.Cancelled || len(said.waiting) != 1 {
		t.Fatalf("%+v, waiting %v; want it stopped, the message not taken", out, said.waiting)
	}
}

// A step that waits on the owner isn't cut short for a message that waits for the hand-over: the model isn't given it yet.
func TestAMessageHeldForAHandOverCutsNoStepShort(t *testing.T) {
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	said := &writes{}
	look := newStep()
	m := &script{replies: []model.Reply{
		use("c1", "show", approvalCard), say("Waiting for your yes."),
		use("c2", "step", `{}`), use("c3", "show", resultCard), say("Setting it up."),
	}}
	a := said.on(newAgent(m, show.New(), look))
	stored, s := paused(t, store, rec, a)
	said.waiting = []string{"make it Tuesday"}
	if out, _ := answers(t, store, rec, a, stored, s, `{"answer":"approved","words":"Approved"}`); out.Stop != agent.Paused {
		t.Fatalf("%+v; want the hand-over shown", out)
	}
	if len(look.told) != 1 || look.told[0] {
		t.Fatalf("the step was told %v; want it left alone", look.told)
	}
	if read(m, 3, "make it Tuesday") {
		t.Fatal("the message was read before the hand-over")
	}
}
