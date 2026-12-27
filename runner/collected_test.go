package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// mailbox is KIFF's gateway with a look and an act. meets is what its calls meet, one after the other: "hold" holds one for its
// person, "no" says that they refused it, "stop" takes it and never comes back, "lost" says that its answer was lost, "later" says
// that its outcome comes as an event, and anything else, or a call past the last, gets answer. A call repeated by its operation ID
// is one more: KIFF answers it once its person said yes, or for a run that was restarted.
type mailbox struct {
	mu     sync.Mutex
	meets  []string
	answer map[string]any
	inFlow chan struct{}
	gone   chan struct{}
}

func (g *mailbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/reconcile") { // the call whose answer was lost had no effect
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "final no-effect outcome reconciled"})
		return
	}
	var msg struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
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
		}}
	case "tools/call":
		g.mu.Lock()
		meets := ""
		if len(g.meets) > 0 {
			meets, g.meets = g.meets[0], g.meets[1:]
		}
		g.mu.Unlock()
		switch meets {
		case "hold":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Held."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "held", "operation_id": "op-1", "exception_id": "exc_1", "sent": "no", "retry": "same_call"}}}
		case "no":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "The owner refused it."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "refused", "sent": "no", "retry": "new_call"}}}
		case "lost":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Its response was lost."}}, "isError": true,
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "unknown", "invocation": "tc-1", "retry": "none"}}}
		case "later":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"id":"mv_1"}`}},
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "sent": "yes", "retry": "none",
					"wait": map[string]any{"grant": "grt_mail", "event": "MAILS_MOVED", "key": "mv_1", "timeout_s": 900, "words": "It says when they moved."}}}}
		case "stop":
			close(g.inFlow)
			<-g.gone
			return
		default:
			result = g.answer
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
}

// mails is an app's answer: n mails, each with two hours as the app gives them, one of which only its tool's schema says is one.
func mails(n, words int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `%s{"id":"m%d","received_at":%d,"slot":%d,"body":"%s"}`, strings.Repeat(",", min(i, 1)), i, 1766800000+i*3600, 1766900000+i, strings.Repeat("word ", words))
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
	g := &mailbox{meets: []string{"hold", "no", "hold", "", "stop"}, answer: map[string]any{"content": []any{map[string]any{"type": "text", "text": "moved 2"}},
		"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "retry": "none"}}}}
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
