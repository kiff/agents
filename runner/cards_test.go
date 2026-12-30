package runner_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/show"
)

const whichCard = `{"type":"confirm","id":"which","text":"Which account?","options":[{"value":"live","label":"Live"},{"value":"test","label":"Test mode"}]}`

// A card the owner answers makes the run wait, as a hold does; its answer is
// the card's result when the run goes on, never text in the chat; and the
// chat's next run reads it as the runner's line, not the owner's words.
func TestACardWaitsForItsAnswerAsData(t *testing.T) {
	f := newFixture(t, use("s1", "show", whichCard), say("Pick one on the card."), say("Test mode it is."), say("Hello."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Connect my Stripe."})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || len(got.Requirements) != 1 {
		t.Fatalf("ran to %s with %+v, %v; want paused on the card", got.Status, got.Requirements, err)
	}
	q := got.Requirements[0]
	if !q.Card() || q.Exception != "" || !q.Expires.Equal(f.clock.now().Add(run.CardWait)) {
		t.Fatalf("waits on %+v; want a card for run.CardWait", q)
	}
	reqs := f.model.requests()
	if note := texts(reqs[len(reqs)-1].Messages); !slices.Contains(note, "user: "+agent.CardPauseNote) {
		t.Fatalf("the waiting turn was told %q", note)
	}

	answered, _ := show.Answer(show.Component{Type: "confirm", ID: "which", Options: []show.Option{{Value: "live", Label: "Live"}, {Value: "test", Label: "Test mode"}}}, json.RawMessage(`"test"`))
	result, _ := json.Marshal(answered)
	if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, q.CallID, result, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, q.CallID, result, f.clock.now()); err != run.ErrNotOpen {
		t.Fatalf("a second answer: %v; want ErrNotOpen", err)
	}
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("went on to %s, %v", got.Status, err)
	}
	reqs = f.model.requests()
	last := reqs[len(reqs)-1].Messages
	res := last[len(last)-1].Blocks[0]
	if res.Kind != model.ToolResult || res.CallID != "s1" || res.Result != `{"answer":"test","words":"Test mode"}` {
		t.Fatalf("the card's result was %+v", res)
	}
	for _, m := range last {
		for _, b := range m.Blocks {
			if m.Role == model.User && b.Kind == model.Text && strings.Contains(b.Text, "[confirm which]") {
				t.Fatalf("the answer reached the model as text: %q", b.Text)
			}
		}
	}
	if kinds := f.events(got); !slices.Contains(kinds, session.Answered) {
		t.Fatalf("recorded %v; want the answer", kinds)
	}

	// The chat's next message reads it as the runner's line.
	next := f.start(server.Start{Session: r.Session, Input: "hi"})
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if h := texts(reqs[len(reqs)-1].Messages); !slices.Contains(h, "assistant: "+agent.AnsweredMark+" confirm which: Test mode") {
		t.Fatalf("the next run read %q", h)
	}
}

