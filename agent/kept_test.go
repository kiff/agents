package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// classedTool is a gateway tool KIFF lists with a class (tool.Classed): it
// answers with result, or, asked for a hold (run.HoldFrom), as KIFF does:
// held for the owner, whatever the Card says when KIFF asks (it stops, or
// it comes home), or refused when the Card refuses the tool, or the call
// breaks another of its limits on a Card set to "it stops" (refusesHold).
type classedTool struct {
	name        string
	class       string
	does        []tool.Fact // what KIFF lists its calls do; none: an older KIFF
	schema      string      // its input schema; none: every argument its facts name
	vendor      string
	result      tool.Result
	refusesHold bool
	readOnly    bool // listed with readOnlyHint
	mu          sync.Mutex
	calls       []json.RawMessage
	holds       []bool
	ids         []string
}

func (c *classedTool) Spec() model.ToolSpec {
	schema := c.schema
	if schema == "" {
		props := map[string]any{}
		for _, f := range c.does {
			for _, by := range f.By {
				props[by] = map[string]string{"type": "string"}
			}
		}
		b, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
		schema = string(b)
	}
	return model.ToolSpec{Name: c.name, InputSchema: json.RawMessage(schema)}
}
func (c *classedTool) Access() tool.Access {
	if c.readOnly {
		return tool.Read
	}
	return tool.Write
}
func (c *classedTool) Gateway() bool         { return true }
func (c *classedTool) KIFFClass() string     { return c.class }
func (c *classedTool) VendorTool() string    { return c.vendor }
func (c *classedTool) KIFFDoes() []tool.Fact { return c.does }
func (c *classedTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, input)
	c.holds = append(c.holds, run.HoldFrom(ctx))
	c.ids = append(c.ids, tool.CallFrom(ctx))
	if run.HoldFrom(ctx) {
		if c.refusesHold {
			return tool.Result{Text: "refused by the Card", IsError: true, State: tool.StateRefused}, nil
		}
		return tool.Result{Text: "Held for the owner.", IsError: true, State: tool.StateHeld,
			Hold: &tool.Hold{Operation: "op-" + c.name, Exception: "exc_" + c.name, Expires: holdExpires}}, nil
	}
	return c.result, nil
}

func (c *classedTool) made() ([]bool, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]bool(nil), c.holds...), append([]string(nil), c.ids...)
}

// door is a run with no person behind it: a door's.
func door() context.Context {
	return run.WithRequester(context.Background(), run.Requester{Kind: run.ByDoor, ID: "door_bot_1"})
}

// money is a refund KIFF classes money: never kept, since KIFF holds each
// money call for its owner already, and the run reads what came of it.
func money(r tool.Result) *classedTool {
	return &classedTool{name: "stripe_refund", class: "money", result: r}
}

func post() *classedTool {
	return &classedTool{name: "chat_post_k3f9", class: "irreversible", result: tool.Result{Text: `{"ok":true}`}}
}

// startDoor is start, with the recorder, so a paused run can be resumed.
func startDoor(t *testing.T) (*memory.Store, *session.Recorder, *session.Recording) {
	t.Helper()
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Open(door(), "t1", "rae", session.KindRun)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rec.Start(door(), s, "r1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return store, rec, r
}

func keeping(m model.Model, tools ...tool.Tool) agent.Agent {
	a := newAgent(m, tools...)
	a.KeepSends = true
	return a
}

// recorded is the session's Called events' outcomes, in order.
func recorded(t *testing.T, store *memory.Store, r *session.Recording) []string {
	t.Helper()
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		if e.Kind != session.Called {
			continue
		}
		var c agent.CalledBody
		if err := json.Unmarshal(e.Body, &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c.Tool+": "+c.Outcome)
	}
	return out
}

// A door run whose calls all went through posts at its end: the post is
// kept as it goes (the model reads that it wasn't sent), and made once
// the run answered, with no hold asked.
func TestAKeptPostGoesAtTheEndOfACleanRun(t *testing.T) {
	p := post()
	refund := money(sent)
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"On it."}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Refunded.")}}
	store, r := start(t, session.KindRun)
	var streamed []agent.Event
	out, _, err := agent.Run(door(), keeping(m, p, refund), r, nil, "Refund ch_1.", func(e agent.Event) {
		if e.Kind == agent.CallResult {
			streamed = append(streamed, e)
		}
	})
	if err != nil || out.Stop != agent.Answered {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if len(streamed) != 3 || !streamed[0].Kept || !streamed[0].NotMade || streamed[1].Kept || streamed[2].Kept || streamed[2].CallID != "c1"+agent.KeptSuffix {
		t.Fatalf("streamed %+v", streamed)
	}
	if got := m.reqs[1].Messages[len(m.reqs[1].Messages)-1].Blocks[0].Result; got != agent.KeptText {
		t.Fatalf("the model read %q for the kept post", got)
	}
	holds, ids := p.made()
	if len(holds) != 1 || holds[0] || ids[0] != "c1"+agent.KeptSuffix {
		t.Fatalf("post made %v as %v", holds, ids)
	}
	if out.Count()["chat_post_k3f9"].Sent != 1 || out.Sent != 2 || len(out.Done) != 2 || len(out.Withheld) != 0 {
		t.Fatalf("count %+v, sent %d, done %d", out.Count(), out.Sent, len(out.Done))
	}
	want := []string{"chat_post_k3f9: " + agent.OutcomeKept, "stripe_refund: " + agent.OutcomeDone, "chat_post_k3f9: " + agent.OutcomeDone}
	if got := recorded(t, store, r); !equal(got, want) {
		t.Fatalf("recorded %q", got)
	}
}

