package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// readTool is a read-only tool through KIFF's gateway.
type readTool struct {
	name, answer string
	calls        int
}

func (r *readTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: r.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (r *readTool) Access() tool.Access { return tool.Read }
func (r *readTool) Gateway() bool       { return true }
func (r *readTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	r.calls++
	return tool.Result{Text: r.answer}, nil
}

// panelTool shows the owner a component naming a grant, and says where each
// grant the session's components name stands now (a tool.Stater).
type panelTool struct {
	shown [][]json.RawMessage // what each State was given
}

func (p *panelTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "panel", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (p *panelTool) Access() tool.Access { return tool.Own }
func (p *panelTool) Gateway() bool       { return true }
func (p *panelTool) Shows() bool         { return true }
func (p *panelTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "shown", Component: json.RawMessage(`{"type":"approval","id":"a1","grant":"g1"}`)}, nil
}
func (p *panelTool) State(_ context.Context, shown []json.RawMessage) (string, error) {
	p.shown = append(p.shown, shown)
	var b strings.Builder
	for _, g := range tool.Named(shown, "grant", 8) {
		b.WriteString("grant " + g + ": connected")
	}
	return b.String(), nil
}

// lastAsk is the text of the user message that ends req: the run's input,
// with its preface.
func lastAsk(req model.Request) string {
	m := req.Messages[len(req.Messages)-1]
	var parts []string
	for _, b := range m.Blocks {
		if b.Kind == model.Text {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// keeping is the fixture with a read tool, its agent keeping a chat's reads
// for an hour idle and four hours at most, and a sealer.
func keeping(t *testing.T, replies ...model.Reply) (*fixture, *readTool) {
	f := newFixture(t, replies...)
	read := &readTool{name: "get_charge", answer: "charge ch_1: 50.00 EUR, refunded 0"}
	f.extra = []tool.Tool{read}
	d := registrytest.Definition("t1", "rae")
	d.Keep[session.KeptRead] = session.Rule{Keep: session.UntilIdle, Retention: time.Hour, Max: 4 * time.Hour}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	f.r.Sealer = &session.KeySealer{Keys: session.MemoryKeys()}
	return f, read
}

func (f *fixture) execute(r run.Run) run.Run {
	f.t.Helper()
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

// A chat's next message reads what was said, never what a tool returned:
// nothing of a read is kept, and each chat run is told to name what a
// follow-up acts on.
func TestAChatsNextRunReadsWhatWasSaidNotWhatToolsReturned(t *testing.T) {
	f, _ := keeping(t, use("c1", "get_charge", `{"charge":"ch_1"}`), say("It's 50 € (charge ch_1)."), say("Refunding ch_1."))
	r1 := f.execute(f.start(server.Start{Input: "how much was ch_1?"}))
	f.clock.add(10 * time.Minute)
	f.execute(f.start(server.Start{Session: r1.Session, Input: "refund it"}))

	reqs := f.model.requests()
	if !strings.HasSuffix(reqs[0].System, runner.NamesNote) {
		t.Fatalf("a chat run isn't told to name what a follow-up acts on: %q", reqs[0].System)
	}
	second := reqs[2]
	for _, m := range second.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text+b.Result, "refunded 0") {
				t.Fatalf("the next message carries a tool's result: %+v", b)
			}
		}
	}
	if !strings.Contains(fmt.Sprint(second.Messages), "It's 50 € (charge ch_1).") {
		t.Fatal("the next message doesn't read what was said")
	}
	if ask := lastAsk(second); !strings.HasSuffix(ask, "refund it") {
		t.Fatalf("the input comes last: %q", ask)
	}
	if slices.Contains(f.events(r1), session.KeptRead) {
		t.Fatal("a read was kept")
	}
	// What the owner sees of the run is unchanged: their message, not the preface.
	_, events, err := f.store.Read(ctx, "t1", r1.Session)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		var b agent.TextBody
		if e.Kind == session.OwnerMessage && json.Unmarshal(e.Body, &b) == nil && b.Text != "how much was ch_1?" && b.Text != "refund it" {
			t.Fatalf("the owner's message was recorded as %q", b.Text)
		}
	}
}

// What a taf said that it couldn't read is no answer to the next message: it's told, in every chat, to look again. Only
// to look: nothing that sends, changes or pays is made again on this word.
func TestAChatLooksAgainForWhatItCouldntRead(t *testing.T) {
	const again = "What you wrote that you couldn't read, open or find was so then: asked for it again, look again before you say you can't."
	f, _ := keeping(t, use("c1", "get_charge", `{"charge":"ch_1"}`), say("I can't read inside that file yet."), say("Looking."))
	r1 := f.execute(f.start(server.Start{Input: "what's the total?"}))
	f.clock.add(10 * time.Minute)
	f.execute(f.start(server.Start{Session: r1.Session, Input: "what's the total?"}))
	next := f.model.requests()[2]
	if !strings.Contains(fmt.Sprint(next.Messages), "I can't read inside that file yet.") || !strings.Contains(next.System, again) {
		t.Fatalf("the next message reads the old no, and isn't told to look again: %q", next.System)
	}
	if !strings.Contains(runner.NamesNoteCards, again) {
		t.Fatalf("a chat with cards isn't told to look again: %q", runner.NamesNoteCards)
	}
}

// An agent that shows the owner cards (Setup, Coach) is never told to name
// things by an id, which its own instructions forbid: its chats end with the
// note that names them as the owner knows them. A taf's chats keep the ids.
func TestAChatThatShowsCardsNamesThingsByNameNeverByID(t *testing.T) {
	f, _ := keeping(t, say("Shown."))
	f.extra = append(f.extra, &panelTool{})
	f.execute(f.start(server.Start{Input: "connect my desk"}))
	s := f.model.requests()[0].System
	if !strings.HasSuffix(s, runner.NamesNoteCards) || strings.Contains(s, runner.NamesNote) {
		t.Fatalf("a chat with cards isn't told to name things by name: %q", s)
	}
	if strings.Contains(runner.NamesNoteCards, "by its id") || !strings.Contains(runner.NamesNoteCards, "never by an id") {
		t.Fatalf("the cards' note asks for ids: %q", runner.NamesNoteCards)
	}
}

func TestAJobsRunIsNotToldAboutFollowUps(t *testing.T) {
	f, _ := keeping(t, say("done"))
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "reconcile"}))
	if s := f.model.requests()[0].System; strings.Contains(s, runner.NamesNote) {
		t.Fatalf("a job's run was told about follow-ups: %q", s)
	}
}

