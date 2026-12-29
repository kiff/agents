package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// mailbox is KIFF's gateway with a look and an act. meets is what its calls meet, one after the other: "hold" holds one for its
// person, "no" says that they refused it, "stop" takes it and never comes back, "lost" says that its answer was lost, "later" says
// that its outcome comes as an event, and anything else, or a call past the last, gets answer. A call repeated by its operation ID
// is one more: KIFF answers it once its person said yes, or for a run that was restarted, and gives the same outcome once it has
// one (ended). came is each call as it came: its input, with that ID, which makes it one call however often it comes.
type mailbox struct {
	mu     sync.Mutex
	meets  []string
	came   []string
	ended  map[string]any
	answer map[string]any
	// unknown says that nobody can tell whether a call whose answer was lost took effect.
	unknown bool
	// own says that each call that differs has a question of its own.
	own bool
	// expires is when a held call's wait ends, "" where KIFF names no end.
	expires string
	inFlow  chan struct{}
	gone    chan struct{}
}

func (g *mailbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/reconcile") { // the call whose answer was lost had no effect, or nobody can tell
		if g.unknown {
			w.WriteHeader(http.StatusConflict)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "final no-effect outcome reconciled"})
		return
	}
	var msg struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&msg)
	if msg.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	switch msg.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
	case "tools/list":
		in := map[string]any{"type": "object"}
		result = map[string]any{"tools": []any{
			map[string]any{"name": "list_mails", "inputSchema": in, "annotations": map[string]any{"readOnlyHint": true},
				"outputSchema": map[string]any{"type": "object", "properties": map[string]any{"slot": map[string]any{"type": "integer", "format": "unix-time"}}}},
			map[string]any{"name": "move_mails", "inputSchema": in},
			map[string]any{"name": "charge_card", "inputSchema": in},
			map[string]any{"name": "label_mails", "inputSchema": in, "_meta": map[string]any{kiff.MetaClass: "write"}},
			map[string]any{"name": "remove_mails", "inputSchema": in, "_meta": map[string]any{kiff.MetaClass: "delete", kiff.MetaDoes: []any{map[string]any{"fact": tool.FactTakesOut}}}},
		}}
	case "tools/call":
		g.mu.Lock()
		call := msg.Params.Name + string(msg.Params.Arguments)
		g.came = append(g.came, call)
		meets, was := "", g.ended[call]
		if was == nil && len(g.meets) > 0 {
			meets, g.meets = g.meets[0], g.meets[1:]
		}
		g.mu.Unlock()
		switch {
		case was != nil:
			result = was
		case meets == "hold":
			its := "1"
			if g.own {
				var args struct{ To string }
				_ = json.Unmarshal(msg.Params.Arguments, &args)
				its = args.To
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Held."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "held", "operation_id": "op-" + its, "exception_id": "exc_" + its, "hold_expires_at": g.expires, "sent": "no", "retry": "same_call"}}}
		case meets == "no":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "The owner refused it."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "refused", "sent": "no", "retry": "new_call"}}}
		case meets == "lost":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Its response was lost."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "unknown", "invocation": "tc-1", "retry": "none"}}}
		case meets == "later":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"id":"mv_1"}`}},
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "sent": "yes", "retry": "none",
					"wait": map[string]any{"grant": "grt_mail", "event": "MAILS_MOVED", "key": "mv_1", "timeout_s": 900, "words": "It says when they moved."}}}}
		case meets == "stop":
			g.inFlow <- struct{}{}
			<-g.gone
			return
		default:
			result = g.answer
		}
		if meets == "" || meets == "no" {
			g.mu.Lock()
			if g.ended == nil {
				g.ended = map[string]any{}
			}
			g.ended[call] = result
			g.mu.Unlock()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
}

// mails is an app's answer: n mails, each with two hours as the app gives them, one of which only its tool's schema says is one,
// and a text of its own.
func mails(n, words int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `%s{"id":"m%d","received_at":%d,"slot":%d,"body":"%d: %s"}`, strings.Repeat(",", min(i, 1)), i, 1766800000+i*3600, 1766900000+i, i, strings.Repeat("word ", words))
	}
	return `{"messages": [` + b.String() + `]}`
}

// connected has f's runs call g, and collect from it as people's do.
func (g *mailbox) connected(f *fixture) *runner.Runner {
	g.inFlow, g.gone = make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(g)
	f.t.Cleanup(srv.Close)
	f.t.Cleanup(func() { close(g.gone) })
	fresh := f.newRunner()
	for _, r := range []*runner.Runner{f.r, fresh} {
		r.Builder.Connect = func(ctx context.Context, _, _, _, key string) ([]tool.Tool, error) {
			return kiff.New(srv.URL, key, srv.Client()).Tools(ctx)
		}
		r.Collect, r.Settle = kiff.Collect, kiff.Settle
	}
	return fresh
}

// restarts is run id going until g stops it, and then the sweep restarting it in fresh.
func (g *mailbox) restarts(t *testing.T, f *fixture, fresh *runner.Runner, id string) {
	go func() { _, _ = f.r.Execute(ctx, "t1", id, nil) }()
	<-g.inFlow
	f.clock.add(runner.MaxRun + run.LeaseGrace + time.Second)
	restart(t, f, sweeper(f, fresh), id, run.ResumeWaits[0])
}

// goes is run id going as far as it can.
func (f *fixture) goes(id string) {
	f.t.Helper()
	if _, err := f.r.Execute(ctx, "t1", id, nil); err != nil {
		f.t.Fatal(err)
	}
}

// readOf is what run id, which ended well, read of the answer to its call: the app's part, without our words on what became of it.
func (f *fixture) readOf(id, call string) string {
	f.t.Helper()
	if got := f.get(id); got.Status != run.Completed {
		f.t.Fatalf("the run ended as %+v", got)
	}
	reqs := f.model.requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolResult && b.CallID == call {
				for _, ours := range []string{"it was sent once more:\n\n", "The tool answered:\n\n", "KIFF said: ", "as the MAILS_MOVED event:\n"} {
					if _, app, ok := strings.Cut(b.Result, ours); ok {
						return app
					}
				}
				return b.Result
			}
		}
	}
	f.t.Fatalf("no answer to %s in %+v", call, reqs[len(reqs)-1].Messages)
	return ""
}

// readAfter is what a run reads of answer, where its call of name comes by way.
func readAfter(t *testing.T, way, name string, answer map[string]any) string {
	t.Helper()
	look, done := use("c1", name, `{}`), say("Done.")
	switch way {
	case "after a yes":
		f := newFixture(t, look, done, done)
		g := &mailbox{meets: []string{"hold"}, answer: answer}
		g.connected(f)
		r := f.start(server.Start{Input: "look"})
		f.goes(r.ID)
		f.answer(r)
		f.goes(r.ID)
		return f.readOf(r.ID, "c1")
	case "after another was refused":
		f := newFixture(t, use("c0", name, `{"folder":"Private"}`), done, look, done)
		(&mailbox{meets: []string{"hold", "no"}, answer: answer}).connected(f)
		r := f.start(server.Start{Input: "look"})
		f.goes(r.ID)
		f.answer(r)
		f.goes(r.ID)
		return f.readOf(r.ID, "c1")
	case "as an event":
		f := newFixture(t, look, done, done)
		(&mailbox{meets: []string{"later"}}).connected(f)
		r := f.start(server.Start{Input: "look"})
		f.goes(r.ID)
		payload := answer["content"].([]any)[0].(map[string]any)["text"].(string)
		if _, err := run.AnswerWait(ctx, f.runs, "t1", r.ID, "c1", json.RawMessage(payload), f.clock.now()); err != nil {
			t.Fatal(err)
		}
		f.goes(r.ID)
		return f.readOf(r.ID, "c1")
	case "after a restart", "sent once more":
		replies := []model.Reply{look, done}
		if name == "list_mails" {
			replies = []model.Reply{look, look, done} // a turn that only looks is taken again
		}
		f := newFixture(t, replies...)
		g := &mailbox{meets: []string{"stop"}, answer: answer}
		if way == "sent once more" {
			g.meets = append(g.meets, "lost")
		}
		r := f.start(server.Start{Input: "look"})
		g.restarts(t, f, g.connected(f), r.ID)
		return f.readOf(r.ID, "c1")
	}
	f := newFixture(t, look, done)
	(&mailbox{answer: answer}).connected(f)
	r := f.start(server.Start{Input: "look"})
	f.goes(r.ID)
	return f.readOf(r.ID, "c1")
}

// Whatever way an app's answer comes to the run, the run reads the same: each time with its date, how many are in the list where
// the call only looks, and no more than a result may hold.
func TestAnAnswerReadsTheSameWhateverWayItComes(t *testing.T) {
	answer := func(text, state string, refused bool) map[string]any {
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": refused,
			"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": state, "retry": "none"}}}
	}
	for _, c := range []struct {
		what, tool string
		answer     map[string]any
		has, hasnt []string
	}{
		{"a look at 18 mails", "list_mails", answer(mails(18, 1), "forwarded", false), []string{`"messages (counted)":18`, `1766800000 (2025-12-27)`}, []string{"(This is the first"}},
		{"a look at more than a result may hold", "list_mails", answer(mails(60, 300), "forwarded", false), []string{`"messages (counted)":60`, "(This is the first", "of the 60 that came"}, nil},
		{"an act's long answer", "move_mails", answer(mails(60, 300), "forwarded", false), []string{"(This is the first"}, []string{"(counted)"}},
		{"an act", "move_mails", answer(mails(18, 1), "forwarded", false), []string{`1766800000 (2025-12-27)`}, []string{"(counted)"}},
		{"a refusal", "list_mails", answer(mails(18, 1), "refused", true), []string{"m17"}, []string{"(counted)"}},
	} {
		once := readAfter(t, "at once", c.tool, c.answer)
		for _, s := range c.has {
			if !strings.Contains(once, s) {
				t.Errorf("%s: read without %q: %.300s", c.what, s, once)
			}
		}
		for _, s := range c.hasnt {
			if strings.Contains(once, s) {
				t.Errorf("%s: read with %q: %.300s", c.what, s, once)
			}
		}
		ways := []string{"after a yes", "after a restart", "after another was refused"}
		if c.tool == "move_mails" { // only an act is sent once more, or has its outcome come later
			ways = append(ways, "sent once more", "as an event")
		}
		for _, way := range ways {
			if got := readAfter(t, way, c.tool, c.answer); got != once {
				t.Errorf("%s, %s: read %d bytes, %.200s\nat once %d, %.200s", c.what, way, len(got), got, len(once), once)
			}
		}
	}
}

// A run whose person refused one call, and that stops with another call of the same tool out, goes on once it's restarted: what
// it may not send again doesn't keep it from the answer to what it sent.
func TestARunRefusedOnceGoesOnAfterARestart(t *testing.T) {
	f := newFixture(t, use("c1", "move_mails", `{"to":"Archive"}`), say("Waiting."),
		use("c2", "move_mails", `{"to":"Later"}`), say("Waiting."), use("c3", "move_mails", `{"to":"Done"}`), say("Moved."))
	g := &mailbox{meets: []string{"hold", "no", "hold", "", "stop"}, answer: moved}
	fresh := g.connected(f)
	r := f.start(server.Start{Input: "tidy up"})
	for range 2 { // the first is refused, and the second approved
		f.goes(r.ID)
		f.answer(r)
	}
	g.restarts(t, f, fresh, r.ID)
	if got := f.readOf(r.ID, "c3"); got != "moved 2" {
		t.Fatalf("read %q", got)
	}
}

// An outcome that comes after its tool was taken off the taf is still read: as it came, since nobody is left to say what it holds.
func TestAnOutcomeIsReadOnceItsToolIsGone(t *testing.T) {
	f := newFixture(t, use("c1", "move_mails", `{}`), say("Moving."), say("Moved."))
	(&mailbox{meets: []string{"later"}}).connected(f)
	r := f.start(server.Start{Input: "tidy up"})
	f.goes(r.ID)
	if _, err := run.AnswerWait(ctx, f.runs, "t1", r.ID, "c1", json.RawMessage(`{"moved":2}`), f.clock.now()); err != nil {
		t.Fatal(err)
	}
	f.r.Builder.Connect = func(context.Context, string, string, string, string) ([]tool.Tool, error) { return nil, nil }
	f.goes(r.ID)
	if got := f.readOf(r.ID, "c1"); got != `{"moved":2}` {
		t.Fatalf("read %q", got)
	}
}

// asked is how many calls with to in their input came to KIFF, one that comes again by its operation ID counted once.
func (g *mailbox) asked(to string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	calls := map[string]bool{}
	for _, c := range g.came {
		if strings.HasPrefix(c, "move_mails") && strings.Contains(c, `"`+to+`"`) {
			calls[c] = true
		}
	}
	return len(calls)
}

// What a run's person refused is never sent again in that run, wherever the run is cut off after it: KIFF would take it as a
// new call, and ask them once more, or send it where a Card has come to allow it since.
func TestWhatWasRefusedIsntSentAgainByARestart(t *testing.T) {
	archive := `{"to":"Archive"}`
	both := use("c3", "move_mails", archive)
	both.Blocks = append(both.Blocks, use("c4", "move_mails", `{"to":"Done"}`).Blocks...)
	both.Blocks = append(both.Blocks, use("c5", "charge_card", archive).Blocks...) // another tool, with the same words
	for _, c := range []struct {
		what    string
		meets   []string // once Archive is held and refused
		replies []model.Reply
		again   string // the call that asks for Archive once more
	}{
		{"in the turn that asks for it again", []string{"stop"}, []model.Reply{both, say("Moved.")}, "c3"},
		{"in that turn, after another pause", []string{"hold", "", "stop"}, []model.Reply{use("c2", "move_mails", `{"to":"Later"}`), say("Waiting."), both, say("Moved.")}, "c3"},
		{"before it acts again", []string{"stop"}, []model.Reply{use("c2", "list_mails", `{}`), use("c3", "move_mails", archive), say("Moved.")}, "c3"},
		{"once it has acted again", []string{"", "stop"}, []model.Reply{use("c2", "move_mails", `{"to":"Done"}`), use("c4", "list_mails", `{}`), use("c3", "move_mails", archive), say("Moved.")}, "c3"},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t, append([]model.Reply{use("c1", "move_mails", archive), say("Waiting.")}, c.replies...)...)
			g := &mailbox{meets: append([]string{"hold", "no"}, c.meets...), answer: moved}
			fresh := g.connected(f)
			r := f.start(server.Start{Input: "tidy up"})
			f.goes(r.ID)
			f.answer(r)
			asked := g.asked("Archive")
			if slices.Contains(c.meets, "hold") {
				f.goes(r.ID)
				f.answer(r)
			}
			g.restarts(t, f, fresh, r.ID)
			if got := f.readOf(r.ID, c.again); got != runner.NotAgain {
				t.Errorf("asked for once more, it read %q", got)
			}
			if len(c.replies[len(c.replies)-2].Blocks) > 1 {
				for _, other := range []string{"c4", "c5"} {
					if got := f.readOf(r.ID, other); got != "moved 2" {
						t.Errorf("%s, which nobody refused, read %q", other, got)
					}
				}
			}
			// Its first try, and the one that collected what its person said.
			if n := g.asked("Archive"); asked != 1 || n != 2 {
				t.Errorf("KIFF was asked for it %d times, and %d before the answer: want 2 and 1", n, asked)
			}
			if got := f.get(r.ID).NotAgain; len(got) != 1 {
				t.Errorf("kept as refused: %+v", got)
			}
		})
	}
}

// made is how many calls of name were made: one repeated by its operation ID is one.
func (g *mailbox) made(name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for call := range g.ended {
		if strings.HasPrefix(call, name) {
			n++
		}
	}
	return n
}

// moved is an app's answer to a call that acts.
var moved = map[string]any{"content": []any{map[string]any{"type": "text", "text": "moved 2"}},
	"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "retry": "none"}}}

// A run that is cut off once its person has answered it, and before it acts again, goes on from their answer, however often it's
// cut off there: it still knows what it did before it asked, and what they said, so it does neither again.
func TestARunCutOffAfterAnAnswerGoesOnFromIt(t *testing.T) {
	look := use("c3", "list_mails", `{}`)
	f := newFixture(t, use("c1", "move_mails", `{"to":"Done"}`), use("c2", "move_mails", `{"to":"Later"}`), say("Waiting."), look, look, say("Moved."))
	g := &mailbox{meets: []string{"", "hold", "", "stop", "stop"}, answer: moved}
	fresh := g.connected(f)
	r := f.start(server.Start{Input: "tidy up"})
	f.goes(r.ID)
	f.answer(r)
	sw := sweeper(f, fresh)
	go func() { _, _ = f.r.Execute(ctx, "t1", r.ID, nil) }()
	for n := range 2 {
		<-g.inFlow
		f.clock.add(runner.MaxRun + run.LeaseGrace + time.Second)
		if _, err := sw.Sweep(ctx, f.clock.now(), 10); err != nil {
			t.Fatal(err)
		}
		if got := f.get(r.ID); !got.Retrying() || got.Resumes != n+1 || !got.Retry.Equal(f.clock.now().Add(run.ResumeWaits[n])) {
			t.Fatalf("cut off %d times: %+v", n+1, got)
		}
		f.clock.add(run.ResumeWaits[n] + time.Second)
		if n == 0 {
			go func() { _, _ = sw.Sweep(ctx, f.clock.now(), 10) }()
		}
	}
	if _, err := sw.Sweep(ctx, f.clock.now(), 10); err != nil {
		t.Fatal(err)
	}
	if first, yes := f.readOf(r.ID, "c1"), f.readOf(r.ID, "c2"); first != "moved 2" || yes != "moved 2" {
		t.Errorf("read of its first call %q, and of the one its person approved %q", first, yes)
	}
	if done, later := g.asked("Done"), g.asked("Later"); done != 1 || later != 2 { // held, then collected
		t.Errorf("KIFF was asked for the first %d times and for the second %d", done, later)
	}
	// Its record says each once: held, then done.
	_, events, err := f.store.ReadRun(ctx, "t1", r.Session, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var called []string
	for _, e := range events {
		if e.Kind == session.Called && strings.Contains(string(e.Body), `"Later"`) {
			called = append(called, string(e.Body))
		}
	}
	if len(called) != 2 || !strings.Contains(called[1], `"`+agent.OutcomeDone+`"`) {
		t.Errorf("the record says of it %q", called)
	}
}

// A call that was out when its run was cut off, and whose answer the app lost, is told as not known: the restart asks KIFF what
// became of it, and sends it no second time by itself.
func TestACallsLostAnswerIsNeverSentAgain(t *testing.T) {
	f := newFixture(t, use("c1", "move_mails", `{"to":"Later"}`), say("Waiting."), use("c2", "move_mails", `{"to":"Done"}`), say("I don't know whether it moved."))
	g := &mailbox{meets: []string{"hold", "", "stop", "lost"}, answer: moved, unknown: true}
	fresh := g.connected(f)
	r := f.start(server.Start{Input: "tidy up"})
	f.goes(r.ID)
	f.answer(r)
	g.restarts(t, f, fresh, r.ID)
	var read string
	reqs := f.model.requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolResult && b.CallID == "c2" {
				read = b.Result
			}
		}
	}
	if !strings.Contains(read, "whether it took effect is unknown. Don't repeat it; check first.") {
		t.Errorf("it read %q", read)
	}
	if n := g.asked("Done"); n != 1 {
		t.Errorf("KIFF was asked for %d such calls, want the one", n)
	}
}

// payer is a model that makes the payment its person's last message asks for whenever nothing it reads says that it did, however
// often it's asked: a run that forgets what it paid pays again. Then it looks at the mails, and answers.
type payer struct {
	mu   sync.Mutex
	call int
}

func (p *payer) Turn(_ context.Context, req model.Request, _ func(string)) (model.Reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	paid, looked := false, false
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			switch {
			case b.Kind == model.Text && strings.Contains(b.Text, "Pay Ana"):
				paid, looked = false, false
			case b.Kind == model.ToolResult && strings.Contains(b.Result, "Held."):
				return say("It waits for your yes."), nil
			case b.Kind == model.ToolUse:
				paid, looked = paid || b.Tool == "charge_card", looked || b.Tool == "list_mails"
			}
		}
	}
	p.call++
	switch id := fmt.Sprintf("p%d", p.call); {
	case !paid:
		return use(id, "charge_card", `{"customer":"Ana","amount":12000}`), nil
	case !looked:
		return use(id, "list_mails", `{}`), nil
	default:
		return say("Ana's 120 euros are paid."), nil
	}
}

// cutting is a run store whose process ends as it stores a run that at names, before it's stored or after.
type cutting struct {
	*memory.Runs
	at     func(run.Run) bool
	after  bool
	inFlow chan struct{}
	gone   chan struct{}
}

func (c *cutting) Put(ctx context.Context, prev, next run.Run) error {
	if !c.at(next) {
		return c.Runs.Put(ctx, prev, next)
	}
	if c.after {
		if err := c.Runs.Put(ctx, prev, next); err != nil {
			return err
		}
	}
	c.inFlow <- struct{}{}
	<-c.gone
	return errors.New("the process is gone")
}

// A payment is made once, wherever its run is cut off: before it goes, between its answer and the keeping of that answer, or after;
// with nobody asked, or on its person's yes. The next one, that they ask for in a new message, is another.
func TestAPaymentIsMadeOnceWhereverItsRunIsCutOff(t *testing.T) {
	stored := func(results int) func(run.Run) bool {
		return func(r run.Run) bool { return r.Acting != nil && len(r.Acting.Results) == results }
	}
	recorded := func(r run.Run) bool { return r.Status == run.Running && r.Paused != nil && r.Paused.Recorded }
	for _, c := range []struct {
		what  string
		held  bool
		at    func(run.Run) bool
		after bool
	}{
		{"before it goes", false, stored(0), true},
		{"between its answer and the keeping of it", false, stored(1), false},
		{"once its answer is kept", false, stored(1), true},
		{"on a yes, between its answer and the keeping of it", true, recorded, false},
		{"on a yes, once its answer is kept", true, recorded, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			f, g := newFixture(t), &mailbox{answer: moved}
			if c.held {
				g.meets = []string{"hold"}
			}
			fresh := g.connected(f)
			p := &payer{}
			f.r.Builder.Model, fresh.Builder.Model = p, p
			r := f.start(server.Start{Input: "Pay Ana 120 euros."})
			if c.held {
				f.goes(r.ID)
				f.answer(r)
			}
			f.r.Runs = &cutting{Runs: f.runs, at: c.at, after: c.after, inFlow: g.inFlow, gone: g.gone}
			g.restarts(t, f, fresh, r.ID)
			if got := f.get(r.ID); got.Status != run.Completed || got.Resumes != 1 {
				t.Fatalf("restarted, it ended as %+v", got)
			}
			if n := g.made("charge_card"); n != 1 {
				t.Errorf("%d payments, want the one", n)
			}
			next := f.start(server.Start{Input: "Pay Ana 120 euros once more.", Session: r.Session})
			if _, err := fresh.Execute(ctx, "t1", next.ID, nil); err != nil {
				t.Fatal(err)
			}
			if n := g.made("charge_card"); n != 2 {
				t.Errorf("%d payments once they asked for one more, want 2", n)
			}
		})
	}
}

// A run that was cut off once its approved payment had gone, and that may collect nothing at its restart, never records that it
// wasn't sent.
func TestACutOffRunOfAHaltedAgentDoesntSayNotSent(t *testing.T) {
	recorded := func(r run.Run) bool { return r.Status == run.Running && r.Paused != nil && r.Paused.Recorded }
	for _, c := range []struct {
		what string
		stop func(*fixture, grants)
	}{
		{"its agent is halted", func(f *fixture, _ grants) {
			if _, err := f.agents.Halt(ctx, "t1", "rae", f.clock.now()); err != nil {
				t.Fatal(err)
			}
		}},
		{"its person lost the agent", func(_ *fixture, g grants) { g["ana"] = false }},
	} {
		t.Run(c.what, func(t *testing.T) {
			f, g, may := newFixture(t), &mailbox{answer: moved, meets: []string{"hold"}}, grants{"ana": true}
			fresh := g.connected(f)
			f.r.Access, fresh.Access = may.access, may.access
			p := &payer{}
			f.r.Builder.Model, fresh.Builder.Model = p, p
			r := f.start(server.Start{Input: "Pay Ana 120 euros.", Requester: ana})
			f.goes(r.ID)
			f.answer(r)
			f.r.Runs = &cutting{Runs: f.runs, at: recorded, inFlow: g.inFlow, gone: g.gone}
			go func() { _, _ = f.r.Execute(ctx, "t1", r.ID, nil) }()
			<-g.inFlow
			if g.made("charge_card") != 1 {
				t.Fatal("the payment hadn't gone")
			}
			c.stop(f, may)
			f.clock.add(runner.MaxRun + run.LeaseGrace + time.Second)
			restart(t, f, sweeper(f, fresh), r.ID, run.ResumeWaits[0])
			_, events, err := f.store.ReadRun(ctx, "t1", r.Session, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			unknown := false
			for _, e := range events {
				if strings.Contains(string(e.Body), "It was not sent") {
					t.Errorf("the record says of a payment that went: %s", e.Body)
				}
				unknown = unknown || strings.Contains(string(e.Body), "whether it went out is unknown")
			}
			if !unknown {
				t.Error("the record doesn't say that it's unknown whether the payment went")
			}
		})
	}
}

// A message goes with the line that an AI wrote it, and each time its run sends it on, after its person's yes or a restart, it's that
// same message, line and all: KIFF refuses another under its operation ID. The model reads its own words again.
func TestAMessageIsSentOnAsItWent(t *testing.T) {
	const line, wrote = "Written by an AI agent for Maria Lopez.", `{"to":"Ana","text":"The parts are in."}`
	stored := func(results int) func(run.Run) bool {
		return func(r run.Run) bool { return r.Acting != nil && len(r.Acting.Results) == results }
	}
	for _, c := range []struct {
		what   string
		meets  []string
		answer string // what its person says, once it's held
		at     func(run.Run) bool
		after  bool
		came   int
	}{
		{"on its person's yes", []string{"hold"}, "approved", nil, false, 2},
		{"cut off before it goes", nil, "", stored(0), true, 1},
		{"cut off between its answer and the keeping of it", nil, "", stored(1), false, 2},
		{"asked for again after a no", []string{"hold", "no"}, "refused", nil, false, 2},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t, use("c1", "move_mails", wrote), say("Waiting."), use("c2", "move_mails", wrote), say("Done."))
			if c.answer != "refused" {
				f = newFixture(t, use("c1", "move_mails", wrote), say("Waiting."), say("Done."))
			}
			g := &mailbox{answer: moved, meets: c.meets}
			fresh := g.connected(f)
			def := registrytest.Definition("t1", "rae")
			def.Disclose = &agent.Disclosure{Line: line, In: []agent.DisclosureIn{{Tool: "move_mails", Fields: []string{"text"}}}}
			if err := f.agents.Put(ctx, def); err != nil {
				t.Fatal(err)
			}
			r := f.start(server.Start{Input: "Tell Ana that the parts are in."})
			if c.at == nil {
				f.goes(r.ID)
				if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
					n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), c.answer
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				f.goes(r.ID)
			} else {
				f.r.Runs = &cutting{Runs: f.runs, at: c.at, after: c.after, inFlow: g.inFlow, gone: g.gone}
				g.restarts(t, f, fresh, r.ID)
			}
			if got := f.get(r.ID); got.Status != run.Completed {
				t.Fatalf("it ended as %+v", got)
			}
			if len(g.came) != c.came {
				t.Errorf("KIFF was sent it %d times, want %d: %q", len(g.came), c.came, g.came)
			}
			for _, came := range g.came {
				var in struct {
					To, Text string
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(came, "move_mails")), &in); err != nil || in.To != "Ana" || in.Text != line+"\n\nThe parts are in." {
					t.Errorf("KIFF was sent %s, %v", came, err)
				}
			}
			reqs := f.model.requests()
			for _, m := range reqs[len(reqs)-1].Messages {
				for _, b := range m.Blocks {
					if b.Kind == model.ToolUse && string(b.Input) != wrote {
						t.Errorf("the model reads its own call as %s", b.Input)
					}
				}
			}
		})
	}
}

// An app's good answer to a call that writes to somebody outside says that the app took it, whatever way the answer comes, and
// the taf is told that it says no more. What wasn't sent, a call that writes to nobody, and what the app itself says later have
// no such words, and the status that the run keeps is the app's.
func TestASendIsToldAsTakenAndNotAsArrived(t *testing.T) {
	const wrote = `{"to":"Ana","text":"The parts are in."}`
	sent := map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"id":"m1","status":"queued"}`}}}
	for _, c := range []struct {
		what, tool string
		meets      []string
		answer     string // what its person says, or the app's event, once the run waits
		cut        bool
		told       bool
		status     string // what the run keeps of what it did
	}{
		{what: "answered at once", tool: "move_mails", told: true, status: "queued"},
		{what: "after its person's yes", tool: "move_mails", meets: []string{"hold"}, answer: "approved", told: true},
		{what: "by a run that was restarted", tool: "move_mails", cut: true, told: true},
		{what: "the app's own word later", tool: "move_mails", meets: []string{"later"}, answer: "event"},
		{what: "no word came later", tool: "move_mails", meets: []string{"later"}, answer: "none"},
		{what: "its person's no", tool: "move_mails", meets: []string{"hold", "no"}, answer: "refused"},
		{what: "KIFF's no", tool: "move_mails", meets: []string{"no"}},
		{what: "its answer was lost", tool: "move_mails", meets: []string{"lost"}},
		{what: "one that writes to nobody", tool: "label_mails", status: "queued"},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t, use("c1", c.tool, wrote), say("Waiting."), say("Done."))
			if c.answer == "" {
				f = newFixture(t, use("c1", c.tool, wrote), say("Done."))
			}
			g := &mailbox{answer: sent, meets: c.meets}
			fresh := g.connected(f)
			def := registrytest.Definition("t1", "rae")
			def.Disclose = &agent.Disclosure{Line: "Written by an AI agent.", In: []agent.DisclosureIn{{Tool: "move_mails", Fields: []string{"text"}}}}
			if err := f.agents.Put(ctx, def); err != nil {
				t.Fatal(err)
			}
			r := f.start(server.Start{Input: "Tell Ana that the parts are in."})
			if c.cut {
				f.r.Runs = &cutting{Runs: f.runs, at: func(r run.Run) bool { return r.Acting != nil && len(r.Acting.Results) == 1 }, inFlow: g.inFlow, gone: g.gone}
				g.restarts(t, f, fresh, r.ID)
			} else {
				f.goes(r.ID)
			}
			switch c.answer {
			case "":
			case "event":
				if _, err := run.AnswerWait(ctx, f.runs, "t1", r.ID, "c1", json.RawMessage(`{"id":"m1","arrived":true}`), f.clock.now()); err != nil {
					t.Fatal(err)
				}
				f.goes(r.ID)
			case "none":
				f.clock.add(16 * time.Minute)
				f.goes(r.ID)
			default:
				if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
					n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), c.answer
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				f.goes(r.ID)
			}
			got := f.get(r.ID)
			if got.Status != run.Completed {
				t.Fatalf("it ended as %+v", got)
			}
			times, results := 0, 0
			for _, q := range f.model.requests() {
				for _, m := range q.Messages {
					for _, b := range m.Blocks {
						if b.Kind == model.ToolResult && b.CallID == "c1" {
							results++
							times = strings.Count(b.Result, agent.TookIt)
							if c.answer != "" && results == 1 && times != 0 {
								t.Errorf("told while it waited: %s", b.Result)
							}
						}
					}
				}
			}
			if want := map[bool]int{true: 1}[c.told]; results == 0 || times != want {
				t.Errorf("told %d times in what the run reads last, want %d", times, want)
			}
			if c.status != "" && (len(got.Done) != 1 || got.Done[0].Status != c.status) {
				t.Errorf("the run keeps %+v, want the app's %q", got.Done, c.status)
			}
		})
	}
}