// A post made before the refund that was refused is kept, then held for the
// owner at the run's end, whatever came before it: never sent first. KIFF
// holds it on a Card set to "it stops" too, unless it breaks another of
// the Card's limits, so it comes back to the owner with its words. The run pauses on
// it, and when the owner answers, goes on: it reads what came of the post, and
// gives its answer again as things now stand.
func TestAPostBeforeARefusedCallIsHeldAtTheEnd(t *testing.T) {
	for name, answer := range map[string]struct {
		res     tool.Result
		answer  string
		outcome string
	}{
		"approved": {tool.Result{Text: `{"ok":true}`, State: "allowed"}, "approved", agent.OutcomeApproved},
		"declined": {tool.Result{Text: "refused by the owner", IsError: true, State: tool.StateRefused}, "refused", agent.OutcomeDeclined},
		"expired":  {tool.Result{Text: "not answered before the hold expired", IsError: true, State: tool.StateRefused}, "expired", "held by KIFF, expired, not sent"},
	} {
		t.Run(name, func(t *testing.T) {
			p := post()
			refund := money(refused)
			m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("The refund was refused."), say("The refund was refused. The post: " + name + ".")}}
			a := keeping(m, p, refund)
			store, rec, r := startDoor(t)
			out, _, err := agent.Run(door(), a, r, nil, "Refund ch_1.", nil)
			if err != nil || out.Stop != agent.Paused || out.Turn == nil {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			holds, _ := p.made()
			if len(holds) != 1 || !holds[0] {
				t.Fatalf("post made with holds %v", holds)
			}
			if len(out.Requirements) != 1 || out.Requirements[0].CallID != "c1"+agent.KeptSuffix || out.Requirements[0].Exception != "exc_chat_post_k3f9" {
				t.Fatalf("waits for %+v", out.Requirements)
			}
			// What the owner answers is the post as the model wrote it, word for word.
			if q := out.Requirements[0]; q.Tool != "chat_post_k3f9" || string(q.Input) != `{"text":"Done!"}` {
				t.Fatalf("the owner is asked about %s %s", q.Tool, q.Input)
			}
			// Asked once, and only asked: nothing went before the owner's answer.
			if out.Sent != 0 || len(out.Done) != 0 {
				t.Fatalf("before the answer: sent %d, done %+v", out.Sent, out.Done)
			}
			if len(m.reqs) != 3 {
				t.Fatalf("%d model turns: no turn says what a run at its end waits for", len(m.reqs))
			}
			if err := r.Pause(door()); err != nil {
				t.Fatal(err)
			}
			stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Refund ch_1.",
				Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
			stored.Requirements[0].Answer = answer.answer
			r2, err := rec.Resume(door(), r.Session(), "r1")
			if err != nil {
				t.Fatal(err)
			}
			done, _, err := agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c1" + agent.KeptSuffix, Tool: "chat_post_k3f9", Result: answer.res}}, nil)
			if err != nil || done.Stop != agent.Answered || done.Text != "The refund was refused. The post: "+name+"." {
				t.Fatalf("continued %+v, %v", done, err)
			}
			if len(m.reqs) != 4 {
				t.Fatalf("%d model turns: want one more, to say what came of the post", len(m.reqs))
			}
			// It reads its answer once, the post as made, and what came of it.
			sent := m.reqs[3].Messages
			said, last := sent[len(sent)-2], sent[len(sent)-1]
			if said.Role != model.Assistant || sent[len(sent)-3].Role != model.User || len(said.Blocks) != 2 || said.Blocks[1].CallID != "c1"+agent.KeptSuffix {
				t.Fatalf("the turn it goes on from: %+v", sent)
			}
			if last.Blocks[0].Kind != model.ToolResult || last.Blocks[0].Result != answer.res.Text || !slices.ContainsFunc(last.Blocks, func(b model.Block) bool { return b.Text == agent.KeptAnswered }) {
				t.Fatalf("it read %+v", last.Blocks)
			}
			// Nothing the run does after the owner's answer makes the post again.
			if holds, _ := p.made(); len(holds) != 1 {
				t.Fatalf("post made %d times", len(holds))
			}
			// One that wasn't sent is withheld, as made, for the owner to see.
			if name == "approved" && len(done.Withheld) != 0 ||
				name != "approved" && (len(done.Withheld) != 1 || done.Withheld[0].CallID != "c1"+agent.KeptSuffix || string(done.Withheld[0].Input) != `{"text":"Done!"}`) {
				t.Fatalf("withheld %+v", done.Withheld)
			}
			got := recorded(t, store, r2)
			if last := got[len(got)-1]; last != "chat_post_k3f9: "+answer.outcome {
				t.Fatalf("recorded %q", got)
			}
		})
	}
}