func TestARunIsToldWhereWhatItsChatShowedStandsNow(t *testing.T) {
	f := newFixture(t, use("c1", "panel", `{}`), say("Approve the connection."), say("Connected, so next…"))
	panel := &panelTool{}
	f.extra = []tool.Tool{panel}
	r := f.execute(f.start(server.Start{Input: "set up refunds"}))
	f.execute(f.start(server.Start{Session: r.Session, Input: "[approval a1] approved"}))

	ask := lastAsk(f.model.requests()[2])
	if !strings.Contains(ask, runner.StateNote) || !strings.Contains(ask, "grant g1: connected") {
		t.Fatalf("the run after the approval wasn't told where the grant stands: %q", ask)
	}
	if !strings.HasSuffix(ask, "[approval a1] approved") {
		t.Fatalf("the owner's answer comes last: %q", ask)
	}
	// The first run's chat had shown nothing yet: no state, no lookup.
	if first := lastAsk(f.model.requests()[0]); strings.Contains(first, runner.StateNote) {
		t.Fatalf("the first run got a state with nothing shown: %q", first)
	}
}

func TestEarlierRunsThatNoLongerFitAreSummarised(t *testing.T) {
	long := func(s string) string { return s + strings.Repeat(" and more", 20) } // about 50 tokens each
	f := newFixture(t, say("one"), say("two"), say("three"), say("SUMMARY of one and two"), say("four"), say("five"))
	d := registrytest.Definition("t1", "rae")
	d.History, d.HistoryTokens = 50, 130
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	var runs []run.Run
	r := f.execute(f.start(server.Start{Input: long("refund up to 50 € each, 100 € a day")}))
	runs = append(runs, r)
	for _, in := range []string{long("b"), long("c"), long("d")} {
		runs = append(runs, f.execute(f.start(server.Start{Session: r.Session, Input: in})))
	}
	reqs := f.model.requests()
	if reqs[3].System != agent.SummarySystem || len(reqs[3].Tools) != 0 {
		t.Fatalf("the fourth run's first call isn't a summary: system %q, %d tools", reqs[3].System, len(reqs[3].Tools))
	}
	if !strings.Contains(lastAsk(reqs[3]), "refund up to 50 € each") || !strings.Contains(lastAsk(reqs[3]), "Owner: b") {
		t.Fatalf("the summary wasn't asked of the first two runs: %q", lastAsk(reqs[3]))
	}
	got := texts(reqs[4].Messages)
	want := []string{"user: " + runner.SummaryNote + "\n\nSUMMARY of one and two", "user: " + runner.OpeningNote + long("refund up to 50 € each, 100 € a day"),
		"user: " + long("c"), "assistant: three", "user: " + long("d")}
	if !slices.Equal(got, want) {
		t.Fatalf("the run after the summary saw\n%q\nwant\n%q", got, want)
	}
	_, events, err := f.store.ReadRun(ctx, "t1", r.Session, runs[3].ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(events, func(e session.Event) bool { return e.Kind == session.Summary })
	if i < 0 {
		t.Fatal("the summary wasn't recorded")
	}
	var s session.SummaryBody
	_ = json.Unmarshal(events[i].Body, &s)
	if s.Through != runs[1].ID || s.Runs != 2 || s.Opening != long("refund up to 50 € each, 100 € a day") {
		t.Fatalf("the summary covers through %q (%d runs), opening %q; want the second run, 2", s.Through, s.Runs, s.Opening)
	}
	if got, want := f.get(runs[3].ID).Cost, int64(2*(3000+1500)); got != want {
		t.Fatalf("the run costs %d, want the summary's cost counted too: %d", got, want)
	}

	// The next run starts from the summary, and doesn't summarise again.
	f.execute(f.start(server.Start{Session: r.Session, Input: long("e")}))
	reqs = f.model.requests()
	if len(reqs) != 6 || reqs[5].System == agent.SummarySystem {
		t.Fatalf("%d calls; the fifth run summarised again", len(reqs))
	}
	if got := texts(reqs[5].Messages); got[0] != "user: "+runner.SummaryNote+"\n\nSUMMARY of one and two" || !slices.Contains(got, "assistant: four") {
		t.Fatalf("the fifth run saw %q", got)
	}
}

func TestASummaryThatFailsSaysTheEarlierPartIsMissing(t *testing.T) {
	long := func(s string) string { return s + strings.Repeat(" and more", 20) }
	f := newFixture(t, say("one"), say("two"), model.Reply{Stop: model.Refused}, say("three"))
	d := registrytest.Definition("t1", "rae")
	d.History, d.HistoryTokens = 50, 60
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	r := f.execute(f.start(server.Start{Input: long("a")}))
	f.execute(f.start(server.Start{Session: r.Session, Input: long("b")}))
	f.execute(f.start(server.Start{Session: r.Session, Input: long("c")}))
	got := texts(f.model.requests()[3].Messages)
	if got[0] != "user: "+runner.DroppedNote || got[1] != "user: "+runner.OpeningNote+long("a") {
		t.Fatalf("after a failed summary, the run saw %q", got)
	}
}

// A chat's next run marks for the cache exactly where the run before put its
// history's end, so it reads that prefix back even after a long run: each
// call a run made adds a line to the history, and the provider looks back
// only 20 blocks from a breakpoint (after a long run, Coach's
// next one rewrote the whole history).
func TestTheNextRunReadsBackWhereTheRunBeforeCached(t *testing.T) {
	many := model.Reply{Stop: model.CallTools}
	for i := range 24 {
		many.Blocks = append(many.Blocks, model.Block{Kind: model.ToolUse, CallID: fmt.Sprintf("c%d", i), Tool: "get_charge", Input: json.RawMessage(fmt.Sprintf(`{"charge":"ch_%d"}`, i))})
	}
	f := newFixture(t, say("Hello."), many, say("Checked all 24."), say("Glad to help."))
	f.extra = []tool.Tool{statelessRead{}}
	r1 := f.execute(f.start(server.Start{Input: "hi"}))
	f.execute(f.start(server.Start{Session: r1.Session, Input: "check them all"}))
	f.execute(f.start(server.Start{Session: r1.Session, Input: "thanks"}))

	reqs := f.model.requests()
	if len(reqs) != 4 {
		t.Fatalf("%d model turns", len(reqs))
	}
	two, three := reqs[1], reqs[3]
	if two.HistoryPrev != 0 || two.HistoryEnd != 2 {
		t.Fatalf("the second run's history ends at %d, the one before's at %d", two.HistoryEnd, two.HistoryPrev)
	}
	if three.HistoryPrev != two.HistoryEnd || three.HistoryEnd != 4 {
		t.Fatalf("the third run marks %d and %d; the run before cached up to %d", three.HistoryPrev, three.HistoryEnd, two.HistoryEnd)
	}
	if !reflect.DeepEqual(three.Messages[:three.HistoryPrev], two.Messages[:two.HistoryEnd]) {
		t.Fatalf("what the third run marks isn't what the second cached:\n%+v\n%+v", three.Messages[:three.HistoryPrev], two.Messages[:two.HistoryEnd])
	}
	added := 0
	for _, m := range three.Messages[three.HistoryPrev:three.HistoryEnd] {
		added += len(m.Blocks)
	}
	if added <= 20 {
		t.Fatalf("the long run added %d blocks to the history: the test needs more than 20", added)
	}
}

// statelessRead is a read through KIFF's gateway that keeps nothing: a turn's
// reads run at once.
type statelessRead struct{}

func (statelessRead) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "get_charge", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (statelessRead) Access() tool.Access { return tool.Read }
func (statelessRead) Gateway() bool       { return true }
func (statelessRead) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "50.00 EUR"}, nil
}