// What a turn sets aside stays aside when its run is cut off and restarted: the turn is stored with what each such call got back,
// so nothing of it reaches KIFF that wasn't going to, a call kept for the run's end goes there once, and the record says each once.
func TestWhatATurnSetsAsideStaysAside(t *testing.T) {
	turn := func(calls ...model.Block) model.Reply {
		return model.Reply{Blocks: calls, Stop: model.CallTools, Usage: model.Usage{InputTokens: 100, OutputTokens: 10}}
	}
	call := func(id, name string) model.Block {
		return model.Block{Kind: model.ToolUse, CallID: id, Tool: name, Input: json.RawMessage(`{"to":"` + id + `"}`)}
	}
	// at is the first storing of the turn that makes call id, or the second.
	at := func(id string, nth int) func(run.Run) bool {
		return func(r run.Run) bool {
			if r.Acting == nil || !slices.ContainsFunc(r.Acting.Reply.Blocks, func(b model.Block) bool { return b.CallID == id }) {
				return false
			}
			nth--
			return nth == 0
		}
	}
	for _, c := range []struct {
		what  string
		turns []model.Reply
		meets []string
		at    func(run.Run) bool
		after bool
		came  []string // the calls KIFF was sent, in order, a repeat of one left out
		aside string   // the call that's set aside, and what the model reads of it
		reads string
	}{
		{"a message kept for the run's end", []model.Reply{turn(call("c1", "move_mails"))}, nil, at("c1", 1), true, []string{"c1"}, "c1", agent.KeptText},
		{"a call held back after a refusal", []model.Reply{turn(call("c1", "label_mails")), turn(call("c2", "label_mails")), turn(call("c3", "label_mails"))},
			[]string{"no", "no"}, at("c3", 1), true, []string{"c1", "c2"}, "c3", agent.AfterTwoRefusals},
		{"an act beside a look", []model.Reply{turn(call("c1", "list_mails"), call("c2", "label_mails"))}, nil, at("c1", 1), true, []string{"c1"}, "c2", agent.OneAtATime},
		{"one that the record says already", []model.Reply{turn(call("c1", "list_mails"), call("c2", "label_mails")), turn(call("c3", "label_mails")), turn(call("c3", "label_mails"))},
			nil, at("c3", 1), false, []string{"c1", "c3"}, "c2", agent.OneAtATime},
		{"a delete, before the others of its turn", []model.Reply{turn(call("c1", "label_mails"), call("c2", "remove_mails"))}, nil, at("c1", 1), true, []string{"c1", "c2"}, "c2", agent.KeptText},
		{"a delete that went, its answer lost", []model.Reply{turn(call("c1", "label_mails"), call("c2", "remove_mails"))}, []string{"", "stop"}, at("c1", 99), true, []string{"c1", "c2"}, "", ""},
		{"a delete, once the others went", []model.Reply{turn(call("c1", "label_mails"), call("c2", "remove_mails"))}, nil, at("c1", 2), true, []string{"c1", "c2"}, "", ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newFixture(t, append(c.turns, say("Done."))...)
			g := &mailbox{answer: moved, meets: c.meets}
			fresh := g.connected(f)
			f.r.KeepSends, fresh.KeepSends = true, true
			r := f.start(server.Start{Input: "Tidy up."})
			f.r.Runs = &cutting{Runs: f.runs, at: c.at, after: c.after, inFlow: g.inFlow, gone: g.gone}
			g.restarts(t, f, fresh, r.ID)
			if got := f.get(r.ID); got.Status != run.Completed || got.Resumes != 1 || len(got.Withheld) != 0 {
				t.Fatalf("it ended as %+v", got)
			}
			var came []string
			sent, times := map[string]bool{}, map[string]int{}
			for _, x := range g.came {
				var in struct{ To string }
				if err := json.Unmarshal([]byte(x[strings.Index(x, "{"):]), &in); err != nil {
					t.Fatal(err)
				}
				times[in.To]++
				if !sent[x] {
					came = append(came, in.To)
				}
				sent[x] = true
			}
			if !slices.Equal(came, c.came) {
				t.Errorf("KIFF was sent %q, want %q", came, c.came)
			}
			// What was set aside goes once at the run's end, or not at all: no repeat of it is right.
			want := 0
			if slices.Contains(c.came, c.aside) {
				want = 1
			}
			if c.aside != "" && times[c.aside] != want {
				t.Errorf("KIFF was sent %s %d times, want %d: %q", c.aside, times[c.aside], want, g.came)
			}
			reads := map[string]string{}
			reqs := f.model.requests()
			for _, m := range reqs[len(reqs)-1].Messages {
				for _, b := range m.Blocks {
					if b.Kind == model.ToolResult {
						reads[b.CallID] = b.Result
					}
				}
			}
			if c.aside != "" && reads[c.aside] != c.reads {
				t.Errorf("the model reads of %s: %q", c.aside, reads[c.aside])
			}
			// The record says of it, once, that it was set aside.
			_, events, err := f.store.ReadRun(ctx, "t1", r.Session, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]int{}
			for _, e := range events {
				if e.Kind == session.Called {
					said[string(e.Body)]++
				}
			}
			unmade := 0
			for body, n := range said {
				if n != 1 {
					t.Errorf("the record says %d times %s", n, body)
				}
				if strings.Contains(body, `"`+c.aside+`"`) && slices.ContainsFunc([]string{agent.OutcomeKept, agent.OutcomeStopped, agent.OutcomeNotMade}, func(o string) bool { return strings.Contains(body, `"outcome":"`+o) }) {
					unmade++
				}
			}
			if want := min(len(c.aside), 1); unmade != want {
				t.Errorf("the record says %d times that a call was set aside, want %d: %v", unmade, want, said)
			}
		})
	}
}