// A door sends a run's last message to whoever wrote in, without the lines the
// taf marked for its owner, as its instructions ask. Said again after the owner
// answered a kept post, it still has them, marked: it reads what it had written,
// that line in it, and is asked for every such line again.
func TestAMessageSaidAgainKeepsTheLinesForTheOwner(t *testing.T) {
	const reply, line = "The refund was refused.", "FOR THE OWNER: ch_1 is over your limit."
	p := post()
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say(reply + "\n" + line), say(reply + "\n" + line)}}
	a := keeping(m, p, money(refused))
	_, rec, r := startDoor(t)
	out, _, err := agent.Run(door(), a, r, nil, "Refund ch_1.", nil)
	if err != nil || out.Stop != agent.Paused {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if err := r.Pause(door()); err != nil {
		t.Fatal(err)
	}
	stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Refund ch_1.",
		Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
	stored.Requirements[0].Answer = "approved"
	r2, err := rec.Resume(door(), r.Session(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	done, _, err := agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c1" + agent.KeptSuffix, Tool: "chat_post_k3f9", Result: tool.Result{Text: `{"ok":true}`, State: "allowed"}}}, nil)
	if err != nil || !strings.HasSuffix(done.Text, line) {
		t.Fatalf("continued %+v, %v", done, err)
	}
	sent := m.reqs[len(m.reqs)-1].Messages
	if said := sent[len(sent)-2]; said.Blocks[0].Text != reply+"\n"+line {
		t.Fatalf("it reads its last message as %q", said.Blocks[0].Text)
	}
	if !slices.ContainsFunc(sent[len(sent)-1].Blocks, func(b model.Block) bool {
		return strings.Contains(b.Text, "write that message again to the same reader, whole, with every line your instructions ask it to end with")
	}) {
		t.Fatalf("it isn't asked for those lines: %+v", sent[len(sent)-1].Blocks)
	}
}

// Every kind of miss in the run's count holds the kept post: held, refused,
// failed, and of unknown outcome. A held call pauses the run first: the
// post stays kept across the pause (run.Turn.Kept), and is held at the end
// once the owner declined the refund, or made once they approved it.
func TestEveryMissHoldsTheKeptPost(t *testing.T) {
	for name, res := range map[string]tool.Result{
		"refused": refused,
		"failed":  failed,
		"unknown": {Text: "sent, no answer", State: "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			p := post()
			refund := money(res)
			m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Here's where it stands.")}}
			_, r := start(t, session.KindRun)
			out, _, err := agent.Run(door(), keeping(m, p, refund), r, nil, "Refund ch_1.", nil)
			if err != nil || out.Stop != agent.Paused || !strings.HasSuffix(out.Requirements[0].CallID, agent.KeptSuffix) {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			if holds, _ := p.made(); len(holds) != 1 || !holds[0] {
				t.Fatalf("post made with holds %v", holds)
			}
		})
	}
	for name, c := range map[string]struct {
		res      tool.Result
		answer   string
		wantHold bool
	}{
		"held, then approved": {tool.Result{Text: "refunded re_1", State: "allowed"}, "approved", false},
		"held, then declined": {tool.Result{Text: "refused by the owner", IsError: true, State: tool.StateRefused}, "refused", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := post()
			refund := money(held)
			m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Waiting for you."), say("Here's where it stands.")}}
			a := keeping(m, p, refund)
			_, rec, r := startDoor(t)
			out, _, err := agent.Run(door(), a, r, nil, "Refund ch_1.", nil)
			if err != nil || out.Stop != agent.Paused || len(out.Turn.Kept) != 1 || out.Turn.Kept[0].CallID != "c1" {
				t.Fatalf("outcome %+v, %v", out, err)
			}
			if holds, _ := p.made(); len(holds) != 0 {
				t.Fatalf("post made before the run's end: %v", holds)
			}
			if err := r.Pause(door()); err != nil {
				t.Fatal(err)
			}
			stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Refund ch_1.",
				Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
			stored.Requirements[0].Answer = c.answer
			r2, err := rec.Resume(door(), r.Session(), "r1")
			if err != nil {
				t.Fatal(err)
			}
			done, _, err := agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c2", Tool: "stripe_refund", Result: c.res}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			holds, _ := p.made()
			if len(holds) != 1 || holds[0] != c.wantHold {
				t.Fatalf("post made with holds %v, outcome %+v", holds, done)
			}
			if c.wantHold != (done.Stop == agent.Paused) {
				t.Fatalf("stopped %s", done.Stop)
			}
		})
	}
}

// A run cut short at its turn limit places its kept posts' holds all the
// same: placing a hold is no call a cap refuses.
func TestARunCutShortStillPlacesItsHolds(t *testing.T) {
	p := post()
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), say("Closing.")}}
	a := keeping(m, p)
	a.MaxTurns = 1
	_, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), a, r, nil, "Answer.", nil)
	if err != nil || out.Stop != agent.Paused || !strings.HasSuffix(out.Requirements[0].CallID, agent.KeptSuffix) {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if holds, _ := p.made(); len(holds) != 1 || !holds[0] {
		t.Fatalf("post made with holds %v", holds)
	}
}