// The owner's no to an approval goes back to the model with what it means, and
// is kept as they gave it; a later run in the chat reads what it means too:
// given the bare word, the model showed the same approval again at once.
func TestANoToAnApprovalSaysWhatItMeans(t *testing.T) {
	card := `{"type":"approval","id":"connect-mail","grant":"grt_1"}`
	f := newFixture(t, use("s1", "show", card), say("It's on the card."), say("What would you change?"), say("Hello."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Read my mail."})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || len(got.Requirements) != 1 {
		t.Fatalf("ran to %s with %+v, %v; want paused on the card", got.Status, got.Requirements, err)
	}
	answered, err := show.Answer(show.Component{Type: "approval", ID: "connect-mail", Grant: "grt_1"}, json.RawMessage(`"declined"`))
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := json.Marshal(answered)
	if string(kept) != `{"answer":"declined","words":"Declined"}` {
		t.Fatalf("the run keeps %s", kept)
	}
	if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, got.Requirements[0].CallID, kept, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("went on to %s, %v", got.Status, err)
	}
	means := show.Means("approval", json.RawMessage(`"declined"`))
	if means == "" {
		t.Fatal("a no means nothing")
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	var read struct {
		show.Answered
		Means string `json:"means"`
	}
	if res := last[len(last)-1].Blocks[0]; json.Unmarshal([]byte(res.Result), &read) != nil || string(read.Answer) != `"declined"` || read.Means != means {
		t.Fatalf("the model read %s", res.Result)
	}

	next := f.start(server.Start{Session: r.Session, Input: "hi"})
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if h := texts(reqs[len(reqs)-1].Messages); !slices.Contains(h, "assistant: "+agent.AnsweredMark+" approval connect-mail: Declined ("+means+")") {
		t.Fatalf("the next run read %q", h)
	}
}

// A card nobody answers stops waiting after run.CardWait: the run goes on
// with no answer, and never assumes one.
func TestAnUnansweredCardStopsWaiting(t *testing.T) {
	f := newFixture(t, use("s1", "show", whichCard), say("Pick one on the card."), say("I'll ask again later."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Connect my Stripe."})
	if got, _ := f.r.Execute(ctx, "t1", r.ID, nil); got.Status != run.Paused {
		t.Fatalf("ran to %s", got.Status)
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err == nil {
		t.Fatal("a card still waiting was continued")
	}
	f.clock.add(run.CardWait + time.Second)
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("went on to %s, %v", got.Status, err)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	if res := last[len(last)-1].Blocks[0]; res.Result != runner.NoAnswer {
		t.Fatalf("the card's result was %q", res.Result)
	}
}

// A run that goes on after a card's answer and then acts, as Setup does after
// its result is answered: the acting turn is stored under the continued
// run's claim, and the run finishes (Eval 40998275223).
func TestARunActsAfterACardsAnswerAndFinishes(t *testing.T) {
	f := newFixture(t, use("s1", "show", whichCard), say("Pick one on the card."), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Refunded."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Refund ch_1."})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused {
		t.Fatalf("ran to %s, %v", got.Status, err)
	}
	answered, _ := show.Answer(show.Component{Type: "confirm", ID: "which", Options: []show.Option{{Value: "live", Label: "Live"}, {Value: "test", Label: "Test mode"}}}, json.RawMessage(`"test"`))
	answered.AnsweredBy = "tafs cloud"
	result, _ := json.Marshal(answered)
	if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, got.Requirements[0].CallID, result, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	var acting *run.Turn
	f.refund.onCall = func() { acting = f.get(r.ID).Acting }
	got, err = f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed || got.Output != "Refunded." {
		t.Fatalf("went on to %s (%q, waits on %+v), %v", got.Status, got.Output, got.Requirements, err)
	}
	if acting == nil || len(got.Done) != 1 || got.Done[0].CallID != "c2" { // the answered card did nothing
		t.Fatalf("acting %v, done %+v", acting, got.Done)
	}
}

// What the owner types right after their yes is read once what they approved is
// handed over, whichever way that ended: made, refused, or with no answer in
// time. Until then it waits on the run, and the model is given the yes alone.
func TestAMessageRightAfterAYesIsReadOnceItsTafIsHandedOver(t *testing.T) {
	const (
		approval = `{"type":"approval","id":"approval-1","draft":"drf_7"}`
		result   = `{"type":"result","id":"result-1","taf":{"agent":"notes","name":"Meeting notes","draft":"drf_7","unscheduled":true,"kickoff":"List each action item."},"text":"Meeting notes is ready."}`
		next     = "and one for my invoices?"
	)
	for name, answer := range map[string]string{
		"made": `{"taf_id":"taf_1"}`, "refused": `{"failed":"Stripe didn't answer."}`, "no answer": "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, use("s1", "show", approval), say("It's on the card."), use("s2", "show", result), say("Now, your invoices."))
			f.extra = append(f.extra, show.New())
			r := f.start(server.Start{Input: "Take notes of my meetings."})
			got, err := f.r.Execute(ctx, "t1", r.ID, nil)
			if err != nil || got.Status != run.Paused {
				t.Fatalf("ran to %s, %v", got.Status, err)
			}
			answers := func(c show.Component, said string) {
				t.Helper()
				a, err := show.Answer(c, json.RawMessage(said))
				if err != nil {
					t.Fatal(err)
				}
				kept, _ := json.Marshal(a)
				open := got.Requirements[len(got.Requirements)-1]
				if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, open.CallID, kept, f.clock.now()); err != nil {
					t.Fatal(err)
				}
			}
			answers(show.Component{Type: "approval", ID: "approval-1", Draft: "drf_7"}, `"approved"`)
			if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, next, "", "", run.Requester{}, f.clock.now()); err != nil {
				t.Fatal(err)
			}
			if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Paused || !slices.Equal(written(got.Untaken()), []string{next}) {
				t.Fatalf("after the yes: %s, untaken %q, %v; want the result shown and the message where it was", got.Status, written(got.Untaken()), err)
			}
			for _, req := range f.model.requests() {
				if h := strings.Join(texts(req.Messages), "\n"); strings.Contains(h, next) {
					t.Fatalf("a turn before the hand-over read %q", h)
				}
			}
			if answer == "" {
				f.clock.add(run.CardWait + time.Second)
			} else {
				answers(show.Component{Type: "result", ID: "result-1", Taf: &show.Taf{Agent: "notes", Draft: "drf_7"}}, answer)
			}
			if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed || !slices.Equal(written(got.Taken()), []string{next}) || got.Turns != 4 {
				t.Fatalf("after the hand-over: %s in %d turns, taken %q, %v; want the message read with its answer", got.Status, got.Turns, written(got.Taken()), err)
			}
		})
	}
}

const approveCard = `{"type":"confirm","id":"install","text":"Install version 7?","options":[{"value":"approve","label":"Approve"},{"value":"decline","label":"Decline"}]}`

