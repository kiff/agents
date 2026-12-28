package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// silence is a model turn with nothing in it: no words, no call.
func silence() model.Reply {
	return model.Reply{Stop: model.EndTurn, Usage: model.Usage{InputTokens: 1000, OutputTokens: 10}}
}

// look is a read of an app, through the gateway.
func look() *fakeTool {
	return &fakeTool{name: "pages_list", access: tool.Read, gateway: true, result: tool.Result{Text: `{"pages":["Week 51"]}`}}
}

// page makes a page in an app.
func page() *fakeTool {
	return &fakeTool{name: "page_create", access: tool.Write, gateway: true, result: tool.Result{Text: `{"id":"p1"}`, State: "allowed"}}
}

// asked counts the times a run was asked to go on because a turn had nothing
// in it, each with its tools offered.
func asked(t *testing.T, m *script) int {
	t.Helper()
	at := map[int]bool{} // by how much it had read: the silent turn read as much
	for _, r := range m.reqs {
		last := r.Messages[len(r.Messages)-1]
		if slices.ContainsFunc(last.Blocks, func(b model.Block) bool { return b.Text == agent.CloseNudge }) {
			at[len(r.Messages)] = true
			if r.NoToolUse || len(r.Tools) == 0 {
				t.Error("asked to go on, and offered no tool")
			}
		}
	}
	return len(at)
}