// A Card that refuses the tool refuses its held post too, and so does one
// set to "it stops" when the post breaks another of its limits (KIFF-Hold
// never widens a Card): it's recorded refused, not sent, and the run's count
// says so, so the door's reply waits. Otherwise a Card set to "it stops"
// holds it (TestAPostBeforeARefusedCallIsHeldAtTheEnd).
func TestAKeptPostRefusedOnItsHoldIsNotSent(t *testing.T) {
	p := post()
	p.refusesHold = true
	refund := money(refused)
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Refused.")}}
	store, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), keeping(m, p, refund), r, nil, "Refund ch_1.", nil)
	if err != nil || out.Stop != agent.Answered {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if out.Count()["chat_post_k3f9"].Refused != 1 || out.Sent != 0 || len(out.Withheld) != 1 || string(out.Withheld[0].Input) != `{"text":"Done!"}` {
		t.Fatalf("count %+v, sent %d, withheld %+v", out.Count(), out.Sent, out.Withheld)
	}
	got := recorded(t, store, r)
	if got[len(got)-1] != "chat_post_k3f9: "+agent.OutcomeRefused {
		t.Fatalf("recorded %q", got)
	}
}

// Kept posts go in the order the model made them; once one waits for the
// owner, every one after it is held too, so none goes before the answer.
func TestKeptPostsAfterAHeldOneAreHeldToo(t *testing.T) {
	first := &classedTool{name: "chat_post_k3f9", class: "irreversible", result: held}
	second := &classedTool{name: "mail_send_k3f9", class: "irreversible", result: tool.Result{Text: `{"ok":true}`}}
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"a"}`), use("c2", "mail_send_k3f9", `{"text":"b"}`), say("Done.")}}
	_, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), keeping(m, first, second), r, nil, "Answer.", nil)
	if err != nil || out.Stop != agent.Paused || len(out.Requirements) != 2 {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if h, _ := first.made(); len(h) != 1 || h[0] {
		t.Fatalf("first made with holds %v", h)
	}
	if h, _ := second.made(); len(h) != 1 || !h[0] {
		t.Fatalf("second made with holds %v", h)
	}
}

// What's kept is decided by what the call does, as KIFF classes it, never
// by a list of apps: a call that can't be undone, a delete, and one KIFF
// lists no class for are kept; money and a write reviewed as undoable are
// made as they come. A third app's send no list names is kept, and a
// disclosure tool is kept even when a review calls it undoable.
func TestWhatIsKeptIsKIFFsClassOfTheCall(t *testing.T) {
	for _, c := range []struct {
		name, class, vendor string
		disclosed           bool
		kept                bool
		readOnly            bool
	}{
		{"irreversible", "irreversible", "", false, true, false},
		{"irreversible, listed read-only", "irreversible", "", false, true, true},
		{"delete, listed read-only", "delete", "", false, true, true},
		{"a disclosure tool listed read-only", "", "SLACKBOT_SEND_MESSAGE", true, true, true},
		{"no class, listed read-only", "", "", false, false, true},
		{"delete", "delete", "", false, true, false},
		{"no class listed", "", "", false, true, false},
		{"an unknown class", "sideways", "", false, true, false},
		{"a third app's send on no list", "irreversible", "PIGEONBOT_SEND_NOTE", false, true, false},
		{"a disclosure tool reviewed as undoable", "write", "SLACKBOT_SEND_MESSAGE", true, true, false},
		{"money", "money", "", false, false, false},
		{"write", "write", "", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tl := &classedTool{name: "app_act_k3f9", class: c.class, vendor: c.vendor, readOnly: c.readOnly, result: tool.Result{Text: `{"ok":true}`}}
			m := &script{replies: []model.Reply{use("c1", "app_act_k3f9", `{"text":"x"}`), say("Done.")}}
			a := keeping(m, tl)
			if c.disclosed {
				a.Disclose = &agent.Disclosure{Line: "Written by an AI agent.", In: []agent.DisclosureIn{{Tool: c.vendor, Fields: []string{"text"}}}}
			}
			_, r := start(t, session.KindRun)
			if _, _, err := agent.Run(door(), a, r, nil, "Go.", nil); err != nil {
				t.Fatal(err)
			}
			kept := m.reqs[1].Messages[len(m.reqs[1].Messages)-1].Blocks[0].Result == agent.KeptText
			_, ids := tl.made()
			if kept != c.kept || len(ids) != 1 || (ids[0] == "c1"+agent.KeptSuffix) != c.kept {
				t.Fatalf("kept %v, made as %v", kept, ids)
			}
		})
	}
}

// Nothing is kept with the switch off, in a run its person watches, or in
// a trial, which sends nothing.
func TestNothingIsKeptOffOrWatchedOrInATrial(t *testing.T) {
	for name, c := range map[string]struct {
		ctx  context.Context
		keep bool
	}{
		"switch off":          {door(), false},
		"a member's run":      {member(), true},
		"a trial of a door's": {run.WithTrial(door(), run.Trial{Run: "r1"}), true},
	} {
		t.Run(name, func(t *testing.T) {
			p := post()
			m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"x"}`), say("Done.")}}
			a := newAgent(m, p)
			a.KeepSends = c.keep
			_, r := start(t, session.KindRun)
			if _, _, err := agent.Run(c.ctx, a, r, nil, "Go.", nil); err != nil {
				t.Fatal(err)
			}
			if _, ids := p.made(); len(ids) != 1 || ids[0] != "c1" {
				t.Fatalf("made as %v", ids)
			}
		})
	}
}