// collected is how many times a held call was asked for by the operation KIFF named for it.
func (g *mailbox) collected(op string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.came {
		if strings.Contains(c, `"op-`+op+`"`) {
			n++
		}
	}
	return n
}

// whole is run id's result of its call as the model read it, our words with it.
func (f *fixture) whole(id, call string) string {
	f.t.Helper()
	reqs := f.model.requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.ToolResult && b.CallID == call {
				return b.Result
			}
		}
	}
	f.t.Fatalf("no answer to %s", call)
	return ""
}

// told is every text the model was given in its last request.
func (f *fixture) told() string {
	var out strings.Builder
	reqs := f.model.requests()
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if b.Kind == model.Text {
				out.WriteString(b.Text + "\n")
			}
		}
	}
	return out.String()
}

// twice is one turn that asks for the same call two times, beside one that differs in an argument.
func twice(name string, other bool) model.Reply {
	both := use("c1", name, `{"to":"Archive"}`)
	both.Blocks = append(both.Blocks, use("c2", name, `{ "to": "Archive" }`).Blocks...)
	if other {
		both.Blocks = append(both.Blocks, use("c3", name, `{"to":"Later"}`).Blocks...)
	}
	return both
}

// One answer to the question that two equal calls share ends the wait of both: the run goes on by it, the app gets one request at
// most, and the second call has the first's answer, said to be that one's and counted once.
func TestTwoEqualCallsOfATurnGoOnByOneAnswer(t *testing.T) {
	for _, c := range []struct {
		what, tool  string
		answer      string // what KIFF records, "" where the hold runs out with nobody's word
		meets       string
		read, tally string
		done        int
	}{
		{"a yes", "move_mails", "approved", "", "moved 2", "move_mails: 1 sent, 0 held, 0 refused, 0 failed", 1},
		{"a yes to a payment", "charge_card", "approved", "", "moved 2", "charge_card: 1 sent, 0 held, 0 refused, 0 failed", 1},
		{"a yes to a delete", "remove_mails", "approved", "", "moved 2", "remove_mails: 1 sent, 0 held, 0 refused, 0 failed", 1},
		{"a no", "move_mails", "refused", "no", "The owner refused it.", "move_mails: 0 sent, 0 held, 1 refused, 0 failed", 0},
		{"nobody's word", "move_mails", "", "no", "The owner refused it.", "move_mails: 0 sent, 0 held, 1 refused, 0 failed", 0},
	} {
		for _, cut := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, cut off: %v", c.what, cut), func(t *testing.T) {
				look := use("c9", "list_mails", `{}`)
				replies := []model.Reply{twice(c.tool, false), say("Waiting."), look, say("Done.")}
				if cut {
					replies = []model.Reply{twice(c.tool, false), say("Waiting."), look, look, say("Done.")}
				}
				f := newFixture(t, replies...)
				g := &mailbox{meets: []string{"hold", "hold", c.meets}, answer: moved, expires: f.clock.now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}
				if cut {
					g.meets = append(g.meets, "stop")
				}
				fresh := g.connected(f)
				r := f.start(server.Start{Input: "tidy up"})
				f.goes(r.ID)
				paused := f.get(r.ID)
				if len(paused.Requirements) != 2 || paused.Requirements[0].Exception != paused.Requirements[1].Exception {
					t.Fatalf("paused on %+v, want two calls on one question", paused.Requirements)
				}
				if c.answer == "" {
					f.clock.add(paused.Requirements[0].Expires.Sub(f.clock.now()) + time.Minute)
				} else if _, err := run.Answer(ctx, f.runs, "t1", "exc_1", c.answer, f.clock.now()); err != nil {
					t.Fatal(err)
				}
				collected := 1
				if cut { // before it acted again, so the answer is collected once more
					collected = 2
					g.restarts(t, f, fresh, r.ID)
				} else {
					f.goes(r.ID)
				}
				if n := g.collected("1"); n != collected {
					t.Errorf("the answer was collected %d times, want %d: the second call was asked for too: %q", n, collected, g.came)
				}
				for _, id := range []string{"c1", "c2"} {
					if got := f.readOf(r.ID, id); got != c.read {
						t.Errorf("%s read %q, want %q", id, got, c.read)
					}
				}
				whole := f.whole(r.ID, "c2")
				if !strings.HasPrefix(whole, runner.AskedTwice) || strings.HasPrefix(f.whole(r.ID, "c1"), runner.AskedTwice) {
					t.Errorf("the second reads %q", whole)
				}
				got := f.get(r.ID)
				ofIt := 0
				for _, d := range got.Done {
					if strings.Contains(string(d.Input), "Archive") {
						ofIt++
					}
				}
				if ofIt != c.done {
					t.Errorf("kept as done %d times, want %d: %+v", ofIt, c.done, got.Done)
				}
				if said := f.told(); !strings.Contains(said, c.tally) || strings.Count(said, agent.OutcomeSame) != 1 {
					t.Errorf("counted without %q, or the second not said to be the first: %s", c.tally, said)
				}
			})
		}
	}
}