// A message sent while the chat's run waits on a card (the owner's approval,
// a question) starts a run of its own, and that run reads what was said in
// the waiting one: the owner's words and the agent's, never its tool calls.
// Coach answered "I don't have the earlier context" to "fix that too", said
// beside the improvement it had just drafted and was waiting on (16 Dec).
func TestAMessageBesideAWaitingCardReadsWhatWasSaidInItsRun(t *testing.T) {
	f := newFixture(t, use("s1", "show", whichCard), say("Pick one on the card: Live or Test mode."), say("Both, then."))
	f.extra = append(f.extra, show.New())
	r1 := f.start(server.Start{Input: "Connect my Stripe."})
	if got, err := f.r.Execute(ctx, "t1", r1.ID, nil); err != nil || got.Status != run.Paused {
		t.Fatalf("ran to %s, %v; want paused on the card", got.Status, err)
	}
	f.clock.add(time.Minute)
	f.execute(f.start(server.Start{Session: r1.Session, Input: "fix that too"}))

	reqs := f.model.requests()
	second := fmt.Sprint(reqs[len(reqs)-1].Messages)
	for _, said := range []string{"Connect my Stripe.", "Pick one on the card: Live or Test mode."} {
		if !strings.Contains(second, said) {
			t.Fatalf("the run beside the waiting card doesn't read %q: %s", said, second)
		}
	}
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolUse || b.Kind == model.ToolResult || strings.Contains(b.Text, "[called]") || strings.Contains(b.Text, "[shown]") {
				t.Fatalf("the waiting run's call or card reached the next run: %+v", b)
			}
		}
	}
	if ask := lastAsk(reqs[len(reqs)-1]); !strings.HasSuffix(ask, "fix that too") {
		t.Fatalf("the input comes last: %q", ask)
	}
	// The waiting run still waits on its card: reading it doesn't go on with it or end it.
	if got, err := f.runs.Get(ctx, "t1", r1.ID); err != nil || got.Status != run.Paused {
		t.Fatalf("the waiting run is %s, %v; want still paused", got.Status, err)
	}
}