// A run its owner stopped, or one that ended on an error, sends none of its
// kept calls, and its record says so: never silent.
func TestAStoppedRunSendsNoKeptCall(t *testing.T) {
	p := post()
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"x"}`), say("never reached")}}
	a := keeping(m, p)
	cancels := 0
	a.Cancel = func(context.Context) (bool, error) { cancels++; return cancels > 1, nil }
	store, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), a, r, nil, "Go.", nil)
	if err != nil || out.Stop != agent.Cancelled || len(out.Withheld) != 1 || out.Withheld[0].CallID != "c1" {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if _, ids := p.made(); len(ids) != 0 {
		t.Fatalf("made %v", ids)
	}
	got := recorded(t, store, r)
	if got[len(got)-1] != "chat_post_k3f9: "+agent.OutcomeUnsent {
		t.Fatalf("recorded %q", got)
	}

	p2 := post()
	m2 := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"x"}`)}} // then the model fails
	store2, r2 := start(t, session.KindRun)
	if _, _, err := agent.Run(door(), keeping(m2, p2), r2, nil, "Go.", nil); err == nil {
		t.Fatal("no error")
	}
	if _, ids := p2.made(); len(ids) != 0 {
		t.Fatalf("made %v", ids)
	}
	got = recorded(t, store2, r2)
	if got[len(got)-1] != "chat_post_k3f9: "+agent.OutcomeUnsent {
		t.Fatalf("recorded %q", got)
	}
}

// A call to a gateway that can't hold one when asked isn't sent: it's
// recorded refused, not sent, never failed or of unknown outcome.
func TestACallNotSentReadsAsRefused(t *testing.T) {
	p := &notSent{}
	refund := money(refused)
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"x"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("Refused.")}}
	store, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), keeping(m, p, refund), r, nil, "Go.", nil)
	if err != nil || out.Stop != agent.Answered || out.Sent != 0 || len(out.Withheld) != 1 {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	got := recorded(t, store, r)
	if got[len(got)-1] != "chat_post_k3f9: "+agent.OutcomeRefused {
		t.Fatalf("recorded %q", got)
	}
}

// notSent is a gateway tool whose adapter didn't send a held call (as
// kiff.ErrNoHolds says).
type notSent struct{}

func (notSent) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "chat_post_k3f9", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (notSent) Access() tool.Access { return tool.Write }
func (notSent) Gateway() bool       { return true }
func (notSent) KIFFClass() string   { return "irreversible" }
func (notSent) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	if run.HoldFrom(ctx) {
		return tool.Result{}, fmt.Errorf("no holds here: %w", tool.ErrNotSent)
	}
	return tool.Result{Text: "sent"}, nil
}