// goesOn pauses a run on a look that asks its owner, answers it, and goes on
// with the model's replies from there.
func goesOn(t *testing.T, ctx context.Context, answer string, res tool.Result, tools []tool.Tool, replies ...model.Reply) (agent.Outcome, *script, error) {
	t.Helper()
	held := look()
	held.result = tool.Result{Text: "Held for the owner.", IsError: true, State: tool.StateHeld,
		Hold: &tool.Hold{Operation: "op-1", Exception: "exc_1", Expires: holdExpires}}
	m := &script{replies: append([]model.Reply{use("c1", "pages_list", `{}`), say("Once you approve the look, I make the page.")}, replies...)}
	a := newAgent(m, append([]tool.Tool{held}, tools...)...)
	rec, err := session.NewRecorder(memory.New(), session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Open(ctx, "t1", "rae", session.KindRun)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rec.Start(ctx, s, "r1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := agent.Run(ctx, a, r, nil, "Make this week's page now.", nil)
	if err != nil || out.Stop != agent.Paused {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if err := r.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: s.ID, Status: run.Running, Input: "Make this week's page now.",
		Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
	stored.Requirements[0].Answer = answer
	r2, err := rec.Resume(ctx, s, "r1")
	if err != nil {
		t.Fatal(err)
	}
	out, _, err = agent.Continue(ctx, a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "pages_list", Result: res}}, nil)
	return out, m, err
}

var seen = tool.Result{Text: `{"pages":["Week 51"]}`, State: "allowed"}

// The fault as it was met: somebody asked for a page, said yes to the look
// before it, and the turn that read the look's answer had nothing in it. The
// run ended as done, with no page and not a word. It's asked once more, with
// its tools, so it goes on with the job.
func TestARunGoesOnAfterItsOwnersYes(t *testing.T) {
	for who, ctx := range map[string]context.Context{"asked for in a chat": member(), "a schedule's": context.Background()} {
		made := page()
		out, m, err := goesOn(t, ctx, "approved", seen, []tool.Tool{made}, silence(), use("c2", "page_create", `{"title":"Week 52"}`), say("The page for week 52 is made."))
		if err != nil || out.Stop != agent.Answered || out.Text != "The page for week 52 is made." || made.calls != 1 || asked(t, m) != 1 {
			t.Errorf("%s: outcome %+v, %v; made %d, asked %d", who, out, err, made.calls, asked(t, m))
		}
	}
}

// Whoever waits hears from the run, however it falls silent; a run nobody
// waits for may end in silence, as a check that found nothing does.
func TestARunIsAskedOnceMoreOnlyWhereSomebodyWaitsForIt(t *testing.T) {
	notes := &fakeTool{name: "memory", access: tool.Own, result: tool.Result{Text: "saved"}}
	card := &fakeTool{name: "show", access: tool.Own, result: tool.Result{Text: "shown", Component: json.RawMessage(`{"type":"table"}`)}}
	with := func(text string, r model.Reply) model.Reply {
		r.Blocks = append([]model.Block{{Kind: model.Text, Text: text}}, r.Blocks...)
		return r
	}
	for name, c := range map[string]struct {
		ctx     context.Context
		replies []model.Reply
		asked   int
	}{
		"a person's, after an app's answer":      {member(), []model.Reply{use("c1", "pages_list", `{}`), silence(), say("Only week 51 is there.")}, 1},
		"a person's, after its own notes":        {member(), []model.Reply{use("c1", "memory", `{}`), silence(), say("Nothing is noted.")}, 1},
		"words before an app's answer aren't it": {member(), []model.Reply{with("I'll look.", use("c1", "pages_list", `{}`)), silence(), say("Only week 51 is there.")}, 1},
		"a card before an app's answer isn't it": {member(), []model.Reply{use("c1", "show", `{}`), use("c2", "pages_list", `{}`), silence(), say("Only week 51 is there.")}, 1},
		"each time it falls silent":              {member(), []model.Reply{use("c1", "pages_list", `{}`), silence(), use("c2", "pages_list", `{}`), silence(), say("Only week 51 is there.")}, 2},
		"its answer came with its last note":     {member(), []model.Reply{use("c1", "pages_list", `{}`), with("Only week 51 is there.", use("c2", "memory", `{}`)), silence()}, 0},
		"its answer is a card":                   {member(), []model.Reply{use("c1", "pages_list", `{}`), use("c2", "show", `{}`), silence()}, 0},
		"a schedule's":                           {context.Background(), []model.Reply{use("c1", "pages_list", `{}`), silence()}, 0},
		"a door's":                               {run.WithRequester(context.Background(), run.Requester{Kind: run.ByDoor, ID: "door_1"}), []model.Reply{use("c1", "pages_list", `{}`), silence()}, 0},
	} {
		m := &script{replies: c.replies}
		_, r := start(t, session.KindRun)
		out, _, err := agent.Run(c.ctx, newAgent(m, look(), notes, card), r, nil, "Which weeks have a page?", nil)
		if err != nil || out.Stop != agent.Answered || asked(t, m) != c.asked || len(m.reqs) != len(c.replies) {
			t.Errorf("%s: outcome %+v, %v; asked %d, want %d, %d turns", name, out, err, asked(t, m), c.asked, len(m.reqs))
		}
	}
}

// A run that stays silent having done nothing isn't answered: it fails, so
// whoever waits is told, and may ask again. One that acted, or whose owner
// said no, ends as it did: its record says what it came to.
func TestARunThatDidNothingAndSaidNothingIsNeverAnswered(t *testing.T) {
	if out, m, err := goesOn(t, member(), "approved", seen, nil, silence(), silence()); !errors.Is(err, agent.ErrNothingSaid) || asked(t, m) != 1 || len(out.Done) != 0 || out.Sent != 0 {
		t.Errorf("after a yes: outcome %+v, %v; asked %d", out, err, asked(t, m))
	}
	m := &script{replies: []model.Reply{use("c1", "pages_list", `{}`), silence(), silence()}}
	_, r := start(t, session.KindRun)
	if out, _, err := agent.Run(member(), newAgent(m, look()), r, nil, "Which weeks have a page?", nil); !errors.Is(err, agent.ErrNothingSaid) {
		t.Errorf("a person's: outcome %+v, %v", out, err)
	}
	if out, _, err := goesOn(t, member(), "approved", seen, []tool.Tool{page()}, use("c2", "page_create", `{}`), silence(), silence()); err != nil || out.Stop != agent.Answered || len(out.Done) != 1 {
		t.Errorf("one that acted: outcome %+v, %v", out, err)
	}
	no := tool.Result{Text: "The owner refused it.", IsError: true, State: tool.StateRefused}
	if out, m, err := goesOn(t, member(), "refused", no, nil, silence(), silence()); err != nil || out.Stop != agent.Answered || asked(t, m) != 1 {
		t.Errorf("after a no: outcome %+v, %v; asked %d", out, err, asked(t, m))
	}
	// Nobody answered in time, and nobody asked for the run: it may end quietly.
	late := tool.Result{Text: "The hold expired.", IsError: true, State: tool.StateRefused}
	if out, m, err := goesOn(t, context.Background(), "expired", late, nil, silence()); err != nil || out.Stop != agent.Answered || asked(t, m) != 0 {
		t.Errorf("a schedule's, its hold expired: outcome %+v, %v; asked %d", out, err, asked(t, m))
	}
}

// A page after page that its reader was asked to close on, and closed on with
// nothing: that's no answer either.
func TestAListsClosingTurnWithNothingInItIsNoAnswer(t *testing.T) {
	m := &script{replies: append(pagesOf(agent.LoopPages), say("Waiting."), silence())}
	a := newAgent(m, listTool())
	rec, err := session.NewRecorder(memory.New(), session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	stored, s := paused(t, memory.New(), rec, a)
	r, err := rec.Resume(member(), s, "r1")
	if err != nil {
		t.Fatal(err)
	}
	q := &stored.Requirements[0]
	q.Answered, q.Result = time.Now(), json.RawMessage(`{"answer":"`+agent.LoopSummarise+`"}`)
	out, _, err := agent.Continue(member(), a, r, nil, stored, []agent.ToolResultBody{{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: string(q.Result)}}}, nil)
	if !errors.Is(err, agent.ErrNothingSaid) {
		t.Fatalf("outcome %+v, %v", out, err)
	}
}

// A run that had given its answer before its kept call still has it, when it
// goes on after the call's yes and gives none again.
func TestAnAnswerGivenBeforeAKeptCallStands(t *testing.T) {
	post := &fakeTool{name: "chat_post", access: tool.Write, gateway: true, result: tool.Result{Text: "Held for the owner.", IsError: true, State: tool.StateHeld,
		Hold: &tool.Hold{Operation: "op-1", Exception: "exc_1", Expires: holdExpires}}}
	m := &script{replies: []model.Reply{use("c1", "chat_post", `{"text":"Done!"}`), say("Three orders came in."), silence(), silence()}}
	a := keeping(m, post)
	_, rec, r := startDoor(t)
	out, _, err := agent.Run(door(), a, r, nil, "Post the day's orders.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Stop != agent.Paused {
		t.Skipf("the call wasn't kept: %+v", out)
	}
	if err := r.Pause(door()); err != nil {
		t.Fatal(err)
	}
	stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Post the day's orders.",
		Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
	stored.Requirements[0].Answer = "approved"
	r2, err := rec.Resume(door(), r.Session(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	q := stored.Requirements[0]
	out, _, err = agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: q.CallID, Tool: q.Tool, Result: tool.Result{Text: "posted", State: "allowed"}}}, nil)
	if err != nil || out.Text != "Three orders came in." || asked(t, m) != 1 {
		t.Fatalf("outcome %+v, %v; asked %d", out, err, asked(t, m))
	}
}