// A run waiting on a card is never summarised over while it waits: with two
// messages sent beside it and history too long to keep, the summary stops
// before the waiting run. So once the card is answered and the run ends, the
// next message still reads what it did.
func TestASummaryNeverPassesARunWaitingOnACard(t *testing.T) {
	long := func(s string) string { return s + strings.Repeat(" and more", 20) } // about 50 tokens each
	replies := []model.Reply{say("one"), use("s1", "show", whichCard), say("Pick one on the card.")}
	for i := range 12 {
		replies = append(replies, say(fmt.Sprintf("noted %d", i)))
	}
	f := newFixture(t, replies...)
	f.extra = append(f.extra, show.New())
	d := registrytest.Definition("t1", "rae")
	d.History, d.HistoryTokens = 50, 110
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	first := f.execute(f.start(server.Start{Input: long("hello")}))
	w := f.start(server.Start{Session: first.Session, Input: long("connect my Stripe")})
	got, err := f.r.Execute(ctx, "t1", w.ID, nil)
	if err != nil || got.Status != run.Paused {
		t.Fatalf("ran to %s, %v; want paused on the card", got.Status, err)
	}
	q := got.Requirements[0]
	for _, in := range []string{long("a"), long("b")} {
		f.clock.add(time.Minute)
		f.execute(f.start(server.Start{Session: first.Session, Input: in}))
		// Each message beside the card reads what was said in the waiting run: the case this exists for.
		if got := lastRunRequest(f); !strings.Contains(got, "connect my Stripe") || !strings.Contains(got, "Pick one on the card.") {
			t.Fatalf("the message %q beside the card doesn't read the waiting run: %s", in[:1], got)
		}
	}
	_, events, err := f.store.Read(ctx, "t1", first.Session)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		var s session.SummaryBody
		if e.Kind == session.Summary && json.Unmarshal(e.Body, &s) == nil && s.Through != first.ID {
			t.Fatalf("a summary covers through %q while %q waits; want none past the run before it", s.Through, w.ID)
		}
	}

	// The card answered, the waiting run ends with its outcome, and the next message reads it.
	answered, _ := show.Answer(show.Component{Type: "confirm", ID: "which", Options: []show.Option{{Value: "live", Label: "Live"}, {Value: "test", Label: "Test mode"}}}, json.RawMessage(`"test"`))
	result, _ := json.Marshal(answered)
	if _, err := run.AnswerCard(ctx, f.runs, "t1", w.ID, q.CallID, result, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	done, err := f.r.Execute(ctx, "t1", w.ID, nil)
	if err != nil || done.Status != run.Completed || done.Output == "" {
		t.Fatalf("the card's run went on to %s with %q, %v", done.Status, done.Output, err)
	}
	before := len(f.model.requests())
	f.clock.add(time.Minute)
	f.execute(f.start(server.Start{Session: first.Session, Input: "and now?"}))
	var read strings.Builder
	for _, req := range f.model.requests()[before:] {
		read.WriteString(fmt.Sprint(req.Messages))
	}
	if !strings.Contains(read.String(), done.Output) {
		t.Fatalf("the message after the card's run doesn't read what it said (%q): %s", done.Output, read.String())
	}
}