// A call beside them that differs in an argument has a question of its own: the one answer isn't its answer, and the run waits for it.
func TestAnotherCallOfTheTurnWaitsForItsOwnAnswer(t *testing.T) {
	f := newFixture(t, twice("move_mails", true), say("Waiting."), say("Done."))
	g := &mailbox{meets: []string{"hold", "hold", "hold"}, answer: moved, own: true}
	g.connected(f)
	r := f.start(server.Start{Input: "tidy up"})
	f.goes(r.ID)
	reqs := f.get(r.ID).Requirements
	if len(reqs) != 3 || reqs[0].Exception != reqs[1].Exception || reqs[2].Exception == reqs[0].Exception {
		t.Fatalf("paused on %+v", reqs)
	}
	if _, err := run.Answer(ctx, f.runs, "t1", reqs[0].Exception, "approved", f.clock.now()); err != nil {
		t.Fatal(err)
	}
	if got := f.get(r.ID); !got.Requirements[2].Answered.IsZero() || got.Requirements[2].Resolved(f.clock.now()) {
		t.Fatalf("the other call was answered with them: %+v", got.Requirements[2])
	}
	if _, err := run.Answer(ctx, f.runs, "t1", reqs[2].Exception, "approved", f.clock.now()); err != nil {
		t.Fatal(err)
	}
	f.goes(r.ID)
	if got := f.get(r.ID); got.Status != run.Completed || len(got.Done) != 2 {
		t.Fatalf("ended as %s with %+v done, want both notebooks' one and the other", got.Status, got.Done)
	}
}