// The kept call is made at the end as the model wrote it, its disclosure
// in once: the input KIFF holds, and the owner's yes covers, is that one.
func TestAKeptCallIsMadeAsKeptWithItsDisclosureOnce(t *testing.T) {
	p := &classedTool{name: "chat_post_k3f9", class: "irreversible", vendor: "SLACKBOT_SEND_MESSAGE", result: tool.Result{Text: `{"ok":true}`}}
	m := &script{replies: []model.Reply{use("c1", "chat_post_k3f9", `{"text":"Hello."}`), say("Done.")}}
	a := keeping(m, p)
	a.Disclose = &agent.Disclosure{Line: "Written by an AI agent.", In: []agent.DisclosureIn{{Tool: "SLACKBOT_SEND_MESSAGE", Fields: []string{"text"}}}}
	_, r := start(t, session.KindRun)
	if _, _, err := agent.Run(door(), a, r, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) != 1 || strings.Count(string(p.calls[0]), "Written by an AI agent.") != 1 || !strings.Contains(string(p.calls[0]), "Hello.") {
		t.Fatalf("made with %s", p.calls)
	}
}

// sheets are the calls of a job with two steps, as KIFF lists them: making a
// sheet is irreversible because a folder can show it to others, and adding a
// row is a delete because it can write over what's there.
func sheets() (create, rows *classedTool) {
	return &classedTool{name: "create_sheet_k3f9", class: "irreversible", does: []tool.Fact{{Fact: "lets_in", By: []string{"folder_id", "folder_name"}}}, result: tool.Result{Text: `{"id":"s1"}`}},
		&classedTool{name: "append_rows_k3f9", class: "delete", does: []tool.Fact{{Fact: tool.FactTakesOut}}, result: tool.Result{Text: `{"added":3}`}}
}