// Only a chat reads a waiting run's words: a job's next run in the same
// session doesn't, since nobody spoke beside it.
func TestAJobsNextRunDoesNotReadARunWaitingInItsSession(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting on the owner."), say("Done."))
	r := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "refund order 42"})
	if got := f.pause(r); got.Status != run.Paused {
		t.Fatalf("ran to %s; want paused on the held refund", got.Status)
	}
	if s, _, err := f.store.Read(ctx, "t1", r.Session); err != nil || s.Kind == session.KindChat || !slices.Contains(s.Held, r.ID) {
		t.Fatalf("the job's session is %+v, %v; want a job's, holding the run", s, err)
	}
	f.clock.add(time.Minute)
	f.execute(f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Session: r.Session, Input: "reconcile"}))
	reqs := f.model.requests()
	if got := fmt.Sprint(reqs[len(reqs)-1].Messages); strings.Contains(got, "refund order 42") || strings.Contains(got, "Waiting on the owner.") {
		t.Fatalf("a job's next run read the waiting run: %s", got)
	}
}

// A run waiting on the owner that started after this one isn't its history:
// only what was said before this run started is read.
func TestARunDoesNotReadAWaitingRunThatStartedAfterIt(t *testing.T) {
	f := newFixture(t, say("Hello."), use("s1", "show", whichCard), say("Pick one on the card: Live or Test mode."), say("Fixed."))
	f.extra = append(f.extra, show.New())
	first := f.execute(f.start(server.Start{Input: "hi"}))
	f.clock.add(time.Minute)
	earlier := f.start(server.Start{Session: first.Session, Input: "fix that too"})
	f.clock.add(time.Minute)
	later := f.start(server.Start{Session: first.Session, Input: "Connect my Stripe."})
	if got, err := f.r.Execute(ctx, "t1", later.ID, nil); err != nil || got.Status != run.Paused {
		t.Fatalf("ran to %s, %v; want paused on the card", got.Status, err)
	}
	f.execute(earlier)
	reqs := f.model.requests()
	if got := fmt.Sprint(reqs[len(reqs)-1].Messages); strings.Contains(got, "Connect my Stripe.") || strings.Contains(got, "Pick one on the card") {
		t.Fatalf("a run read a waiting run that started after it: %s", got)
	}
}

