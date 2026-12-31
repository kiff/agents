package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

var standNow = time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)

func standingCard(id string, answered bool) run.Requirement {
	q := run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"` + id + `"}`), Kind: run.KindCard,
		Expires: standNow.Add(run.CardWait), Standing: standNow.Add(-time.Minute)}
	if answered {
		q.Answered, q.Result = standNow, json.RawMessage(`{"answer":"y"}`)
	}
	return q
}

// A card that stood from an earlier turn has its call's result already: answered since, its answer comes as an entry of
// its own after the turn's results, never a second result of its call; still standing, nothing new is said of it. A card
// whose call is in the paused turn's reply gets its result there, as always.
func TestACardThatStoodIsAnsweredAsAnEntryOfItsOwn(t *testing.T) {
	a := Agent{Now: func() time.Time { return standNow }}
	r := run.Run{ID: "r1", Paused: &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{
		{Kind: model.Text, Text: "Not yet: the card is still open."},
		{Kind: model.ToolUse, CallID: "c3", Tool: "show"},
	}}}, Requirements: []run.Requirement{standingCard("c1", true), standingCard("c2", false),
		{CallID: "c3", Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"c3"}`), Kind: run.KindCard, Expires: standNow.Add(run.CardWait), Answered: standNow, Result: json.RawMessage(`{"answer":"n"}`)}}}
	held := []ToolResultBody{
		{CallID: "c1", Tool: "show", Result: tool.Result{Text: "Approved, as they chose."}},
		{CallID: "c2", Tool: "show", Result: tool.Result{Text: "Not answered yet."}},
		{CallID: "c3", Tool: "show", Result: tool.Result{Text: "No, as they chose."}},
	}
	out, err := a.merge(r, held)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Kind != model.ToolResult || out[0].CallID != "c3" {
		t.Fatalf("the results: %+v", out)
	}
	if e := out[1]; e.Kind != model.Text || !strings.HasPrefix(e.Text, StoodAnswered) || !strings.Contains(e.Text, "c1") || !strings.Contains(e.Text, "Approved, as they chose.") {
		t.Errorf("the entry of the card that stood: %+v", e)
	}
	for _, b := range out {
		if strings.Contains(b.Text+b.Result, "Not answered yet.") {
			t.Errorf("a card still standing was said again: %+v", b)
		}
	}

	// One whose wait ran out says so, and says nothing was approved; one the run took back says nothing more.
	lapsed := standingCard("c4", false)
	lapsed.Expires = standNow.Add(-time.Second)
	taken := standingCard("c5", false)
	taken.TakenBack = standNow
	r.Requirements = append(r.Requirements, lapsed, taken)
	held = append(held, ToolResultBody{CallID: "c4", Tool: "show", Result: tool.Result{Text: "The owner didn't answer this card."}},
		ToolResultBody{CallID: "c5", Tool: "show", Result: tool.Result{Text: "Taken back."}})
	out, err = a.merge(r, held)
	if err != nil || len(out) != 3 || !strings.HasPrefix(out[2].Text, StoodLapsed) || !strings.Contains(out[2].Text, "c4") {
		t.Errorf("a lapsed card and one taken back: %+v %v", out, err)
	}
}