// The owner writing while a card waits sets the card aside: the card's result
// carries none of their words and approves nothing, and their words reach the
// model as their own turn after it, never as a tool's result, which the model
// reads as data. The chat's next run has their words as their turn and the
// card's line without them.
func TestWritingWhileACardWaitsIsTheOwnersOwnTurn(t *testing.T) {
	f := newFixture(t, use("s1", "show", approveCard), say("Approve it on the card."), say("Got it: only otto.de."), say("Hello."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Make version 7."})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || len(got.Requirements) != 1 || !got.Requirements[0].Card() {
		t.Fatalf("ran to %s with %+v, %v; want paused on the card", got.Status, got.Requirements, err)
	}
	q := got.Requirements[0]

	// As the server records it when the owner writes instead (wroteInstead).
	const wrote = "No, don't install that. Ask for mediamarkt.de and otto.de only."
	result, _ := json.Marshal(show.Answered{Answer: json.RawMessage("null"), Words: "In your words: “" + wrote + "”", Wrote: wrote})
	if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, q.CallID, result, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("went on to %s, %v", got.Status, err)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	turn := last[len(last)-1]
	if turn.Role != model.User {
		t.Fatalf("the last message is %s's", turn.Role)
	}
	var results, owner []string
	for _, b := range turn.Blocks {
		switch b.Kind {
		case model.ToolResult:
			results = append(results, b.Result)
		case model.Text:
			owner = append(owner, b.Text)
		}
	}
	if !slices.Equal(results, []string{agent.SetAside}) {
		t.Fatalf("the card's result was %q; want only %q", results, agent.SetAside)
	}
	for _, res := range results {
		if strings.Contains(res, "otto.de") || strings.Contains(strings.ToLower(res), "approve\"") {
			t.Fatalf("the card's result carries the owner's words or an approval: %q", res)
		}
	}
	if len(owner) == 0 || owner[len(owner)-1] != agent.OwnerWroteNote+wrote {
		t.Fatalf("the owner's own turn was %q; want their words last", owner)
	}
	kinds := f.events(got)
	if !slices.Contains(kinds, session.Answered) || !slices.Contains(kinds, session.OwnerMessage) {
		t.Fatalf("recorded %v; want the card set aside and the owner's message", kinds)
	}

	// The chat's next message: their words as their turn, the card's line without them.
	next := f.start(server.Start{Session: r.Session, Input: "hi"})
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	h := texts(reqs[len(reqs)-1].Messages)
	if !slices.Contains(h, "user: "+wrote) {
		t.Fatalf("the next run read %q; want the owner's words as their turn", h)
	}
	if !slices.Contains(h, "assistant: "+agent.AnsweredMark+" confirm install: "+agent.WroteInsteadLine) {
		t.Fatalf("the next run read %q; want the card's line without their words", h)
	}
	for _, line := range h {
		if strings.HasPrefix(line, "assistant: "+agent.AnsweredMark) && strings.Contains(line, "otto.de") {
			t.Fatalf("the card's line repeats the owner's words as data: %q", line)
		}
	}
}

const otherCard = `{"type":"confirm","id":"second","text":"Connect the second calendar?","options":[{"value":"approve","label":"Connect"},{"value":"decline","label":"Not now"}]}`

// One message written while two cards wait sets both aside, as the server
// records it, and the model reads the person's words once: one turn of
// theirs after both results, and one message of theirs on the record.
func TestOneMessageThatSetsTwoCardsAsideIsReadOnce(t *testing.T) {
	two := model.Reply{Blocks: []model.Block{
		{Kind: model.ToolUse, CallID: "s1", Tool: "show", Input: json.RawMessage(approveCard)},
		{Kind: model.ToolUse, CallID: "s2", Tool: "show", Input: json.RawMessage(otherCard)},
	}, Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
	f := newFixture(t, two, say("Using the two you have."), say("Hello."))
	f.extra = append(f.extra, show.New())
	r := f.start(server.Start{Input: "Set up the bookings."})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || len(got.Requirements) != 2 {
		t.Fatalf("ran to %s with %+v, %v; want paused on both cards", got.Status, got.Requirements, err)
	}
	owned := func(r run.Run) int {
		n := 0
		for _, k := range f.events(r) {
			if k == session.OwnerMessage {
				n++
			}
		}
		return n
	}
	before := owned(got)
	const wrote = "Use the two accounts I connected before."
	result, _ := json.Marshal(show.Answered{Answer: json.RawMessage("null"), Words: "In your words: “" + wrote + "”", Wrote: wrote})
	for _, q := range got.Requirements {
		if _, err := run.AnswerCard(ctx, f.runs, "t1", r.ID, q.CallID, result, f.clock.now()); err != nil {
			t.Fatal(err)
		}
	}
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("went on to %s, %v", got.Status, err)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	turn := last[len(last)-1]
	var results []string
	theirs := 0
	for _, b := range turn.Blocks {
		switch {
		case b.Kind == model.ToolResult:
			results = append(results, b.Result)
		case b.Kind == model.Text && strings.Contains(b.Text, wrote):
			theirs++
		}
	}
	if !slices.Equal(results, []string{agent.SetAside, agent.SetAside}) {
		t.Fatalf("the cards' results were %q; want both set aside", results)
	}
	if theirs != 1 {
		t.Fatalf("their words were given %d times; want once", theirs)
	}
	if said := owned(got) - before; said != 1 {
		t.Fatalf("recorded %d messages of theirs; want one", said)
	}
}