// A yes whose alert never came, or reached the first of two equal calls alone: nobody continues the run, and the sweep asks
// KIFF for it. The run goes on to its end, and what was approved is sent once.
func TestAYesNobodyBroughtIsAskedForAndTheRunEnds(t *testing.T) {
	for _, half := range []bool{false, true} {
		t.Run(fmt.Sprintf("its first call answered: %v", half), func(t *testing.T) {
			f := newFixture(t, twice("move_mails", false), say("Waiting."), say("Done."))
			g := &mailbox{meets: []string{"hold", "hold", ""}, answer: moved, expires: f.clock.now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}
			fresh := g.connected(f)
			r := f.start(server.Start{Input: "tidy up"})
			f.goes(r.ID)
			if half {
				if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
					n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), "approved"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			sw := sweeper(f, fresh)
			sw.Answers = func(context.Context, run.Run) (map[string]string, error) {
				return map[string]string{"exc_1": "approved"}, nil
			}
			for range 8 {
				f.clock.add(time.Minute)
				if _, err := sw.Sweep(ctx, f.clock.now(), 10); err != nil {
					t.Fatal(err)
				}
			}
			got := f.get(r.ID)
			if got.Status != run.Completed || got.Output != "Done." || len(got.Done) != 1 {
				t.Fatalf("ended as %s, %q, with %+v done", got.Status, got.Output, got.Done)
			}
			if n := g.collected("1"); n != 1 {
				t.Errorf("collected %d times: %q", n, g.came)
			}
		})
	}
}