// A turn taken for a message while cards stood, and ended with an answer, pauses again in that turn on the cards that
// still stand; a turn that paused on more waits for those too; any other end ends the run as it would have.
func TestAWokenTurnPausesAgainOnTheCardsThatStand(t *testing.T) {
	a := Agent{Now: func() time.Time { return standNow }}
	r := run.Run{ID: "r1", Requirements: []run.Requirement{standingCard("c1", false), standingCard("c2", true)}}
	reply := model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: "It isn't done yet: the card waits for you."}}}
	msgs := []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "is it done?"}}}, reply}
	ctx := context.Background()

	out, _, err := a.standStill(ctx, nil, r, msgs, Outcome{Stop: Answered}, nil)
	if err != nil || out.Stop != Paused || out.Turn == nil || len(out.Requirements) != 1 || out.Requirements[0].CallID != "c1" {
		t.Fatalf("an answered turn: %+v %v", out, err)
	}
	if b := out.Turn.Reply.Blocks; len(b) != 1 || b[0].Text != reply.Blocks[0].Text {
		t.Errorf("it paused in %+v", out.Turn.Reply)
	}

	newCard := run.Requirement{CallID: "c9", Tool: "show", Kind: run.KindCard}
	out, _, _ = a.standStill(ctx, nil, r, msgs, Outcome{Stop: Paused, Requirements: []run.Requirement{newCard}}, nil)
	if len(out.Requirements) != 2 || out.Requirements[0].CallID != "c9" || out.Requirements[1].CallID != "c1" {
		t.Errorf("a turn that paused on more: %+v", out.Requirements)
	}

	// A run at its cap or out of room takes no turn more: it ends, and its cards with it.
	for _, stop := range []Stop{Cancelled, CostCap, TurnCap, TooLong, Refused} {
		if out, _, _ := a.standStill(ctx, nil, r, msgs, Outcome{Stop: stop}, nil); out.Stop != stop || len(out.Requirements) != 0 {
			t.Errorf("%s: %+v", stop, out)
		}
	}
	if out, _, _ := a.standStill(ctx, nil, run.Run{}, msgs, Outcome{Stop: Answered}, nil); out.Stop != Answered {
		t.Errorf("a run with no card standing paused: %+v", out)
	}
}

func shown(id, input string) run.Requirement {
	return run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(input), Kind: run.KindCard, Expires: standNow.Add(run.CardWait), Standing: standNow.Add(-time.Minute)}
}

// A card that stands is taken back by its id, and the turn pauses again without it; an approval isn't taken back, and
// stands; an id that doesn't wait is refused, naming those that do. A run where only approvals stand has no such tool.
func TestACardThatStandsIsTakenBackByItsID(t *testing.T) {
	saved := map[string]bool{}
	a := Agent{Now: func() time.Time { return standNow }, TakeBack: func(_ context.Context, call string) error { saved[call] = true; return nil }}
	confirm := shown("c1", `{"type":"confirm","id":"which-app"}`)
	approval := shown("c2", `{"type":"approval","id":"connect","grant":"grt_1"}`)
	r := run.Run{ID: "r1", Requirements: []run.Requirement{confirm, approval}}
	a = a.withStanding(r)
	if a.takeBack == nil || !slices.Contains(a.Tools, tool.Tool(a.takeBack)) {
		t.Fatal("no take_back while a question stands")
	}
	if s := string(a.takeBack.Spec().InputSchema); !strings.Contains(s, `["which-app"]`) {
		t.Errorf("take_back offers %s; want the question alone", s)
	}
	ctx := context.Background()
	if res, _ := a.takeBack.Call(ctx, json.RawMessage(`{"card":"connect"}`)); !res.IsError || a.takeBack.took("c2") {
		t.Errorf("an approval was taken back: %+v", res)
	}
	if res, _ := a.takeBack.Call(ctx, json.RawMessage(`{"card":"nope"}`)); !res.IsError || !strings.Contains(res.Text, "which-app") {
		t.Errorf("an unknown id: %+v", res)
	}
	if res, _ := a.takeBack.Call(ctx, json.RawMessage(`{"card":"which-app"}`)); res.IsError || !a.takeBack.took("c1") || !saved["c1"] {
		t.Fatalf("the question wasn't taken back, and kept on the run: %+v", res)
	}
	msgs := []model.Message{{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: "Taken back; the connection still waits for you."}}}}
	out, _, _ := a.standStill(ctx, nil, r, msgs, Outcome{Stop: Answered}, nil)
	if out.Stop != Paused || len(out.Requirements) != 1 || out.Requirements[0].CallID != "c2" {
		t.Errorf("paused on %+v; want the approval alone", out.Requirements)
	}

	// Answered first, on its person's device: the yes stands, the card isn't taken back, and the turn waits on it.
	first := Agent{Now: a.Now, TakeBack: func(context.Context, string) error { return run.ErrAnsweredFirst }}.withStanding(r)
	if res, _ := first.takeBack.Call(ctx, json.RawMessage(`{"card":"which-app"}`)); res.IsError || first.takeBack.took("c1") || !strings.Contains(res.Text, "answered the card which-app first") {
		t.Errorf("answered first: %+v", res)
	}
	if out, _, _ := first.standStill(ctx, nil, r, msgs, Outcome{Stop: Answered}, nil); len(out.Requirements) != 2 {
		t.Errorf("answered first, the turn paused on %+v", out.Requirements)
	}

	only := Agent{Now: a.Now}.withStanding(run.Run{Requirements: []run.Requirement{approval}})
	if only.takeBack != nil || len(only.stood) != 1 {
		t.Errorf("a run where only an approval stands: %+v", only.takeBack)
	}
}