// A run nobody watches whose second step needs its first finishes: it reads
// the sheet's id and adds the rows, each once and with no hold asked. It used
// to read that the sheet would be made when it ended, and stopped there.
func TestAJobOfTwoStepsFinishesWithNobodyWatching(t *testing.T) {
	create, rows := sheets()
	m := &script{replies: []model.Reply{use("c1", create.name, `{"title":"Quotes"}`), use("c2", rows.name, `{"id":"s1"}`), say("Three rows added.")}}
	_, r := start(t, session.KindRun)
	out, _, err := agent.Run(door(), keeping(m, create, rows), r, nil, "Log the quotes.", nil)
	if err != nil || out.Stop != agent.Answered || out.Text != "Three rows added." || len(out.Done) != 2 {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if got := m.reqs[1].Messages[len(m.reqs[1].Messages)-1].Blocks[0].Result; got != `{"id":"s1"}` {
		t.Fatalf("the model read %q for the sheet", got)
	}
	for _, c := range []*classedTool{create, rows} {
		if holds, ids := c.made(); len(holds) != 1 || holds[0] || strings.HasSuffix(ids[0], agent.KeptSuffix) {
			t.Errorf("%s made with holds %v as %v", c.name, holds, ids)
		}
	}
}

// Its Card holds the first step: the run waits there, and the owner's yes
// carries it on to the second in place.
func TestAYesOnTheFirstStepCarriesTheRunOn(t *testing.T) {
	create, rows := sheets()
	create.result = held
	m := &script{replies: []model.Reply{use("c1", create.name, `{"title":"Quotes"}`), say("Waiting for you."), use("c2", rows.name, `{"id":"s1"}`), say("Three rows added.")}}
	a := keeping(m, create, rows)
	_, rec, r := startDoor(t)
	out, _, err := agent.Run(door(), a, r, nil, "Log the quotes.", nil)
	if err != nil || out.Stop != agent.Paused || len(out.Requirements) != 1 || out.Requirements[0].CallID != "c1" {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if err := r.Pause(door()); err != nil {
		t.Fatal(err)
	}
	stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Log the quotes.",
		Cost: out.Cost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
	stored.Requirements[0].Answer = "approved"
	r2, err := rec.Resume(door(), r.Session(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	done, _, err := agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: create.name, Result: tool.Result{Text: `{"id":"s1"}`, State: "allowed"}}}, nil)
	if err != nil || done.Stop != agent.Answered || done.Text != "Three rows added." {
		t.Fatalf("continued %+v, %v", done, err)
	}
	if holds, _ := rows.made(); len(holds) != 1 || holds[0] {
		t.Fatalf("rows made with holds %v", holds)
	}
}

// What KIFF lists of a call decides whether it's kept, by the arguments it
// sends, and only ever keeps less than the class does. A call that takes
// something out goes, and is kept once a call of the run missed. A fact this
// runtime doesn't know, or a listing with none it can read, keeps the call.
func TestWhatTheCallDoesDecidesWhatIsKept(t *testing.T) {
	folder := []tool.Fact{{Fact: "lets_in", By: []string{"folder_id"}}}
	for name, c := range map[string]struct {
		class  string
		does   []tool.Fact
		input  string
		miss   bool
		wantIn bool // made in its place, not kept
	}{
		"a sheet of one's own":                    {"irreversible", folder, `{"title":"x"}`, false, true},
		"a sheet of one's own, after a miss":      {"irreversible", folder, `{"title":"x"}`, true, true},
		"a sheet, its folder null":                {"irreversible", folder, `{"folder_id":null}`, false, true},
		"a sheet in a shared folder":              {"irreversible", folder, `{"folder_id":"f1"}`, false, false},
		"a file shared":                           {"irreversible", []tool.Fact{{Fact: "lets_in"}}, `{}`, false, false},
		"a message":                               {"irreversible", []tool.Fact{{Fact: "outside"}}, `{}`, false, false},
		"held for review":                         {"irreversible", []tool.Fact{{Fact: "held"}}, `{}`, false, false},
		"a fact it doesn't know":                  {"irreversible", []tool.Fact{{Fact: "teleports"}}, `{}`, false, false},
		"a listing it can't read":                 {"irreversible", []tool.Fact{{}}, `{}`, false, false},
		"a class it doesn't know, a known fact":   {"teleport", []tool.Fact{{Fact: tool.FactPlain}}, `{}`, false, false},
		"money in a call that can't be undone":    {"irreversible", []tool.Fact{{Fact: "money"}}, `{}`, false, false},
		"money in a delete":                       {"delete", []tool.Fact{{Fact: tool.FactTakesOut}, {Fact: "money"}}, `{}`, false, false},
		"a shared folder, its key in capitals":    {"irreversible", folder, `{"FOLDER_ID":"f1"}`, false, false},
		"a shared folder, named twice":            {"irreversible", folder, `{"folder_id":"f1","folder_id":null}`, false, false},
		"an input that isn't an object":           {"irreversible", folder, `["f1"]`, false, false},
		"rows added":                              {"delete", []tool.Fact{{Fact: tool.FactTakesOut}}, `{}`, false, true},
		"a delete after a miss":                   {"delete", []tool.Fact{{Fact: tool.FactTakesOut}}, `{}`, true, false},
		"a delete that mails somebody":            {"delete", []tool.Fact{{Fact: tool.FactTakesOut}, {Fact: "outside", By: []string{"notify"}}}, `{"notify":true}`, false, false},
		"no facts listed":                         {"delete", nil, `{}`, false, false},
		"a payment":                               {"money", []tool.Fact{{Fact: "money"}, {Fact: "outside"}}, `{}`, false, true},
		"no class listed, whatever the facts say": {"", []tool.Fact{{Fact: tool.FactPlain}}, `{}`, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			first := money(sent)
			if c.miss {
				first = money(failed)
			}
			it := &classedTool{name: "app_call_k3f9", class: c.class, does: c.does, result: tool.Result{Text: "ok"}}
			m := &script{replies: []model.Reply{use("c0", first.name, `{}`), use("c1", it.name, c.input), say("Ended.")}}
			_, r := start(t, session.KindRun)
			out, _, err := agent.Run(door(), keeping(m, first, it), r, nil, "Go.", nil)
			if err != nil {
				t.Fatal(err)
			}
			holds, ids := it.made()
			if len(ids) != 1 || (ids[0] == "c1") != c.wantIn {
				t.Fatalf("made as %v, want in its place %v (outcome %s)", ids, c.wantIn, out.Stop)
			}
			// Kept after a miss, it waits for the owner; in its place, its Card decides.
			if holds[0] != (c.miss && !c.wantIn) {
				t.Fatalf("made with hold %v", holds[0])
			}
		})
	}
}