// lastRunRequest is what the latest run itself was sent, a summary's call aside.
func lastRunRequest(f *fixture) string {
	reqs := f.model.requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].System != agent.SummarySystem {
			return fmt.Sprint(reqs[i].Messages)
		}
	}
	return ""
}

// A waiting run too long to read beside what's newer is left out, and so is
// every newer run that no longer fits: none of them is summarised while it
// waits, so the summary never passes it.
func TestNothingAfterAWaitingRunTooLongToReadIsSummarised(t *testing.T) {
	long := func(s string, n int) string { return s + strings.Repeat(" and more", n) }
	replies := []model.Reply{say("one"), use("s1", "show", whichCard), say(long("Pick one on the card", 40))}
	for i := range 16 {
		replies = append(replies, say(fmt.Sprintf("noted %d", i)))
	}
	f := newFixture(t, replies...)
	f.extra = append(f.extra, show.New())
	d := registrytest.Definition("t1", "rae")
	d.History, d.HistoryTokens = 50, 110
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	first := f.execute(f.start(server.Start{Input: long("hello", 20)}))
	w := f.start(server.Start{Session: first.Session, Input: long("connect my Stripe", 60)})
	if got, err := f.r.Execute(ctx, "t1", w.ID, nil); err != nil || got.Status != run.Paused {
		t.Fatalf("ran to %s, %v; want paused on the card", got.Status, err)
	}
	var after []string
	for _, in := range []string{"c", "d", "e", "f"} {
		f.clock.add(time.Minute)
		after = append(after, f.execute(f.start(server.Start{Session: first.Session, Input: long(in, 20)})).ID)
	}
	_, events, err := f.store.Read(ctx, "t1", first.Session)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		var s session.SummaryBody
		if e.Kind == session.Summary && json.Unmarshal(e.Body, &s) == nil && (s.Through == w.ID || slices.Contains(after, s.Through)) {
			t.Fatalf("a summary covers through %q while %q waits; want none at or after it", s.Through, w.ID)
		}
	}
}