// A second card for the same thing as one that stands isn't shown: the same draft, the same grant, or the same question by
// its id; one for another thing is. Once the first is taken back, the second goes.
func TestASecondCardForTheSameThingWaitsForTheFirst(t *testing.T) {
	a := Agent{Now: func() time.Time { return standNow }, TakeBack: func(context.Context, string) error { return nil }}.withStanding(run.Run{Requirements: []run.Requirement{
		shown("c1", `{"type":"confirm","id":"which-app"}`),
		shown("c2", `{"type":"approval","id":"connect","grant":"grt_1"}`),
		shown("c3", `{"type":"approval","id":"job","draft":"drf_1"}`),
	}})
	byName := map[string]tool.Tool{}
	for in, refused := range map[string]bool{
		`{"type":"confirm","id":"which-app","text":"Other words"}`: true,
		`{"type":"approval","id":"connect-again","grant":"grt_1"}`: true,
		`{"type":"approval","id":"job-2","draft":"drf_1"}`:         true,
		`{"type":"approval","id":"other","grant":"grt_2"}`:         false,
		`{"type":"questions","id":"which-app"}`:                    false,
		`{"type":"confirm","id":"another"}`:                        false,
	} {
		aside, _ := a.setAside(context.Background(), byName, []model.Block{{Kind: model.ToolUse, CallID: "n1", Tool: "show", Input: json.RawMessage(in)}}, &stop{})
		if got := aside[0] != nil && strings.HasPrefix(aside[0].Result.Text, "Not shown: the card"); got != refused {
			t.Errorf("%s: refused %v, want %v", in, got, refused)
		}
	}
	if _, err := a.takeBack.Call(context.Background(), json.RawMessage(`{"card":"which-app"}`)); err != nil {
		t.Fatal(err)
	}
	aside, _ := a.setAside(context.Background(), byName, []model.Block{{Kind: model.ToolUse, CallID: "n2", Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"which-app"}`)}}, &stop{})
	if aside[0] != nil {
		t.Errorf("after the first was taken back, the second: %+v", aside[0])
	}
}

// A loop card that stands while the run answers its person's message is no "stop reading": nobody answered it.
func TestAStandingLoopCardIsNoStop(t *testing.T) {
	q := shown("l1", `{"type":"confirm","id":"`+LoopCard+`1","loop":{"read":3}}`)
	r := run.Run{Requirements: []run.Requirement{q}}
	held := []ToolResultBody{{CallID: "l1", Tool: "show", Result: tool.Result{Text: "Not answered yet."}}}
	out, stop := loopAnswers(r, held, standNow)
	if stop || out[0].Result.Text != "Not answered yet." {
		t.Errorf("a standing loop card: stop %v, %q", stop, out[0].Result.Text)
	}
	q.Standing = time.Time{}
	if _, stop := loopAnswers(run.Run{Requirements: []run.Requirement{q}}, held, standNow); !stop {
		t.Error("an unanswered loop card that doesn't stand is a stop, as before")
	}
}

// An approval of a draft is taken back once its draft is withdrawn in KIFF, and never before: KIFF's yes that came first
// keeps the card, a draft that isn't this agent's keeps it too, and an answer that met the take-back approves nothing.
// A connection's approval isn't offered, nor is any approval where nothing withdraws drafts.
func TestAnApprovalIsTakenBackOnceItsDraftIsWithdrawn(t *testing.T) {
	ctx := context.Background()
	draft := shown("c1", `{"type":"approval","id":"job","draft":"drf_1"}`)
	conn := shown("c2", `{"type":"approval","id":"connect","grant":"grt_1"}`)
	r := run.Run{Requirements: []run.Requirement{draft, conn}}
	for name, c := range map[string]struct {
		withdrawn, saved error
		taken, isErr     bool
		says             string
	}{
		"withdrawn, then taken back":   {nil, nil, true, false, "Taken back: the card job"},
		"the yes came first in KIFF":   {drafts.ErrAnsweredFirst, nil, false, false, "approved the card job first"},
		"not this agent's draft":       {drafts.ErrNotWithdrawn, nil, false, true, "no draft of yours"},
		"answered as it was withdrawn": {nil, run.ErrAnsweredFirst, false, false, "approves nothing"},
		"withdrawn, the run unsaved":   {nil, errors.New("the store is busy"), true, false, "nothing can be approved on it"},
	} {
		var order []string
		withdraw := func(_ context.Context, d string) error { order = append(order, "withdraw "+d); return c.withdrawn }
		save := func(_ context.Context, call string) error { order = append(order, "save "+call); return c.saved }
		tb := newTakeBack(r.Requirements, save, withdraw)
		if s := string(tb.Spec().InputSchema); !strings.Contains(s, `["job"]`) {
			t.Errorf("%s: offered %s; want the draft's approval alone", name, s)
		}
		res, err := tb.Call(ctx, json.RawMessage(`{"card":"job"}`))
		if err != nil || res.IsError != c.isErr || !strings.Contains(res.Text, c.says) || tb.took("c1") != c.taken {
			t.Errorf("%s: %+v %v, taken %v", name, res, err, tb.took("c1"))
		}
		if len(order) == 0 || order[0] != "withdraw drf_1" || c.withdrawn != nil && len(order) != 1 {
			t.Errorf("%s: asked %v; the draft is withdrawn first, and the card kept where it wasn't", name, order)
		}
		if res, _ := tb.Call(ctx, json.RawMessage(`{"card":"connect"}`)); !res.IsError {
			t.Errorf("%s: a connection's approval was taken back: %+v", name, res)
		}
	}
	if tb := newTakeBack(r.Requirements, func(context.Context, string) error { return nil }, nil); strings.Contains(string(tb.Spec().InputSchema), "job") {
		t.Error("an approval was offered where nothing withdraws drafts")
	}
	// Found through a wrapper a run puts on a tool, as on one its owner refused a call of.
	for name, tl := range map[string]tool.Tool{"as it is": withdrawerTool{}, "wrapped": wrapped{withdrawerTool{}}, "wrapped twice": wrapped{wrapped{withdrawerTool{}}}} {
		withTool := Agent{Now: func() time.Time { return standNow }, TakeBack: func(context.Context, string) error { return nil },
			Tools: []tool.Tool{tl}}.withStanding(r)
		if withTool.takeBack == nil || withTool.takeBack.withdraw == nil {
			t.Errorf("%s: the agent's draft tool wasn't found to withdraw with", name)
		}
	}
}

// wrapped is a tool wrapped as a run wraps one (tool.Unwrapper), hiding what the tool inside it does.
type wrapped struct{ tool.Tool }

func (w wrapped) Unwrap() tool.Tool { return w.Tool }

// withdrawerTool is a tool that withdraws drafts, as the draft tool does.
type withdrawerTool struct{ tool.Tool }

func (withdrawerTool) WithdrawDraft(context.Context, string) error { return nil }

// An approval that names a grant stands until it's answered or runs out, with or without a draft beside it: take_back
// never offers it, refuses it by its id, and withdraws nothing for it.
func TestAnApprovalThatNamesAGrantIsNeverTakenBack(t *testing.T) {
	for name, input := range map[string]string{
		"a grant alone":       `{"type":"approval","id":"connect","grant":"grt_1"}`,
		"a grant and a draft": `{"type":"approval","id":"connect","grant":"grt_1","draft":"drf_1"}`,
	} {
		var withdrawn []string
		withdraw := func(_ context.Context, d string) error { withdrawn = append(withdrawn, d); return nil }
		tb := newTakeBack([]run.Requirement{shown("c1", input)}, func(context.Context, string) error { return nil }, withdraw)
		if strings.Contains(string(tb.Spec().InputSchema), "connect") {
			t.Errorf("%s: offered: %s", name, tb.Spec().InputSchema)
		}
		res, err := tb.Call(context.Background(), json.RawMessage(`{"card":"connect"}`))
		if err != nil || !res.IsError || tb.took("c1") || len(withdrawn) != 0 {
			t.Errorf("%s: %+v %v, taken %v, withdrawn %v", name, res, err, tb.took("c1"), withdrawn)
		}
	}
}

// A card taken back is recorded in the chat as taken back, with its id and type, whatever the turn does after: here it
// pauses on another card, so the run's own requirements no longer hold the first, and the chat's record is what's left
// to say it. A card that stood and wasn't taken back records nothing; with no recording, nothing is recorded.
func TestACardTakenBackIsRecordedOnceItsRunPausesOnAnother(t *testing.T) {
	ctx := context.Background()
	store := &appended{}
	recorder, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := recorder.Open(ctx, "t1", "coach", session.KindChat)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := recorder.Start(ctx, s, "r1", standNow)
	if err != nil {
		t.Fatal(err)
	}
	questions := shown("c1", `{"type":"questions","id":"which-apps"}`)
	other := shown("c3", `{"type":"questions","id":"how-often"}`)
	r := run.Run{ID: "r1", Requirements: []run.Requirement{questions, other}}
	a := Agent{Now: func() time.Time { return standNow }, TakeBack: func(context.Context, string) error { return nil }}.withStanding(r)
	if res, _ := a.takeBack.Call(ctx, json.RawMessage(`{"card":"which-apps"}`)); res.IsError {
		t.Fatalf("not taken back: %+v", res)
	}
	connect := run.Requirement{CallID: "c2", Tool: "show", Input: json.RawMessage(`{"type":"sign_in","id":"connect","grant":"grt_1"}`), Kind: run.KindCard}
	out, _, err := a.standStill(ctx, rec, r, nil, Outcome{Stop: Paused, Requirements: []run.Requirement{connect}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(out.Requirements, func(q run.Requirement) bool { return q.CallID == "c1" }) {
		t.Fatalf("the taken-back card is still waited for: %+v", out.Requirements)
	}
	if err := rec.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var taken []TakenBackBody
	for _, e := range store.events {
		if e.Kind == session.TakenBack {
			var b TakenBackBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				t.Fatal(err)
			}
			taken = append(taken, b)
		}
		if e.Kind == session.Answered {
			t.Errorf("a take-back recorded as an answer: %s", e.Body)
		}
	}
	if len(taken) != 1 || taken[0] != (TakenBackBody{ID: "which-apps", Type: "questions"}) {
		t.Fatalf("recorded %+v; want the questions card alone, as taken back", taken)
	}
	if err := a.recordTakenBack(nil); err != nil {
		t.Fatal(err)
	}
}

// appended is a session store that keeps what a recording appends, and nothing else it would be asked.
type appended struct {
	session.Store
	mu     sync.Mutex
	events []session.Event
}

func (s *appended) Create(context.Context, session.Session) error                  { return nil }
func (s *appended) Begin(context.Context, string, string, string, time.Time) error { return nil }
func (s *appended) Append(_ context.Context, _, _, _ string, events []session.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, events...)
	return nil
}