// A run already at its cost cap when the owner answers takes no turn more:
// the message it had written stands, and the post isn't lost from its record.
func TestARunAtItsCapKeepsTheAnswerItHadWritten(t *testing.T) {
	p := post()
	m := &script{replies: []model.Reply{use("c1", p.name, `{"text":"Done!"}`), use("c2", "stripe_refund", `{"charge":"ch_1"}`), say("The refund was refused.")}}
	a := keeping(m, p, money(refused))
	_, rec, r := startDoor(t)
	out, _, err := agent.Run(door(), a, r, nil, "Refund ch_1.", nil)
	if err != nil || out.Stop != agent.Paused {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	if err := r.Pause(door()); err != nil {
		t.Fatal(err)
	}
	stored := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: r.Session().ID, Status: run.Running, Input: "Refund ch_1.",
		Cost: a.MaxCost, Turns: out.Turns, Requirements: out.Requirements, Paused: out.Turn}
	stored.Requirements[0].Answer = "approved"
	r2, err := rec.Resume(door(), r.Session(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	done, _, err := agent.Continue(door(), a, r2, nil, stored, []agent.ToolResultBody{{CallID: "c1" + agent.KeptSuffix, Tool: p.name, Result: tool.Result{Text: `{"ok":true}`, State: "allowed"}}}, nil)
	if err != nil || done.Stop != agent.CostCap || done.Text != "The refund was refused." || len(m.reqs) != 3 {
		t.Fatalf("continued %+v after %d turns, %v", done, len(m.reqs), err)
	}
	if len(done.Done) != 1 || done.Done[0].Tool != p.name {
		t.Fatalf("done %+v", done.Done)
	}
}

// KIFF names an argument as the vendor does, and a connection may give it a
// name of its own, fix it where the taf never sees it, or put it inside
// another. The call can't say then that it lets nobody in, so it's kept.
func TestAFactWhoseArgumentTheToolDoesntShowIsKept(t *testing.T) {
	for name, c := range map[string]struct {
		schema, input string
		wantIn        bool
	}{
		"shown, and not sent":     {`{"type":"object","properties":{"title":{},"folder_id":{},"folder_name":{}}}`, `{"title":"Q"}`, true},
		"renamed, and sent":       {`{"type":"object","properties":{"title":{},"where":{},"folder_name":{}}}`, `{"where":"f1"}`, false},
		"renamed, and not sent":   {`{"type":"object","properties":{"title":{},"where":{},"folder_name":{}}}`, `{"title":"Q"}`, false},
		"fixed by the connection": {`{"type":"object","properties":{"title":{},"folder_name":{}}}`, `{"title":"Q"}`, false},
		"inside another":          {`{"type":"object","properties":{"file":{"type":"object","properties":{"folder_id":{},"folder_name":{}}}}}`, `{"file":{"folder_id":"f1"}}`, false},
		"a schema that isn't one": {`"none"`, `{"title":"Q"}`, false},
		"a schema with no fields": {`{"type":"object"}`, `{"title":"Q"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			create, _ := sheets()
			create.schema = c.schema
			m := &script{replies: []model.Reply{use("c1", create.name, c.input), say("Ended.")}}
			_, r := start(t, session.KindRun)
			if _, _, err := agent.Run(door(), keeping(m, create), r, nil, "Go.", nil); err != nil {
				t.Fatal(err)
			}
			if _, ids := create.made(); len(ids) != 1 || (ids[0] == "c1") != c.wantIn {
				t.Fatalf("made as %v, want in its place %v", ids, c.wantIn)
			}
		})
	}
}

// A call that takes something out goes after the others of its turn, and is
// kept when one of them misses: side by side, it was gone before anyone knew.
// Two of them side by side both go when nothing missed.
func TestADeleteWaitsForTheCallsBesideIt(t *testing.T) {
	both := func(a, b string) model.Reply {
		r := use("c1", a, `{}`)
		r.Blocks = append(r.Blocks, use("c2", b, `{}`).Blocks...)
		return r
	}
	for name, c := range map[string]struct {
		beside  tool.Result
		inPlace bool
	}{"beside one that failed": {failed, false}, "beside one that's refused": {refused, false}, "beside one that went": {sent, true}} {
		t.Run(name, func(t *testing.T) {
			_, del := sheets()
			it := &classedTool{name: "app_write_k3f9", class: "write", result: c.beside}
			m := &script{replies: []model.Reply{both(del.name, it.name), say("Ended.")}}
			_, r := start(t, session.KindRun)
			if _, _, err := agent.Run(door(), keeping(m, del, it), r, nil, "Go.", nil); err != nil {
				t.Fatal(err)
			}
			if _, ids := it.made(); len(ids) != 1 {
				t.Fatalf("the call beside it made as %v", ids)
			}
			holds, ids := del.made()
			if len(ids) != 1 || (ids[0] == "c1") != c.inPlace || holds[0] == c.inPlace {
				t.Fatalf("made as %v with holds %v, want in its place %v", ids, holds, c.inPlace)
			}
		})
	}
	_, rows := sheets()
	m := &script{replies: []model.Reply{both(rows.name, rows.name), say("Two added.")}}
	_, r := start(t, session.KindRun)
	if _, _, err := agent.Run(door(), keeping(m, rows), r, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	if holds, ids := rows.made(); len(ids) != 2 || holds[0] || holds[1] || ids[0] != "c1" || ids[1] != "c2" {
		t.Fatalf("two rows made as %v with holds %v", ids, holds)
	}
}
