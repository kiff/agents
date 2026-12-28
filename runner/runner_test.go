package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/runner"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/usage"
)

var ctx = context.Background()

// script is a fake model: it answers each turn with the next reply, and keeps
// the requests it was sent. onTurn, if set, runs as each turn is answered,
// with its number from 1: what the owner does while the model writes.
type script struct {
	mu      sync.Mutex
	replies []model.Reply
	reqs    []model.Request
	onTurn  func(n int)
	// fail, when set, is every turn's error once the replies run out.
	fail error
}

func (s *script) Turn(ctx context.Context, req model.Request, onText func(string)) (model.Reply, error) {
	if err := ctx.Err(); err != nil {
		return model.Reply{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	// As a model's API would: every message has a role and content, and the
	// roles alternate. A request shaped otherwise is a bug in what built it.
	for i, m := range req.Messages {
		switch {
		case m.Role == "" || len(m.Blocks) == 0:
			return model.Reply{}, fmt.Errorf("script: message %d has no role or no content (%+v)", i, m)
		case i > 0 && req.Messages[i-1].Role == m.Role:
			return model.Reply{}, fmt.Errorf("script: messages %d and %d are both %s", i-1, i, m.Role)
		}
	}
	if len(s.reqs) > len(s.replies) && s.fail != nil {
		return model.Reply{}, s.fail
	}
	if len(s.reqs) > len(s.replies) {
		return model.Reply{}, errors.New("script: no more replies")
	}
	r := s.replies[len(s.reqs)-1]
	for _, b := range r.Blocks {
		if b.Kind == model.Text && onText != nil {
			onText(b.Text)
		}
	}
	if s.onTurn != nil {
		s.onTurn(len(s.reqs))
	}
	return r, nil
}

func (s *script) add(replies ...model.Reply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, replies...)
}

func (s *script) requests() []model.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

func say(text string) model.Reply {
	return model.Reply{Blocks: []model.Block{{Kind: model.Text, Text: text}}, Stop: model.EndTurn, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
}

func use(id, name, input string) model.Reply {
	return model.Reply{Blocks: []model.Block{{Kind: model.ToolUse, CallID: id, Tool: name, Input: json.RawMessage(input)}}, Stop: model.CallTools,
		Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
}

// gatewayTool is a write tool through KIFF's gateway. Each call runs onCall,
// if set, and returns result.
type gatewayTool struct {
	name   string
	result tool.Result
	onCall func()
	// onCtx, when set, runs with each call's context: a test reads what the loop marked it with.
	onCtx func(context.Context)
	// trials are the trial marks its calls were made with, in order (a
	// zero Trial for an ordinary call).
	trials []run.Trial
}

func (g *gatewayTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: g.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (g *gatewayTool) Access() tool.Access { return tool.Write }
func (g *gatewayTool) Gateway() bool       { return true }
func (g *gatewayTool) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	t, _ := run.TrialFrom(ctx)
	g.trials = append(g.trials, t)
	if g.onCall != nil {
		g.onCall()
	}
	if g.onCtx != nil {
		g.onCtx(ctx)
	}
	return g.result, nil
}

type keys struct{}

func (keys) Key(context.Context, string, string) (string, error) { return "key", nil }

// clock is a test clock that only moves when told to.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fixture is a runner on memory stores, with t1's agent "rae", a scripted
// model and one gateway tool, "stripe_refund".
type fixture struct {
	t      testing.TB
	clock  *clock
	runs   *memory.Runs
	store  *memory.Store
	agents *memory.Agents
	model  *script
	refund *gatewayTool
	r      *runner.Runner
	// connectErr, when set, is what connecting to the gateway fails with.
	connectErr error
	// extra are more gateway tools, after stripe_refund.
	extra []tool.Tool
}

func newFixture(t testing.TB, replies ...model.Reply) *fixture {
	t.Helper()
	c := &clock{t: time.Now().UTC().Truncate(time.Second)}
	f := &fixture{t: t, clock: c, runs: memory.NewRunsAt(c.now), store: memory.NewAt(c.now), agents: memory.NewAgents(),
		model: &script{replies: replies}, refund: &gatewayTool{name: "stripe_refund", result: tool.Result{Text: "refunded"}}}
	if err := f.agents.Put(ctx, registrytest.Definition("t1", "rae")); err != nil {
		t.Fatal(err)
	}
	f.r = f.newRunner()
	return f
}

// newRunner is a runner on the fixture's stores, as a fresh process would
// have one.
func (f *fixture) newRunner() *runner.Runner {
	return &runner.Runner{Runs: f.runs, Sessions: f.store, Now: f.clock.now,
		Builder: &registry.Builder{Agents: f.agents, Secrets: keys{}, Model: f.model, Gateways: []string{"https://gateway.test/mcp"},
			Connect: func(context.Context, string, string, string, string) ([]tool.Tool, error) {
				if f.connectErr != nil {
					return nil, f.connectErr
				}
				return append([]tool.Tool{f.refund}, f.extra...), nil
			}}}
}

func (f *fixture) start(s server.Start) run.Run {
	f.t.Helper()
	if s.Tenant == "" {
		s.Tenant, s.Agent, s.Trigger = "t1", "rae", run.ByOwner
	}
	f.clock.add(time.Second) // a session's runs are in the order they began
	r, err := f.r.Start(ctx, s)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// runs0 is the fixture's newest run.
func (f *fixture) runs0() run.Run {
	f.t.Helper()
	list, err := f.runs.List(ctx, "t1", "rae", 1)
	if err != nil || len(list) == 0 {
		f.t.Fatalf("no run: %v", err)
	}
	return list[0]
}

func (f *fixture) get(id string) run.Run {
	f.t.Helper()
	r, err := f.runs.Get(ctx, "t1", id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) events(r run.Run) []session.EventKind {
	f.t.Helper()
	_, events, err := f.store.ReadRun(ctx, "t1", r.Session, r.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []session.EventKind
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return out
}

func (f *fixture) state(r run.Run) session.RunState {
	f.t.Helper()
	st, err := f.store.State(ctx, "t1", r.Session, r.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return st
}

func TestStartStoresAPendingRunInANewSession(t *testing.T) {
	f := newFixture(t)
	r := f.start(server.Start{Input: "refund order 42"})
	if r.Status != run.Pending || r.Input != "refund order 42" || r.Trigger != run.ByOwner || r.Session == "" {
		t.Fatalf("started %+v", r)
	}
	if got := f.get(r.ID); !run.Same(got, r) || got.Status != run.Pending {
		t.Fatalf("stored %+v", got)
	}
	s, _, err := f.store.Read(ctx, "t1", r.Session)
	if err != nil || s.Agent != "rae" || s.Kind != session.KindChat {
		t.Fatalf("the owner's run is in session %+v, %v; want a chat of rae's", s, err)
	}

	job := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "sch-1", Input: "reconcile"})
	if job.Source != "sch-1" {
		t.Fatalf("a schedule's run has source %q", job.Source)
	}
	if s, _, _ := f.store.Read(ctx, "t1", job.Session); s.Kind != session.KindRun {
		t.Fatalf("a schedule's run is in a %s session, want a job's", s.Kind)
	}
}

func TestStartInTheConversationsSession(t *testing.T) {
	f := newFixture(t)
	first := f.start(server.Start{Input: "hello"})
	next := f.start(server.Start{Session: first.Session, Input: "and again"})
	if next.Session != first.Session || next.ID == first.ID {
		t.Fatalf("the second message is run %s in %s, want a new run in %s", next.ID, next.Session, first.Session)
	}
}

// A requester's new session is theirs, and the run says who asked (#219).
// Another person can't go on in it; a session with no owner (from before
// owners) is still anyone's.
func TestARequestersSessionIsTheirs(t *testing.T) {
	f := newFixture(t)
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	luis := run.Requester{Kind: run.ByMember, ID: "luis"}
	r := f.start(server.Start{Input: "refund order 42", Requester: ana})
	if r.Requester != ana {
		t.Fatalf("the run's requester = %+v", r.Requester)
	}
	if s, _, err := f.store.Read(ctx, "t1", r.Session); err != nil || s.Owner != "member:ana" {
		t.Fatalf("the session = %+v, %v; want ana's", s, err)
	}
	if !r.NewSession {
		t.Fatal("the run that opened ana's session doesn't say so")
	}
	if next := f.start(server.Start{Session: r.Session, Input: "and again", Requester: ana}); next.Session != r.Session || next.NewSession {
		t.Fatalf("ana's next message is in %s (new %v), want %s, not new", next.Session, next.NewSession, r.Session)
	}
	if got, err := f.runs.Get(ctx, "t1", r.ID); err != nil || !got.NewSession {
		t.Fatalf("stored, the run = %+v, %v; want new_session kept", got, err)
	}
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: r.Session, Input: "x", Requester: luis}); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("luis going on in ana's session: %v, want not found", err)
	}
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: r.Session, Input: "x"}); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("no requester going on in ana's session: %v, want not found", err)
	}
	old := f.start(server.Start{Input: "hello"}) // no requester: a session with no owner
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: old.Session, Input: "x", Requester: luis}); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("luis going on in a session with no owner: %v, want not found", err)
	}
	if next := f.start(server.Start{Session: old.Session, Input: "and again"}); next.Session != old.Session {
		t.Fatalf("no requester going on in a session with no owner is in %s, want %s", next.Session, old.Session)
	}
}

func TestStartRefuses(t *testing.T) {
	f := newFixture(t)
	if err := f.agents.Put(ctx, registrytest.Definition("t1", "other")); err != nil {
		t.Fatal(err)
	}
	if err := f.agents.Put(ctx, registrytest.Definition("t2", "rae")); err != nil {
		t.Fatal(err)
	}
	theirs := f.start(server.Start{Tenant: "t1", Agent: "other", Trigger: run.ByOwner, Input: "hi"})
	cases := map[string]struct {
		s    server.Start
		want error
	}{
		"another agent's session":  {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: theirs.Session, Input: "x"}, session.ErrNotFound},
		"another tenant's session": {server.Start{Tenant: "t2", Agent: "rae", Trigger: run.ByOwner, Session: theirs.Session, Input: "x"}, session.ErrNotFound},
		"no such session":          {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: "nope", Input: "x"}, session.ErrNotFound},
		"no such agent":            {server.Start{Tenant: "t1", Agent: "nobody", Trigger: run.ByOwner, Input: "x"}, registry.ErrNotFound},
		"no input":                 {server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner}, nil},
		"no trigger":               {server.Start{Tenant: "t1", Agent: "rae", Input: "x"}, nil},
	}
	before, _ := f.runs.List(ctx, "t1", "rae", 100)
	for name, c := range cases {
		_, err := f.r.Start(ctx, c.s)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	if after, _ := f.runs.List(ctx, "t1", "rae", 100); len(after) != len(before) {
		t.Fatalf("refused starts stored %d runs", len(after)-len(before))
	}
}

// A run queued behind its thread's run (After) is stored waiting, looked at
// again in QueueLook, and Execute leaves it alone: the sweep starts it once
// the run before it is done.
func TestAQueuedRunWaitsForItsThread(t *testing.T) {
	f := newFixture(t, say("Done."))
	first := f.start(server.Start{Input: "refund order 42"})
	queued := f.start(server.Start{Input: "refund order 43", Session: first.Session, After: first.ID})
	if queued.After != first.ID || !queued.Wait.Equal(f.clock.now().UTC().Add(run.QueueLook)) || queued.Status != run.Pending {
		t.Fatalf("queued %+v", queued)
	}
	got, err := f.r.Execute(ctx, "t1", queued.ID, nil)
	if !errors.Is(err, run.ErrQueued) || got.Status != run.Pending || got.Claim != "" {
		t.Fatalf("executing a queued run: %s, claim %q, %v", got.Status, got.Claim, err)
	}
}

func TestExecuteRunsToAnAnswer(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Refunded order 42."))
	r := f.start(server.Start{Input: "refund order 42"})
	var text strings.Builder
	var kinds []agent.EventKind
	got, err := f.r.Execute(ctx, "t1", r.ID, func(e agent.Event) {
		kinds = append(kinds, e.Kind)
		text.WriteString(e.Text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || got.Stop != string(agent.Answered) || got.Output != "Refunded order 42." ||
		got.Turns != 2 || got.Cost != 9000 || got.Claim != "" || !got.Lease.IsZero() {
		t.Fatalf("ended %+v", got)
	}
	// The definition keeps usage for 90 days, the longest of its rules.
	if want := f.clock.now().Add(90 * 24 * time.Hour); !got.Expires.Equal(want) {
		t.Fatalf("expires %v, want %v", got.Expires, want)
	}
	if stored := f.get(r.ID); stored.Version != got.Version || stored.Status != run.Completed {
		t.Fatalf("returned version %d, stored %+v", got.Version, stored)
	}
	if text.String() != "Refunded order 42." || !slices.Equal(kinds, []agent.EventKind{agent.CallStart, agent.CallResult, agent.TextDelta}) {
		t.Fatalf("streamed %v %q", kinds, text.String())
	}
	// The recording ended: tool calls, kept only until the end, are gone.
	// Timing writes no event of its own: it rides on each turn's Usage (kiff/tafs#214).
	want := []session.EventKind{session.OwnerMessage, session.Usage, session.Called, session.Usage, session.AgentMessage}
	if got := f.events(r); !slices.Equal(got, want) {
		t.Fatalf("recorded %v, want %v", got, want)
	}
	if st := f.state(r); !st.Ended {
		t.Fatalf("recording %+v, want ended", st)
	}
}

// A job's last answer is its report.
func TestAJobReports(t *testing.T) {
	f := newFixture(t, say("All reconciled."))
	r := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "sch-1", Input: "reconcile"})
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.events(r); !slices.Contains(got, session.Report) {
		t.Fatalf("recorded %v, want a report", got)
	}
}

func TestExecuteClaimsOnce(t *testing.T) {
	f := newFixture(t, say("done"))
	r := f.start(server.Start{Input: "go"})
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.newRunner().Execute(ctx, "t1", r.ID, nil); !errors.Is(err, run.ErrTransition) {
		t.Fatalf("executing a completed run again: %v", err)
	}
	if _, err := f.r.Execute(ctx, "t2", r.ID, nil); !errors.Is(err, run.ErrNotFound) {
		t.Fatalf("another tenant executed the run: %v", err)
	}
	if n := len(f.model.requests()); n != 1 {
		t.Fatalf("the model was called %d times, want once", n)
	}
}

// A caller that goes away doesn't stop the run: its stream is picked back up
// with resume.
func TestExecuteOutlivesItsCaller(t *testing.T) {
	f := newFixture(t, say("done"))
	r := f.start(server.Start{Input: "go"})
	gone, cancel := context.WithCancel(ctx)
	cancel()
	got, err := f.r.Execute(gone, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("a run whose caller left: %+v, %v", got, err)
	}
}

// The lease reaches run.LeaseSpan ahead, and never past a minute after the
// caller's deadline.
func TestExecuteLeasesToTheDeadline(t *testing.T) {
	f := newFixture(t)
	var lease time.Time
	f.model.add(use("c1", "stripe_refund", `{}`), say("done"))
	r := f.start(server.Start{Input: "go"})
	f.refund.onCall = func() { lease = f.get(r.ID).Lease }
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if want := f.clock.now().Add(run.LeaseSpan); !lease.Equal(want) {
		t.Fatalf("lease %v, want %v", lease, want)
	}
	f.model.add(use("c1", "stripe_refund", `{}`), say("done"))
	r = f.start(server.Start{Input: "go"})
	deadline := f.clock.now().Add(time.Minute)
	dctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if _, err := f.r.Execute(dctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if want := deadline.Add(run.LeaseGrace); !lease.Equal(want) {
		t.Fatalf("lease %v, want %v", lease, want)
	}
}

func TestHistoryIsTheSessionsFinishedRuns(t *testing.T) {
	f := newFixture(t, say("Hi."), say("Order 42 is paid."))
	first := f.start(server.Start{Input: "hello"})
	if _, err := f.r.Execute(ctx, "t1", first.ID, nil); err != nil {
		t.Fatal(err)
	}
	second := f.start(server.Start{Session: first.Session, Input: "is order 42 paid?"})
	if _, err := f.r.Execute(ctx, "t1", second.ID, nil); err != nil {
		t.Fatal(err)
	}
	// A run in another session, and one started but not run, aren't history.
	_ = f.start(server.Start{Input: "elsewhere"})
	_ = f.start(server.Start{Session: first.Session, Input: "not run yet"})

	f.model.add(say("Yes."))
	third := f.start(server.Start{Session: first.Session, Input: "sure?"})
	if _, err := f.r.Execute(ctx, "t1", third.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	want := []string{"user: hello", "assistant: Hi.", "user: is order 42 paid?", "assistant: Order 42 is paid.", "user: sure?"}
	if got := texts(reqs[len(reqs)-1].Messages); !slices.Equal(got, want) {
		t.Fatalf("the third run saw %q, want %q", got, want)
	}
}

// Each run reads today's date, by the runner's clock in UTC, just before its
// input: a run never works a date out (kiff/tafs#476). It's never recorded,
// so the next run's history has the input alone, and only its own date.
func TestARunKnowsTodaysDate(t *testing.T) {
	f := newFixture(t, say("Hi."), say("Again."))
	first := f.start(server.Start{Input: "hello"})
	if _, err := f.r.Execute(ctx, "t1", first.ID, nil); err != nil {
		t.Fatal(err)
	}
	day := runner.Today(f.clock.now(), "")
	msgs := f.model.requests()[0].Messages
	if blocks := msgs[len(msgs)-1].Blocks; len(blocks) < 2 || blocks[len(blocks)-2].Text != day || blocks[len(blocks)-1].Text != "hello" {
		t.Fatalf("the run's message was %+v, want %q before its input", blocks, day)
	}
	second := f.start(server.Start{Session: first.Session, Input: "again"})
	if _, err := f.r.Execute(ctx, "t1", second.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	var dates []string
	for _, m := range reqs[len(reqs)-1].Messages {
		for _, b := range m.Blocks {
			if strings.HasPrefix(b.Text, "Today is ") {
				dates = append(dates, b.Text)
			}
		}
	}
	if len(dates) != 1 {
		t.Fatalf("the second run read %q, want only its own date", dates)
	}
	at := time.Date(2026, 11, 6, 11, 15, 0, 0, time.FixedZone("CET", 3600))
	if got := runner.Today(at, ""); got != "Today is Friday 6 November 2026 (2026-11-06), 10:15 UTC." {
		t.Fatalf("the line reads %q", got)
	}
}

// A schedule's run has nobody's message to say where its person is, so its
// date line says their own time and that what they're told goes by it: a new
// taf's first run wrote "from 24 Dec 03:00 UTC" to somebody in Paris. The zone
// is the run's, so a run that goes on after a wait still has it.
func TestAScheduledRunKnowsItsPersonsClock(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	r := f.start(server.Start{Input: "refund order 42", Trigger: run.BySchedule, Source: "morning", Zone: "Europe/Paris"})
	there := func() string {
		at := f.clock.now()
		paris, _ := time.LoadLocation("Europe/Paris")
		return runner.Today(at, "") + " The person's time zone is Europe/Paris: it's " + at.In(paris).Format("Monday 2 January 2006, 15:04") +
			" there now. Say every date and time to them in it, never in UTC."
	}
	first := there()
	if paused := f.pause(r); paused.Paused == nil || !slices.ContainsFunc(paused.Paused.Preface, func(b model.Block) bool { return b.Text == first }) {
		t.Fatalf("the run read %+v, want %q", paused.Paused, first)
	}
	f.clock.add(3 * time.Minute)
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "allowed"}}}, nil
	}
	f.model.add(say("Refunded order 42."))
	if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("continued: %+v, %v", got, err)
	}
	reqs := f.model.requests()
	msgs := reqs[len(reqs)-1].Messages
	last := msgs[len(msgs)-1].Blocks
	if got := last[len(last)-1].Text; got != runner.SinceNote+"\n\n"+there() {
		t.Fatalf("the run that went on read %q, want %q", got, there())
	}
}

// A taf's hours are its schedules', told at every run, whoever started it: one asked "when do you work?" in its chat says the
// hour that stands now. Moved while a run waits, the run goes on told the new one as what stands now. What it was first sent stays as it was.
func TestARunIsToldItsAgentsHoursAsTheyAreNow(t *testing.T) {
	f := newFixture(t, say("Mondays at nine."))
	hours := "Your own timetable: nine."
	f.r.Timetable = func(_ context.Context, tenant, agent string, now time.Time) string {
		if tenant != "t1" || agent != "rae" || !now.Equal(f.clock.now()) {
			t.Errorf("asked for %s of %s at %s", agent, tenant, now)
		}
		return hours
	}
	asked := f.start(server.Start{Input: "when do you work?"})
	if _, err := f.r.Execute(ctx, "t1", asked.ID, nil); err != nil {
		t.Fatal(err)
	}
	msgs := f.model.requests()[0].Messages
	if blocks := msgs[len(msgs)-1].Blocks; blocks[len(blocks)-2].Text != runner.Today(f.clock.now(), "")+" "+hours {
		t.Fatalf("the run read %+v", blocks)
	}
	f.model.add(use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	r := f.start(server.Start{Input: "refund order 42", Trigger: run.BySchedule, Source: "morning"})
	f.pause(r)
	f.clock.add(3 * time.Minute)
	hours = "Your own timetable: eight."
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "allowed"}}}, nil
	}
	f.model.add(say("Refunded order 42."))
	if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("continued: %+v, %v", got, err)
	}
	reqs := f.model.requests()
	msgs = reqs[len(reqs)-1].Messages
	last := msgs[len(msgs)-1].Blocks
	if got, want := last[len(last)-1].Text, runner.SinceNote+"\n\n"+runner.Today(f.clock.now(), "")+" "+hours; got != want {
		t.Fatalf("the run that went on read %q, want %q", got, want)
	}
}

// Their day can be another than UTC's, and a zone that isn't one adds nothing.
func TestTodaySaysThePersonsOwnDay(t *testing.T) {
	at := time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC)
	utc := "Today is Thursday 24 December 2026 (2026-12-24), 23:30 UTC."
	if got, want := runner.Today(at, "Europe/Paris"), utc+" The person's time zone is Europe/Paris: it's Friday 25 December 2026, 00:30 there now. Say every date and time to them in it, never in UTC."; got != want {
		t.Fatalf("the line reads %q, want %q", got, want)
	}
	for _, zone := range []string{"", "UTC", "Local", "Mars/Olympus"} {
		if got := runner.Today(at, zone); got != utc {
			t.Fatalf("with the zone %q the line reads %q", zone, got)
		}
	}
}

// A run still going in the session isn't history either.
func TestHistoryLeavesOutARunStillGoing(t *testing.T) {
	talk := use("c1", "stripe_refund", `{}`)
	talk.Blocks = append([]model.Block{{Kind: model.Text, Text: "Refunding it now."}}, talk.Blocks...)
	f := newFixture(t, talk)
	first := f.start(server.Start{Input: "refund order 42"})
	f.refund.onCall = func() {
		f.refund.onCall = nil
		// Recording is asynchronous: wait until what the run said is stored.
		for end := time.Now().Add(5 * time.Second); !slices.Contains(f.events(first), session.AgentMessage); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Error("the first run's message was never stored")
				return
			}
		}
		f.model.add(say("Hello."))
		next := f.start(server.Start{Session: first.Session, Input: "hi"})
		if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
			t.Error(err)
		}
	}
	f.model.add(say("Refunded."))
	if _, err := f.r.Execute(ctx, "t1", first.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	if got := texts(reqs[1].Messages); !slices.Equal(got, []string{"user: hi"}) {
		t.Fatalf("saw %q, want no run still going in history", got)
	}
}

// Which runs came before a continued one doesn't depend on its events: the
// keep rules may have dropped them all while it was paused.
func TestHistoryWhenAPausedRunsEventsExpired(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	d := registrytest.Definition("t1", "rae")
	for k := range d.Keep {
		d.Keep[k] = session.Rule{Keep: session.Kept, Retention: time.Hour}
	}
	d.Keep[session.ToolCall], d.Keep[session.ToolResult] = session.Rule{Keep: session.Never}, session.Rule{Keep: session.Never}
	_ = f.agents.Put(ctx, d)
	r := f.start(server.Start{Input: "original request"})
	f.pause(r)
	f.clock.add(2 * time.Hour)
	if n := len(f.events(r)); n != 0 {
		t.Fatalf("the paused run still has %d events; the test needs them expired", n)
	}
	f.model.add(say("Later answer."))
	later := f.start(server.Start{Session: r.Session, Input: "later request"})
	if _, err := f.r.Execute(ctx, "t1", later.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded"}}}, nil
	}
	f.model.add(say("Refunded."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	if got := ownTexts(reqs[len(reqs)-1].Messages); !slices.Equal(got, []string{"user: original request", "user: " + runner.LaterNote + "\n\nThem: later request\n\nYou: Later answer."}) {
		t.Fatalf("the continued run saw %q, want its own input, then what was said since", got)
	}
}

func TestHistoryIsBoundedByTheDefinition(t *testing.T) {
	f := newFixture(t, say("one"), say("two"), say("three"))
	d := registrytest.Definition("t1", "rae")
	d.History = 1
	_ = f.agents.Put(ctx, d)
	r := f.start(server.Start{Input: "a"})
	for i, in := range []string{"a", "b", "c"} {
		if i > 0 {
			r = f.start(server.Start{Session: r.Session, Input: in})
		}
		if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	reqs := f.model.requests()
	// The run it doesn't get is said to be missing, and the owner's first
	// message stays, so the agent never carries on as if it had it.
	want := []string{"user: " + runner.DroppedNote, "user: " + runner.OpeningNote + "a", "user: b", "assistant: two", "user: c"}
	if got := texts(reqs[2].Messages); !slices.Equal(got, want) {
		t.Fatalf("saw %q, want only the last finished run, after what stands for the one before: %q", got, want)
	}
}

// texts is what the messages carried, by role, without each run's date
// line (TestARunKnowsTodaysDate has it).
func texts(msgs []model.Message) []string {
	var out []string
	for _, m := range msgs {
		for _, b := range m.Blocks {
			// The runner's own lines, the date and what changed since a pause, aren't the conversation.
			if b.Kind == model.Text && !strings.HasPrefix(b.Text, "Today is ") && !strings.HasPrefix(b.Text, runner.SinceNote) {
				out = append(out, string(m.Role)+": "+b.Text)
			}
		}
	}
	return out
}

// pause runs r into a hold on stripe_refund, and returns it as stored.
func (f *fixture) pause(r run.Run) run.Run {
	f.t.Helper()
	f.refund.result = tool.Result{Text: "KIFF holds this call for the owner", State: tool.StateHeld}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.refund.result = tool.Result{Text: "refunded"}
	return got
}

// answer records KIFF's answer on every requirement, as its alert will.
func (f *fixture) answer(r run.Run) {
	f.t.Helper()
	r = f.get(r.ID)
	if _, err := run.Change(ctx, f.runs, r, f.clock.now(), func(n *run.Run) error {
		for i := range n.Requirements {
			n.Requirements[i].Answered = f.clock.now()
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

func TestAHoldPausesTheRun(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for the owner to approve the refund."))
	r := f.start(server.Start{Input: "refund order 42"})
	got := f.pause(r)
	if got.Status != run.Paused || got.Stop != string(agent.Paused) || got.Output != "Waiting for the owner to approve the refund." ||
		got.Claim != "" || got.Turns != 2 || !got.Expires.IsZero() {
		t.Fatalf("paused %+v", got)
	}
	if len(got.Requirements) != 1 || got.Requirements[0].CallID != "c1" || got.Requirements[0].Tool != "stripe_refund" ||
		string(got.Requirements[0].Input) != `{"order":42}` || !got.Requirements[0].Expires.IsZero() {
		t.Fatalf("requirements %+v", got.Requirements)
	}
	if got.Paused == nil || len(got.Paused.Reply.Blocks) != 1 {
		t.Fatalf("paused turn %+v", got.Paused)
	}
	s, _, _ := f.store.Read(ctx, "t1", r.Session)
	if st := f.state(r); !st.Held || !slices.Contains(s.Held, r.ID) {
		t.Fatalf("recording %+v in session %+v, want it held", st, s)
	}
	// Nothing collects held calls yet: it waits.
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); !errors.Is(err, runner.ErrNoCollect) {
		t.Fatalf("continuing with no Collect: %v", err)
	}
	if f.get(r.ID).Status != run.Paused {
		t.Fatal("a refused continue moved the run")
	}
}

// A paused run continues in a fresh process, from what the run stored alone.
func TestAPausedRunContinues(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	r := f.start(server.Start{Input: "refund order 42"})
	paused := f.pause(r)

	fresh := f.newRunner()
	var asked []run.Requirement
	fresh.Collect = func(_ context.Context, a agent.Agent, held []run.Requirement) ([]agent.ToolResultBody, error) {
		asked = held
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded, approved by the owner"}}}, nil
	}
	if _, err := fresh.Execute(ctx, "t1", r.ID, nil); !errors.Is(err, run.ErrNotReady) {
		t.Fatalf("continuing before KIFF answered: %v", err)
	}
	if asked != nil {
		t.Fatal("KIFF was asked before the hold was resolved")
	}
	f.answer(r)
	f.model.add(say("Refunded order 42."))
	got, err := fresh.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].CallID != "c1" {
		t.Fatalf("collected %+v", asked)
	}
	if got.Status != run.Completed || got.Output != "Refunded order 42." || got.Turns != paused.Turns+1 ||
		got.Requirements != nil || got.Paused != nil || got.ID != r.ID {
		t.Fatalf("continued to %+v", got)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	// The held call's result says it was held and approved before the
	// tool's answer: the model saw the Card it was outside (#69).
	if len(last) != 3 || last[2].Blocks[0].Result != "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\nrefunded, approved by the owner" {
		t.Fatalf("the model continued from %+v", last)
	}
	s, _, _ := f.store.Read(ctx, "t1", r.Session)
	if st := f.state(r); !st.Ended || len(s.Held) != 0 {
		t.Fatalf("recording %+v, session %+v: want ended and no longer held", st, s)
	}
}

// A paused run whose agent's key KIFF refuses as it continues (a taf removed
// or its key revoked while a call was held) ends at once, as the sweep would
// after a day: ERROR, run.CouldNotContinue, its recording ended, due no more.
// Put back to PAUSED, the sweep continued it about 30 times, each refused.
// Any other failure to connect leaves it PAUSED for the sweep, as before.
func TestAPausedRunWhoseKeyIsGoneEnds(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	f.answer(r)
	continuing := func() *runner.Runner {
		rn := f.newRunner()
		rn.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
			return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded, approved by the owner"}}}, nil
		}
		return rn
	}

	// Another failure to connect: still PAUSED, the sweep's to try again.
	f.connectErr = errors.New("kiff: initialize: HTTP 503: try again")
	got, err := continuing().Execute(ctx, "t1", r.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("it didn't reach the gateway: %v", err)
	}
	if err == nil || got.Status != run.Paused || got.Error != "" {
		t.Fatalf("a passing failure: %+v, %v", got, err)
	}
	if f.state(r).Ended {
		t.Fatal("a passing failure ended the recording")
	}

	// The key refused: ended, as the sweep ends a run it gives up on.
	f.connectErr = fmt.Errorf("kiff: initialize: HTTP 401: %w", tool.ErrKeyRefused)
	got, err = continuing().Execute(ctx, "t1", r.ID, nil)
	if err == nil || !errors.Is(err, tool.ErrKeyRefused) {
		t.Fatalf("the cause is lost: %v", err)
	}
	if got.Status != run.Error || got.Error != run.CouldNotContinue || got.Expires.IsZero() {
		t.Fatalf("ended as %+v", got)
	}
	if stored := f.get(r.ID); stored.Status != run.Error || !stored.Due().IsZero() {
		t.Fatalf("stored %+v, due %v: want ERROR and due no more", stored, stored.Due())
	}
	if !f.state(r).Ended {
		t.Fatal("the recording is still open")
	}
}

// seesTheRun is a read that notes the run's checks and what the run has done, as its context gives them.
type seesTheRun struct {
	checks *run.Checks
	done   []run.Done
}

func (s *seesTheRun) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "stripe_get", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (s *seesTheRun) Access() tool.Access { return tool.Read }
func (s *seesTheRun) Gateway() bool       { return true }
func (s *seesTheRun) Call(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	s.checks, s.done = run.ChecksFrom(ctx), run.DoneFrom(ctx)
	return tool.Result{Text: `{"status":"paid"}`}, nil
}

// A continued run's collect and its tools share one set of checks: a step its
// owner answered "done" as it's collected waits on the same Checks the run's
// later read finds (your_step's check), and the read sees what the run has done,
// the collected call among it. Another execution gets its own.
func TestACollectedStepAndTheRunsReadShareTheirChecks(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	reader := &seesTheRun{}
	f.extra = append(f.extra, reader)
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	f.answer(r)
	var collected *run.Checks
	f.r.Collect = func(ctx context.Context, _ agent.Agent, _ []run.Requirement) ([]agent.ToolResultBody, error) {
		collected = run.ChecksFrom(ctx)
		collected.Await(run.CheckWait{Handoff: "ho_1", About: "order 42", Post: func(context.Context, string) error { return nil }})
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", Invocation: "tc-1"}}}, nil
	}
	f.model.add(use("r1", "stripe_get", `{"order":42}`), say("Refunded order 42."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if collected == nil || reader.checks != collected {
		t.Fatalf("the read's checks %p, the collect's %p: want the same, set", reader.checks, collected)
	}
	if w, ok := reader.checks.Take("order 42"); !ok || w.Handoff != "ho_1" {
		t.Fatalf("the step collected done isn't waiting for the read: %+v %v", w, ok)
	}
	if len(reader.done) != 1 || reader.done[0].CallID != "c1" {
		t.Fatalf("the read saw done %+v, want the collected refund", reader.done)
	}
}

// A continued run sends the preface its run first sent, its date as of then,
// and what changed since after the held calls' results: everything it sent
// before them is byte for byte what the run's last request before the pause
// sent, so the cache holds. Before, it rebuilt the preface, and a new minute
// or a state note that appeared changed the conversation's first message:
// nothing after it read from the cache (the Eval after kiff/agents#359,
// turn 8: 0% of 26.8k tokens).
func TestAContinuedRunSendsItsFirstPrefaceAndThenWhatChanged(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	r := f.start(server.Start{Input: "refund order 42"})
	first := runner.Today(f.clock.now(), "")
	if paused := f.pause(r); paused.Paused == nil || !slices.ContainsFunc(paused.Paused.Preface, func(b model.Block) bool { return b.Text == first }) {
		t.Fatalf("the paused turn kept %+v", paused.Paused)
	}
	f.clock.add(3 * time.Minute)
	now := runner.Today(f.clock.now(), "")
	if now == first {
		t.Fatal("the clock didn't move to another minute")
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "allowed"}}}, nil
	}
	f.model.add(say("Refunded order 42."))
	if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("continued: %+v, %v", got, err)
	}
	reqs := f.model.requests()
	last, cont := reqs[len(reqs)-2].Messages, reqs[len(reqs)-1].Messages
	n := len(last) - 1 // up to the results: the continuation's news
	was, _ := json.Marshal(last[:n])
	sent, _ := json.Marshal(cont[:n])
	if len(cont) != len(last) || !bytes.Equal(was, sent) {
		t.Fatalf("the continuation changed what was sent:\nwas  %s\nsent %s", was, sent)
	}
	results := cont[n].Blocks
	if tail := results[len(results)-1].Text; tail != runner.SinceNote+"\n\n"+now {
		t.Fatalf("after the results: %q, want the date now under %q", tail, runner.SinceNote)
	}
}

// A look-up made in one message of a chat counts in the next one's run,
// continued after a hold: that run reads the earlier read's line in its
// history before its own record, whose note says such a read is the look-up
// made, and is for the model, never the owner (Eval 42146041790: told to say
// what was done "from this record, with its amounts and ids, not from earlier
// messages", a taf said the look-up made in the message before "isn't in this
// run's record", which the owner reads as unchecked).
func TestALookUpInAnEarlierMessageCountsAfterAHold(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_read", `{"charge":"ch_1"}`), say("€7 of it can be refunded."))
	f.extra = []tool.Tool{&lookUp{name: "stripe_read"}}
	first := f.start(server.Start{Input: "Check ch_1: can €7 of it be refunded? Don't refund it yet."})
	if got, err := f.r.Execute(ctx, "t1", first.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("the check: %+v, %v", got, err)
	}
	f.model.add(use("c2", "stripe_refund", `{"charge":"ch_1","amount":700}`), say("Your approval is needed for the €7 refund."))
	second := f.start(server.Start{Session: first.Session, Input: "Refund it."})
	if paused := f.pause(second); paused.Status != run.Paused {
		t.Fatalf("the refund: %+v", paused)
	}
	f.answer(second)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c2", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "allowed"}}}, nil
	}
	f.model.add(say("You approved the €7 refund on that charge, and it went through once."))
	if got, err := f.r.Execute(ctx, "t1", second.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("continued: %+v, %v", got, err)
	}
	reqs := f.model.requests()
	read := texts(reqs[len(reqs)-1].Messages)
	earlier := slices.Index(read, `assistant: [called] stripe_read {"charge":"ch_1"} → done`)
	note := slices.IndexFunc(read, func(s string) bool { return strings.HasPrefix(s, "user: "+agent.RecordNote) })
	if earlier < 0 || note < earlier {
		t.Fatalf("the continued run read %q: want the earlier look-up's line, then its record's note", read)
	}
	for _, said := range []string{"the owner, who never sees runs or records", "never what a run or a record holds", "a read of the same item earlier in this conversation",
		"Neither gets a word in your answer: it was made before the owner answered."} {
		if !strings.Contains(agent.RecordNote, said) {
			t.Errorf("the note doesn't say %q", said)
		}
	}
	// Nor does it invite a sentence about the check (Eval 42176052141: "I had checked the
	// charge earlier in this conversation: …").
	for _, said := range []string{"ids", "not from earlier messages", "This run's record", "say it was checked earlier"} {
		if strings.Contains(agent.RecordNote, said) {
			t.Errorf("the note still says %q", said)
		}
	}
}

// What a run did is kept across its pause (#249): the act made before the
// hold is stored when it pauses, and the held call is added once the owner
// approved it and the run went on.
func TestARunKeepsWhatItDidAcrossAPause(t *testing.T) {
	f := newFixture(t, use("c0", "stripe_cancel", `{"order":41}`), use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	f.extra = []tool.Tool{&gatewayTool{name: "stripe_cancel", result: tool.Result{Text: "cancelled"}}}
	r := f.start(server.Start{Input: "cancel 41, refund 42"})
	cancelled := run.Done{CallID: "c0", Tool: "stripe_cancel", Input: json.RawMessage(`{"order":41}`)}
	if paused := f.pause(r); paused.Status != run.Paused || !reflect.DeepEqual(paused.Done, []run.Done{cancelled}) {
		t.Fatalf("paused with done %+v", paused.Done)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "allowed"}}}, nil
	}
	f.model.add(say("Cancelled 41 and refunded 42."))
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []run.Done{cancelled, {CallID: "c1", Tool: "stripe_refund", Input: json.RawMessage(`{"order":42}`)}}
	if got.Status != run.Completed || !reflect.DeepEqual(got.Done, want) {
		t.Fatalf("ended %s with done %+v, want %+v", got.Status, got.Done, want)
	}
}

// classedTool is a gateway tool with KIFF's class (tool.Classed). Its calls
// answer results in order, the last one after that.
type classedTool struct {
	name    string
	class   string
	results []tool.Result
	calls   int
}

func (c *classedTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: c.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (c *classedTool) Access() tool.Access { return tool.Write }
func (c *classedTool) Gateway() bool       { return true }
func (c *classedTool) KIFFClass() string   { return c.class }
func (c *classedTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	r := c.results[min(c.calls, len(c.results)-1)]
	c.calls++
	return r, nil
}

// A run keeps, as its own, the calls it kept until it ended and didn't send
// (Withheld), each with its id and input, for the owner to see what didn't
// go: one refused when it ended is kept at the pause on the next one's hold,
// and the one the owner then declined is added when the run ends.
func TestARunKeepsTheKeptCallsThatWerentSent(t *testing.T) {
	refused := tool.Result{Text: "Refused by the Card.", IsError: true, State: tool.StateRefused}
	f := newFixture(t, use("c0", "stripe_pay", `{"order":42}`), use("p1", "slack_post", `{"text":"one"}`), use("p2", "slack_post", `{"text":"two"}`),
		say("The payment was refused."), say("The payment was refused, and nobody was told."))
	f.extra = []tool.Tool{
		&classedTool{name: "stripe_pay", class: "money", results: []tool.Result{refused}},
		// The first kept post's hold is refused (a Card set to stop), the second's is placed.
		&classedTool{name: "slack_post", class: "irreversible", results: []tool.Result{refused, {Text: "KIFF holds this call for the owner", State: tool.StateHeld}}},
	}
	f.r.KeepSends = true
	r := f.start(server.Start{Input: "pay order 42 and tell the channel"})
	one := run.Done{CallID: "p1" + agent.KeptSuffix, Tool: "slack_post", Input: json.RawMessage(`{"text":"one"}`)}
	paused, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if paused.Status != run.Paused || !reflect.DeepEqual(f.get(r.ID).Withheld, []run.Done{one}) {
		t.Fatalf("paused %s with withheld %+v, want %+v", paused.Status, f.get(r.ID).Withheld, []run.Done{one})
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "p2" + agent.KeptSuffix, Tool: "slack_post", Result: tool.Result{Text: "The owner declined.", IsError: true, State: tool.StateRefused}}}, nil
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []run.Done{one, {CallID: "p2" + agent.KeptSuffix, Tool: "slack_post", Input: json.RawMessage(`{"text":"two"}`)}}
	if got.Status != run.Completed || !reflect.DeepEqual(f.get(r.ID).Withheld, want) {
		t.Fatalf("ended %s with withheld %+v, want %+v", got.Status, f.get(r.ID).Withheld, want)
	}
}

// A run keeps how many of its calls that act may have reached the vendor
// (Sent), across its pause and when it fails: a write KIFF sent whose answer
// was lost counts, though it isn't one that went through (Done). A run that
// only read, then failed, keeps zero: what it was handed can go to another.
// It keeps its count by tool too (Tally), across the pause.
func TestARunKeepsHowManyActsMayHaveBeenSent(t *testing.T) {
	lost := tool.Result{Text: "Sent to the tool, but its response was lost.", IsError: true, State: "unknown"}
	// The lost write, then no more replies: the next turn fails.
	f := newFixture(t, use("c0", "stripe_cancel", `{"order":41}`))
	f.extra = []tool.Tool{&gatewayTool{name: "stripe_cancel", result: lost}}
	r := f.start(server.Start{Input: "cancel 41"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error || got.Turns != 1 || got.Sent != 1 || len(got.Done) != 0 {
		t.Fatalf("a run that failed after a lost write: %s, %d turns, sent %d, done %+v (%v)", got.Status, got.Turns, got.Sent, got.Done, err)
	}
	// A write that went through before a hold, then the held one approved: both count.
	f = newFixture(t, use("c0", "stripe_cancel", `{"order":41}`), use("c1", "stripe_refund", `{"order":42}`), say("Waiting for approval."))
	f.extra = []tool.Tool{&gatewayTool{name: "stripe_cancel", result: tool.Result{Text: "cancelled"}}}
	r = f.start(server.Start{Input: "cancel 41, refund 42"})
	if paused := f.pause(r); paused.Status != run.Paused || paused.Sent != 1 {
		t.Fatalf("paused with sent %d", paused.Sent)
	} else if want := map[string]run.Tally{"stripe_cancel": {Sent: 1}}; !reflect.DeepEqual(paused.Tally, want) {
		// The held refund isn't counted until it ends.
		t.Fatalf("paused with the count %+v, want %+v", paused.Tally, want)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: lost}}, nil
	}
	// No more replies: it fails after the approved refund was sent, its answer lost.
	got, err = f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error || got.Sent != 2 || len(got.Done) != 1 {
		t.Fatalf("after the approved refund: %s, sent %d, done %+v (%v)", got.Status, got.Sent, got.Done, err)
	}
	// The run keeps its count from the record, over the pause, for the caller to show (run.Run.Tally).
	if want := map[string]run.Tally{"stripe_cancel": {Sent: 1}, "stripe_refund": {Unknown: 1}}; !reflect.DeepEqual(got.Tally, want) {
		t.Fatalf("the run's count %+v, want %+v", got.Tally, want)
	}
	// Reads only, then a failed turn: nothing sent.
	f = newFixture(t, use("r1", "lookup", `{"q":"41"}`))
	r = f.start(server.Start{Input: "look up 41"})
	got, err = f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error || got.Turns != 1 || got.Sent != 0 {
		t.Fatalf("a run that only read: %s, %d turns, sent %d (%v)", got.Status, got.Turns, got.Sent, err)
	}
}

// While a run is paused, a new message in its session starts a new run, and
// its history reads what was said in the paused run, never its held call.
func TestANewMessageWhilePaused(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."), say("Hello."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	next := f.start(server.Start{Session: r.Session, Input: "hi"})
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	if got := texts(reqs[len(reqs)-1].Messages); !slices.Equal(got, []string{"user: refund order 42", "assistant: Waiting.", "user: hi"}) {
		t.Fatalf("saw %q, want the paused run's words and none of its held call", got)
	}

	// Continued, the paused run's own conversation is what came before it; what was said since comes after its results.
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded"}}}, nil
	}
	f.model.add(say("Refunded."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if got := ownTexts(reqs[len(reqs)-1].Messages); !slices.Equal(got, []string{"user: refund order 42", "user: " + runner.LaterNote + "\n\nThem: hi\n\nYou: Hello."}) {
		t.Fatalf("the continued run saw %q, want its own input, then what was said since", got)
	}
}

// If KIFF can't be asked, the run goes back to waiting, as it was.
func TestAFailedCollectPausesAgain(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	r := f.start(server.Start{Input: "refund"})
	paused := f.pause(r)
	recorded := len(f.events(r))
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return nil, errors.New("KIFF is down")
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "KIFF is down") {
		t.Fatalf("got %v, want KIFF's failure", err)
	}
	if got.Status != run.Paused || len(got.Requirements) != 1 || got.Paused == nil || got.Claim != "" || got.Turns != paused.Turns {
		t.Fatalf("after a failed collect: %+v", got)
	}
	if st := f.state(r); !st.Held {
		t.Fatalf("recording %+v, want it held still", st)
	}
	if n := len(f.events(r)); n != recorded {
		t.Fatal("a failed collect recorded something")
	}
}

// A hold that expires with no alert: the sweep continues the run, which
// collects the refusal and carries on. A run that can't continue is marked
// ERROR a day later, and its recording ends.
func TestTheSweepContinuesARunWhoseHoldExpired(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	r := f.start(server.Start{Input: "refund"})
	f.refund.result = tool.Result{Text: "held", State: tool.StateHeld,
		Hold: &tool.Hold{Operation: "op_1", Exception: "exc_1", Expires: f.clock.now().Add(time.Hour)}}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "expired: refused", IsError: true}}}, nil
	}
	f.model.add(say("The refund expired unanswered."))
	sw := run.Sweeper{Runs: f.runs, Ended: f.r.Ended, Continue: func(ctx context.Context, tenant, id string) error {
		_, err := f.r.Execute(ctx, tenant, id, nil)
		return err
	}}
	if n, err := sw.Sweep(ctx, f.clock.now().Add(time.Hour), 10); err != nil || n != 0 {
		t.Fatalf("swept %d at expiry, err = %v: want the grace first", n, err)
	}
	f.clock.add(time.Hour + run.ResolvedGrace + time.Second)
	if n, err := sw.Sweep(ctx, f.clock.now(), 10); err != nil || n != 1 {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := f.get(r.ID); got.Status != run.Completed || got.Output != "The refund expired unanswered." {
		t.Fatalf("after the sweep: %+v", got)
	}

	gone := f.start(server.Start{Input: "refund again"})
	f.model.add(use("c2", "stripe_refund", `{}`), say("Waiting."))
	f.refund.result.Hold.Expires = f.clock.now().Add(time.Hour)
	if _, err := f.r.Execute(ctx, "t1", gone.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return nil, errors.New("KIFF is down")
	}
	f.clock.add(time.Hour + run.ResolvedGrace + time.Second)
	if n, err := sw.Sweep(ctx, f.clock.now(), 10); n != 0 || err == nil {
		t.Fatalf("swept %d, err = %v: want KIFF's failure", n, err)
	}
	f.clock.add(run.PausedGiveUp)
	if n, err := sw.Sweep(ctx, f.clock.now(), 10); err != nil || n != 1 {
		t.Fatalf("swept %d, err = %v", n, err)
	}
	if got := f.get(gone.ID); got.Status != run.Error || !f.state(gone).Ended {
		t.Fatalf("given up: %s, recording %+v", got.Status, f.state(gone))
	}
}

// The sweep's backoff belongs to one pause: a continue that pauses again on
// KIFF's failure keeps it, and a new held call starts it again.
func TestANewPauseResetsTheSweepsBackoff(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	r := f.start(server.Start{Input: "refund"})
	f.pause(r)
	f.answer(r)
	if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
		n.Retries, n.Retry = 3, f.clock.now().Add(8*time.Minute)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return nil, errors.New("KIFF is down")
	}
	if got, _ := f.r.Execute(ctx, "t1", r.ID, nil); got.Status != run.Paused || got.Retries != 3 {
		t.Fatalf("paused again on KIFF's failure: %s, retries %d, want 3 kept", got.Status, got.Retries)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded"}}}, nil
	}
	f.model.add(use("c2", "stripe_refund", `{}`), say("Waiting again."))
	f.refund.result = tool.Result{Text: "held", State: tool.StateHeld}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Paused || got.Requirements[0].CallID != "c2" || got.Retries != 0 || !got.Retry.IsZero() {
		t.Fatalf("a new pause: %s on %+v, retries %d, retry %v", got.Status, got.Requirements, got.Retries, got.Retry)
	}
}

// A run asked to stop stops at its next checkpoint, after the tool batch.
func TestCancelStopsAtTheNextCheckpoint(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("never said"))
	r := f.start(server.Start{Input: "refund"})
	f.refund.onCall = func() {
		if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
			t.Error(err)
		}
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Cancelled || got.Stop != string(agent.Cancelled) || got.Turns != 1 {
		t.Fatalf("cancelled to %+v", got)
	}
	if n := len(f.model.requests()); n != 1 {
		t.Fatalf("the model was called %d times after the cancel, want no more", n-1)
	}
	if !f.state(r).Ended {
		t.Fatal("a cancelled run's recording wasn't ended")
	}
}

func TestAFailedModelIsAnError(t *testing.T) {
	f := newFixture(t) // no replies: the first turn fails
	r := f.start(server.Start{Input: "go"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "no more replies") {
		t.Fatalf("got %v, want the model's failure for the caller to log", err)
	}
	// Its first turn never came back, so it says it did nothing: a run that never
	// started reads apart from one that stopped partway.
	if got.Status != run.Error || got.Error != runner.FailedFirstTurn || !runner.Own(got.Error) || got.Expires.IsZero() {
		t.Fatalf("failed to %+v", got)
	}
	if !f.state(r).Ended || !slices.Contains(f.events(r), session.Error) {
		t.Fatalf("recording %+v with %v, want ended with the error", f.state(r), f.events(r))
	}
}

// Each run is counted on its day's usage row as it ends: its turns, tokens
// by kind and cost, the run itself and its credits (KIFF's formula), by where
// its turns ran, its agent and its source. The run keeps its tokens beside
// its cost.
func TestARunIsCountedOnItsDaysUsageRow(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"charge":"ch_1"}`), say("done"))
	days := memory.NewDays()
	f.r.Days = days
	r := f.start(server.Start{Input: "refund ch_1", Source: "chrome"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("ran to %+v, %v", got, err)
	}
	if got.Tokens != (run.Tokens{Input: 2000, Output: 200}) || got.Turns != 2 {
		t.Fatalf("the run's tokens %+v, turns %d", got.Tokens, got.Turns)
	}
	rows, err := days.DayRows(ctx, f.clock.now().UTC().Format(time.DateOnly))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v, %v", rows, err)
	}
	row := rows[0]
	if row.Provider != "anthropic" || row.Agent != got.Agent || row.Source != "chrome" {
		t.Fatalf("the row's key %+v", row.DayKey)
	}
	want := usage.Day{Runs: 1, Turns: 2, InputTokens: 2000, OutputTokens: 200, CostMicroUSD: got.Cost, CreditsList: usage.Credits(got.Cost), CreditsCharged: usage.Credits(got.Cost)}
	if row.Day != want {
		t.Fatalf("the row %+v, want %+v", row.Day, want)
	}
}

// A run that ends ERROR is counted on its day's row, its turns and cost and
// the run itself, at its list credits, but not charged: KIFF makes every
// failed run free.
func TestAFailedRunIsCountedButNotCharged(t *testing.T) {
	f := newFixture(t, use("r1", "lookup", `{"q":"41"}`))
	days := memory.NewDays()
	f.r.Days = days
	r := f.start(server.Start{Input: "look up 41"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error || got.Turns != 1 || got.Cost <= 0 {
		t.Fatalf("ran to %s, %d turns, cost %d (%v)", got.Status, got.Turns, got.Cost, err)
	}
	rows, err := days.DayRows(ctx, f.clock.now().UTC().Format(time.DateOnly))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v, %v", rows, err)
	}
	if d := rows[0].Day; d.Runs != 1 || d.Turns != 1 || d.CostMicroUSD != got.Cost || d.CreditsList != usage.Credits(got.Cost) || d.CreditsList == 0 || d.CreditsCharged != 0 {
		t.Fatalf("the row %+v, want the run, its turn and cost, list credits %d and none charged", d, usage.Credits(got.Cost))
	}
}

// A run the AI provider refused for our own balance says so in the person's
// words, with its code, and is the runner's own failure, as any run's.
func TestARunRefusedForOurBalanceSaysSo(t *testing.T) {
	f := newFixture(t)
	f.model.fail = fmt.Errorf("%w: 400 invalid_request_error: Your credit balance is too low", model.ErrProviderBalance)
	r := f.start(server.Start{Input: "go"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if !errors.Is(err, model.ErrProviderBalance) {
		t.Fatalf("got %v, want the refusal for the caller to log", err)
	}
	if got.Status != run.Error || got.Error != runner.FailedAIUnavailable || run.ErrorCode(got.Error) != "ai_unavailable" || !runner.Own(got.Error) {
		t.Fatalf("failed to %+v", got)
	}
	if strings.Contains(got.Error, "credit balance") {
		t.Fatal("the provider's own words reached the person")
	}
}

// A run Bedrock refused says which of our own limits stopped it, each with its
// code: the account's share of the day (ai_limit_account), the whole day's cap
// (ai_limit_service), or no cap at all, which reads as a refusal for our
// balance does (ai_unavailable). A spent share is a capped error too, and still
// reads as the account's limit, never as everyone's. Never the model's words.
func TestARunRefusedForBedrocksDaySaysWhichLimit(t *testing.T) {
	for _, c := range []struct {
		refusal error
		want    string
		code    string
	}{
		{model.ErrBackupShareSpent, runner.FailedAILimitAccount, "ai_limit_account"},
		{model.ErrBackupCapped, runner.FailedAILimitService, "ai_limit_service"},
		{model.ErrBackupOff, runner.FailedAIUnavailable, "ai_unavailable"},
		{model.ErrProviderLimit, runner.FailedAIUnavailable, "ai_unavailable"},
	} {
		f := newFixture(t)
		f.model.fail = c.refusal
		r := f.start(server.Start{Input: "go"})
		got, err := f.r.Execute(ctx, "t1", r.ID, nil)
		if !errors.Is(err, c.refusal) {
			t.Fatalf("got %v, want the refusal for the caller to log", err)
		}
		if got.Status != run.Error || got.Error != c.want || run.ErrorCode(got.Error) != c.code || !runner.Own(got.Error) {
			t.Fatalf("%v: failed to %+v, want %q (%s)", c.refusal, got, c.want, c.code)
		}
		if strings.Contains(got.Error, "Bedrock") || strings.Contains(got.Error, c.refusal.Error()) {
			t.Fatalf("%v: the model's own words reached the person: %q", c.refusal, got.Error)
		}
		if c.code != "ai_unavailable" && strings.Contains(got.Error, "provider") {
			t.Fatalf("%v: a limit of ours blames the provider: %q", c.refusal, got.Error)
		}
	}
}

// A run whose tools the AI provider refused says so, without the provider's
// words, and is the runner's own failure: its first turn never ran.
func TestARunWhoseToolsAreRefusedSaysSo(t *testing.T) {
	f := newFixture(t)
	f.model.fail = fmt.Errorf("%w: 400 invalid_request_error: tools.3.custom.input_schema.properties: Property keys should match pattern", model.ErrToolsRefused)
	r := f.start(server.Start{Input: "go"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if !errors.Is(err, model.ErrToolsRefused) {
		t.Fatalf("got %v, want the refusal for the caller to log", err)
	}
	if got.Status != run.Error || got.Error != runner.FailedTools || !runner.Own(got.Error) || run.ErrorCode(got.Error) != "" {
		t.Fatalf("failed to %+v", got)
	}
	if strings.Contains(got.Error, "tools.3") || strings.Contains(got.Error, "pattern") {
		t.Fatal("the provider's own words reached the person")
	}
}

// A run whose context grew past the model's window ends ERROR with
// FailedRun's words, as tafs cloud reads them, and stop context_overflow, so a
// schedule can count it as failing though it had turns. Any other failure
// after a turn keeps no stop (the negative half).
func TestARunWhoseContextOverflowsSaysSo(t *testing.T) {
	for _, c := range []struct {
		name string
		fail error
		stop string
	}{
		{"overflow", fmt.Errorf("%w: 400 invalid_request_error: prompt is too long", model.ErrContextOverflow), run.StopContextOverflow},
		{"another failure", errors.New("500 api_error"), ""},
	} {
		f := newFixture(t, use("c1", "stripe_refund", `{"charge":"ch_1"}`)) // then the next turn fails
		f.model.fail = c.fail
		r := f.start(server.Start{Input: "refund ch_1"})
		got, err := f.r.Execute(ctx, "t1", r.ID, nil)
		if err == nil {
			t.Fatalf("%s: want the model's failure", c.name)
		}
		if got.Status != run.Error || got.Error != runner.FailedRun || got.Stop != c.stop || got.Turns == 0 {
			t.Fatalf("%s: failed to %+v, want stop %q after a turn", c.name, got, c.stop)
		}
		if stored := f.get(r.ID); stored.Stop != c.stop {
			t.Fatalf("%s: stored stop %q", c.name, stored.Stop)
		}
	}
}

// A run that fails after a call went through keeps it on the run (#249), so
// whoever shows the failure can say what was done.
func TestAFailedRunKeepsWhatItDid(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"charge":"ch_1"}`)) // then no replies: the next turn fails
	r := f.start(server.Start{Input: "refund ch_1"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil {
		t.Fatal("want the model's failure")
	}
	want := []run.Done{{CallID: "c1", Tool: "stripe_refund", Input: json.RawMessage(`{"charge":"ch_1"}`)}}
	// It stopped partway: its words never say nothing was done.
	if got.Status != run.Error || got.Error != runner.FailedRun || !reflect.DeepEqual(got.Done, want) {
		t.Fatalf("failed to %+v, want done %+v", got, want)
	}
	if stored := f.get(r.ID); !reflect.DeepEqual(stored.Done, want) {
		t.Fatalf("stored done %+v", stored.Done)
	}
}

func TestAnAgentThatCantBeBuiltIsAnError(t *testing.T) {
	f := newFixture(t, say("never"))
	d := registrytest.Definition("t1", "rae")
	d.Gateway = "https://elsewhere.test/mcp"
	_ = f.agents.Put(ctx, d)
	r := f.start(server.Start{Input: "go"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if !errors.Is(err, registry.ErrGateway) || got.Status != run.Error || got.Claim != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if n := len(f.events(r)); n != 0 || len(f.model.requests()) != 0 {
		t.Fatal("a run that couldn't be built ran")
	}
}

// Once the sweep has ended a run, its invocation writes nothing more.
func TestALostLeaseWritesNothing(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("never said"))
	r := f.start(server.Start{Input: "go"})
	f.refund.onCall = func() {
		f.clock.add(runner.MaxRun + run.LeaseGrace + time.Second)
		sw := run.Sweeper{Runs: f.runs, Ended: f.r.Ended}
		if n, err := sw.Sweep(ctx, f.clock.now(), 10); n != 1 || err != nil {
			t.Errorf("swept %d, %v", n, err)
		}
	}
	began := time.Now()
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if !errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("got %v, want ErrLeaseLost", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("took %v: a lost lease is final, not tried again until StopTimeout", took)
	}
	if got.Status != run.Error || !strings.Contains(got.Error, "lease ran out") {
		t.Fatalf("the run is %+v, want it as the sweep left it", got)
	}
	if n := len(f.model.requests()); n != 1 {
		t.Fatalf("the model was called %d times, want no turn after the lease ran out", n)
	}
}

func TestEndedAcceptsWhatever(t *testing.T) {
	f := newFixture(t)
	never := f.start(server.Start{Input: "go"})
	if err := f.r.Ended(ctx, never); err != nil {
		t.Fatalf("ending a run that never began: %v", err)
	}
	open := f.start(server.Start{Input: "go"})
	if err := f.store.Begin(ctx, "t1", open.Session, open.ID, open.Created); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Ended(ctx, open); err != nil || !f.state(open).Ended {
		t.Fatalf("ending an open recording: %v, %+v", err, f.state(open))
	}
	if err := f.r.Ended(ctx, open); err != nil {
		t.Fatalf("ending it again: %v", err)
	}
}

// brokenAgents is a registry whose reads fail.
type brokenAgents struct{ registry.Agents }

func (brokenAgents) Get(context.Context, string, string) (registry.Definition, error) {
	return registry.Definition{}, errors.New("throttled")
}

func TestExpiresFollowsTheAgentsKeepRules(t *testing.T) {
	f := newFixture(t)
	r := f.start(server.Start{Input: "go"})
	now := f.clock.now()
	d, err := f.agents.Get(ctx, "t1", "rae")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.r.Expires(ctx, r, now), now.Add(d.Keep.SessionRetention()); !got.Equal(want) {
		t.Fatalf("got %v, want %v (the agent's keep rules)", got, want)
	}

	// Keep rules with a kind kept until deleted: the run is kept until deleted.
	d.Keep[session.Report] = session.Rule{Keep: session.Kept}
	if err := f.agents.Put(ctx, d); err != nil {
		t.Fatal(err)
	}
	if got := f.r.Expires(ctx, r, now); !got.IsZero() {
		t.Fatalf("got %v, want kept until deleted", got)
	}

	// An agent that can't be read: kept UnknownKeep, never for good.
	if err := f.agents.Delete(ctx, "t1", "rae"); err != nil {
		t.Fatal(err)
	}
	if got := f.r.Expires(ctx, r, now); !got.Equal(now.Add(runner.UnknownKeep)) {
		t.Fatalf("removed agent: got %v", got)
	}
	f.r.Builder.Agents = brokenAgents{}
	if got := f.r.Expires(ctx, r, now); !got.Equal(now.Add(runner.UnknownKeep)) {
		t.Fatalf("failed read: got %v", got)
	}
}

func TestANamedRunStartsOnce(t *testing.T) {
	f := newFixture(t)
	s := server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "morning", Input: "go",
		ID: "0123456789abcdef0123456789abcdef"}
	first, err := f.r.Start(ctx, s)
	if err != nil || first.ID != s.ID || first.Status != run.Pending {
		t.Fatalf("got %+v (%v)", first, err)
	}
	again, err := f.r.Start(ctx, s)
	if !errors.Is(err, run.ErrExists) || again.ID != first.ID || again.Session != first.Session {
		t.Fatalf("again: %+v (%v), want the stored run with ErrExists", again, err)
	}
	if list, _ := f.store.List(ctx, "t1", "rae", 10); len(list) != 1 {
		t.Fatalf("%d sessions: a second delivery must open none", len(list))
	}
}

// lateRuns is a run store that answers the first Get as not found, as when
// another delivery stores the run between this one's Get and its Create.
type lateRuns struct {
	run.Runs
	gets int
}

func (l *lateRuns) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	if l.gets++; l.gets == 1 {
		return run.Run{}, run.ErrNotFound
	}
	return l.Runs.Get(ctx, tenant, id)
}

func TestANamedRunStartedMeanwhileIsReturned(t *testing.T) {
	f := newFixture(t)
	s := server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Source: "morning", Input: "go",
		ID: "0123456789abcdef0123456789abcdef"}
	first, err := f.r.Start(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	f.r.Runs = &lateRuns{Runs: f.r.Runs}
	again, err := f.r.Start(ctx, s)
	if !errors.Is(err, run.ErrExists) || again.ID != first.ID || again.Session != first.Session {
		t.Fatalf("got %+v (%v), want the stored run with ErrExists", again, err)
	}
	if list, _ := f.store.List(ctx, "t1", "rae", 10); len(list) != 1 {
		t.Fatalf("%d sessions: the one this Start opened must be removed", len(list))
	}
}

func BenchmarkStartAndExecute(b *testing.B) {
	f := newFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		f.model.add(say("done"))
		r, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkContinue(b *testing.B) {
	f := newFixture(b)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded"}}}, nil
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		f.model.add(use("c1", "stripe_refund", `{}`), say("waiting"), say("done"))
		f.refund.result = tool.Result{State: tool.StateHeld}
		r, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
			b.Fatal(err)
		}
		if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
			n.Requirements[0].Answered = f.clock.now()
			return nil
		}); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// The server's run routes, on this Runner: a run started over HTTP streams
// to its answer and is stored completed.
func TestTheServerRunsOnIt(t *testing.T) {
	f := newFixture(t, say("Refunded."))
	srv := httptest.NewServer((&server.Server{
		Auth:   func(*http.Request) (server.Caller, error) { return server.Caller{Tenant: "t1"}, nil },
		Agents: f.agents, Sessions: f.store, Notes: f.store, Runs: f.runs, Runner: f.r, Now: f.clock.now,
	}).Handler())
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/agents/rae/runs", "application/json", strings.NewReader(`{"input":"refund order 42"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var end struct {
		ID     string     `json:"id"`
		Status run.Status `json:"status"`
		Output string     `json:"output"`
	}
	_, last, _ := strings.Cut(string(body), "event: end\ndata: ")
	if err := json.Unmarshal([]byte(strings.TrimSpace(last)), &end); err != nil {
		t.Fatalf("no end event in %s", body)
	}
	if end.Status != run.Completed || end.Output != "Refunded." || !strings.Contains(string(body), "event: delta\n") {
		t.Fatalf("streamed %s", body)
	}
	if got := f.get(end.ID); got.Status != run.Completed {
		t.Fatalf("stored %+v", got)
	}
}

// What a run's failure was caused by stays out of what the tenant is shown:
// the run's error, streamed or read, and its events replayed.
func TestTheServerShowsNoPrivateCause(t *testing.T) {
	f := newFixture(t) // no replies: a model turn fails with "script: no more replies"
	srv := httptest.NewServer((&server.Server{
		Auth:   func(*http.Request) (server.Caller, error) { return server.Caller{Tenant: "t1"}, nil },
		Agents: f.agents, Sessions: f.store, Notes: f.store, Runs: f.runs, Runner: f.r, Now: f.clock.now,
	}).Handler())
	defer srv.Close()
	post := func(path, body string) string {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	runID := func(stream string) string {
		t.Helper()
		_, last, _ := strings.Cut(stream, "event: end\ndata: ")
		var end struct {
			ID     string     `json:"id"`
			Status run.Status `json:"status"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(last)), &end); err != nil || end.Status != run.Error {
			t.Fatalf("want an end event with the run failed, in %s", stream)
		}
		return end.ID
	}

	f.connectErr = errors.New("private backend diagnostic")
	built := post("/agents/rae/runs", `{"input":"go"}`)
	if strings.Contains(built, "private backend diagnostic") || !strings.Contains(built, runner.FailedBuild) {
		t.Fatalf("a failed build streamed %s", built)
	}
	runID(built)

	f.connectErr = nil
	stream := post("/agents/rae/runs", `{"input":"go"}`)
	id := runID(stream)
	replay := post("/agents/rae/runs/"+id+"/resume?as=service", "")
	resp, err := http.Get(srv.URL + "/agents/rae/runs/" + id + "?as=service")
	if err != nil {
		t.Fatal(err)
	}
	read, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for name, body := range map[string]string{"streamed": stream, "replayed": replay, "read": string(read)} {
		if strings.Contains(body, "no more replies") {
			t.Errorf("the model's failure is %s: %s", name, body)
		}
	}
	if !strings.Contains(replay, agent.ModelFailed) || !strings.Contains(string(read), runner.FailedFirstTurn) {
		t.Fatalf("replayed %s\nread %s", replay, read)
	}
}

// A run asked to stop while KIFF comes to hold one of its calls pauses, and
// once KIFF has resolved the hold it records the outcome and stops, CANCELLED.
func TestACancelDuringAHeldBatchEndsOnceResolved(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."))
	r := f.start(server.Start{Input: "refund"})
	f.refund.onCall = func() {
		f.refund.onCall = nil
		if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
			t.Error(err)
		}
	}
	paused := f.pause(r)
	if paused.Status != run.Paused || !paused.Cancel {
		t.Fatalf("paused %+v, want paused and asked to stop", paused)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refused by the owner"}}}, nil
	}
	turns := len(f.model.requests())
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Cancelled || got.Stop != string(agent.Cancelled) || got.Requirements != nil {
		t.Fatalf("ended %+v, want cancelled", got)
	}
	if n := len(f.model.requests()); n != turns {
		t.Fatalf("the model was called %d more times, want none", n-turns)
	}
	s, _, _ := f.store.Read(ctx, "t1", r.Session)
	if !f.state(r).Ended || len(s.Held) != 0 {
		t.Fatal("the cancelled run's recording still holds its session")
	}
}

// ctxRuns refuses a call whose context is done, as a real store's client does.
type ctxRuns struct{ *memory.Runs }

func (c ctxRuns) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	if err := ctx.Err(); err != nil {
		return run.Run{}, err
	}
	return c.Runs.Get(ctx, tenant, id)
}

func (c ctxRuns) Put(ctx context.Context, prev, next run.Run) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.Runs.Put(ctx, prev, next)
}

// The loop stops StopTimeout before the caller's deadline, so where the run
// stopped is stored in time. Only the loop does: the claim has the whole
// deadline, so a run is claimed and stored even with little time left.
func TestTheLoopLeavesTimeToStoreTheStop(t *testing.T) {
	f := newFixture(t, say("too late"))
	f.r.Runs = ctxRuns{f.runs}
	r := f.start(server.Start{Input: "go"})
	dctx, cancel := context.WithDeadline(ctx, time.Now().Add(runner.StopTimeout/2))
	defer cancel()
	got, err := f.r.Execute(dctx, "t1", r.ID, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	if got.Status != run.Error || got.Error != runner.FailedTime || got.Claim != "" {
		t.Fatalf("stored %+v, want the time limit", got)
	}
}

// flakyRuns fails the next fail reads.
type flakyRuns struct {
	*memory.Runs
	mu   sync.Mutex
	fail int
}

func (fr *flakyRuns) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	fr.mu.Lock()
	failing := fr.fail > 0
	if failing {
		fr.fail--
	}
	fr.mu.Unlock()
	if failing {
		return run.Run{}, errors.New("throttled")
	}
	return fr.Runs.Get(ctx, tenant, id)
}

// A store's passing error at a checkpoint doesn't end the run.
func TestAFailedCheckpointReadCarriesOn(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Refunded."))
	flaky := &flakyRuns{Runs: f.runs}
	f.r.Runs = flaky
	f.refund.onCall = func() { flaky.mu.Lock(); flaky.fail = 1; flaky.mu.Unlock() }
	r := f.start(server.Start{Input: "refund"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("got %+v, %v; want it completed", got, err)
	}
}

// A run whose turn after the hold failed still pauses, and the caller gets the
// failure to log.
func TestAPauseKeepsTheCauseOfAFailedTurn(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`)) // the turn after it fails
	r := f.start(server.Start{Input: "refund"})
	f.refund.result = tool.Result{Text: "held", State: tool.StateHeld}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "no more replies") {
		t.Fatalf("got %v, want the failed turn's cause", err)
	}
	if got.Status != run.Paused || len(got.Requirements) != 1 {
		t.Fatalf("stored %+v, want it paused", got)
	}
}

// throttled is a run store whose writes of a given status fail a number of
// times first, as DynamoDB's client can under throttling, and whose Create can
// fail.
type throttled struct {
	*memory.Runs
	status     run.Status
	fails      int
	failCreate bool
}

func (s *throttled) Put(cx context.Context, prev, next run.Run) error {
	if next.Status == s.status && s.fails > 0 {
		s.fails--
		return errors.New("throttled")
	}
	return s.Runs.Put(cx, prev, next)
}

func (s *throttled) Create(cx context.Context, r run.Run) error {
	if s.failCreate {
		return errors.New("throttled")
	}
	return s.Runs.Create(cx, r)
}

// A write that may pass (a throttled one) is tried again when storing where
// a run stopped, so an answered or paused run isn't lost to the sweep.
func TestAPassingFailureStoringTheStopIsRetried(t *testing.T) {
	for _, c := range []struct {
		status  run.Status
		replies []model.Reply
		held    bool
	}{
		{run.Completed, []model.Reply{say("Done.")}, false},
		{run.Paused, []model.Reply{use("c1", "stripe_refund", `{}`), say("Waiting for the owner.")}, true},
	} {
		t.Run(string(c.status), func(t *testing.T) {
			f := newFixture(t, c.replies...)
			if c.held {
				f.refund.result = tool.Result{Text: "KIFF holds this call for the owner", State: tool.StateHeld}
			}
			f.r.Runs = &throttled{Runs: f.runs, status: c.status, fails: 2}
			r := f.start(server.Start{Input: "go"})
			got, err := f.r.Execute(ctx, "t1", r.ID, nil)
			if err != nil || got.Status != c.status {
				t.Fatalf("got %+v, %v", got, err)
			}
			if stored := f.get(r.ID); stored.Status != c.status || stored.Output == "" {
				t.Fatalf("stored %+v", stored)
			}
		})
	}
}

// A run whose agent is gone by the time it executes ends ERROR, and is kept
// UnknownKeep, not for good: its keep rules went with the agent.
func TestARunWhoseAgentIsGoneExpires(t *testing.T) {
	f := newFixture(t, say("never"))
	r := f.start(server.Start{Input: "go"})
	if err := f.agents.Delete(ctx, "t1", "rae"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.r.Execute(ctx, "t1", r.ID, nil)
	if got.Status != run.Error || got.Error != runner.FailedBuild || !got.Expires.Equal(f.clock.now().Add(runner.UnknownKeep)) {
		t.Fatalf("got %+v", got)
	}
}

// A run that can't be stored leaves no session behind that Start opened for
// it; a session the caller gave is left as it is.
func TestAFailedStartLeavesNoSession(t *testing.T) {
	f := newFixture(t)
	given := f.start(server.Start{Input: "first"})
	f.r.Runs = &throttled{Runs: f.runs, failCreate: true}
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"}); err == nil {
		t.Fatal("no error")
	}
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: given.Session, Input: "again"}); err == nil {
		t.Fatal("no error")
	}
	sessions, err := f.store.List(ctx, "t1", "rae", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ID != given.Session {
		t.Fatalf("sessions %+v, want only the given one", sessions)
	}
}

// lostOnStop is a run store that answers the write of where a run stopped
// with a lost lease, as a store does once another writer moved the run on.
type lostOnStop struct{ *memory.Runs }

func (s lostOnStop) Put(cx context.Context, prev, next run.Run) error {
	if next.Status.Final() {
		return run.ErrLeaseLost
	}
	return s.Runs.Put(cx, prev, next)
}

// An error that won't pass (a lost lease) is not tried again: storing the
// stop gives up at once rather than spending StopTimeout on it.
func TestALastingFailureStoringTheStopIsNotRetried(t *testing.T) {
	f := newFixture(t, say("Done."))
	f.r.Runs = lostOnStop{f.runs}
	r := f.start(server.Start{Input: "go"})
	began := time.Now()
	_, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if !errors.Is(err, run.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("took %v: a lost lease was tried again", took)
	}
}

// A collected held call says what happened to it, from the answer KIFF
// recorded, or with none recorded, from what the collect returned (#69).
func TestHeldOutcome(t *testing.T) {
	sent := tool.Result{Text: "refunded re_1"}
	refused := tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}
	busy := tool.Result{Text: "This account's browser is busy. Nothing was sent.", IsError: true, State: tool.StateBusy, Code: "browser_busy"}
	for name, c := range map[string]struct {
		answer string
		res    tool.Result
		want   string
		isErr  bool
	}{
		"approved":                         {"approved", sent, "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\nrefunded re_1", false},
		"approved, no alert came":          {"", sent, "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\nrefunded re_1", false},
		"approved, the tool failed":        {"approved", tool.Result{Text: "card declined", IsError: true}, "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\ncard declined", true},
		"refused":                          {"refused", refused, "KIFF held this call for the owner, who refused it. It was not sent. Don't make this call again on your own. Tell the owner it wasn't sent and why, and wait: they can ask again if they still want it.\n\nKIFF said: Refused by KIFF.", true},
		"expired":                          {"expired", refused, "KIFF held this call for the owner, and the hold expired without an answer. It was not sent. Don't make this call again on your own. Tell the owner it wasn't sent and why, and wait: they can ask again if they still want it.\n\nKIFF said: Refused by KIFF.", true},
		"refused, the result unmarked":     {"refused", tool.Result{Text: "Not sent."}, "KIFF held this call for the owner, who refused it. It was not sent. Don't make this call again on your own. Tell the owner it wasn't sent and why, and wait: they can ask again if they still want it.\n\nKIFF said: Not sent.", true},
		"withdrawn":                        {"invalidated", refused, "KIFF held this call for the owner, and it was withdrawn because the run was asked to stop. It was not sent.\n\nKIFF said: Refused by KIFF.", true},
		"approved, refused when sent":      {"approved", refused, "KIFF held this call for the owner, who approved it, but KIFF refused it when it came to send it (its Card may have changed). It was not sent. " + runner.SayWhyFirst + "\n\nKIFF said: Refused by KIFF.", true},
		"approved, KIFF could not send it": {"approved", tool.Result{Text: "The tool could not be reached.", IsError: true, State: "failed"}, "KIFF held this call for the owner, who approved it. KIFF could not send it, so it was not sent. " + runner.SayWhyFirst + "\n\nKIFF said: The tool could not be reached.", true},
		"no alert, KIFF could not send it": {"", tool.Result{Text: "The tool could not be reached.", IsError: true, State: "failed"}, "KIFF held this call for the owner. KIFF could not send it, so it was not sent.\n\nKIFF said: The tool could not be reached.", true},
		"approved, the response was lost":  {"approved", tool.Result{Text: "Sent, response lost.", IsError: true, State: "unknown"}, "KIFF held this call for the owner, who approved it. KIFF sent it, but the tool's response was lost: whether it took effect is unknown. Don't repeat it; check first.\n\nKIFF said: Sent, response lost.", true},
		"the response was lost, unmarked":  {"approved", tool.Result{Text: "Sent.", State: "unknown"}, "KIFF held this call for the owner, who approved it. KIFF sent it, but the tool's response was lost: whether it took effect is unknown. Don't repeat it; check first.\n\nKIFF said: Sent.", true},
		"no alert, the response was lost":  {"", tool.Result{Text: "Sent, response lost.", IsError: true, State: "unknown"}, "KIFF held this call for the owner. KIFF sent it, but the tool's response was lost: whether it took effect is unknown. Don't repeat it; check first.\n\nKIFF said: Sent, response lost.", true},
		"approved, its connection busy":    {"approved", busy, "KIFF held this call for the owner, who approved it, but its connection refused it before sending anything. It was not sent. " + runner.SayWhyFirst + "\n\nThe connection said: This account's browser is busy. Nothing was sent.", true},
		"no alert, its connection busy":    {"", busy, "KIFF held this call for the owner, who approved it, but its connection refused it before sending anything. It was not sent. " + runner.SayWhyFirst + "\n\nThe connection said: This account's browser is busy. Nothing was sent.", true},
		"approved, its connection refused": {"approved", tool.Result{Text: "A fresh one is getting ready.", IsError: true, State: "forwarded", Code: "browser_error"}, "KIFF held this call for the owner, who approved it, but its connection refused it before sending anything. It was not sent. " + runner.SayWhyFirst + "\n\nThe connection said: A fresh one is getting ready.", true},
		"approved, forwarded":              {"approved", tool.Result{Text: "refunded re_1", State: "forwarded"}, "KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:\n\nrefunded re_1", false},
		"not approved, no alert came":      {"", refused, "KIFF held this call for the owner, and it was not approved (refused, or the hold expired). It was not sent. Don't make this call again on your own. Tell the owner it wasn't sent and why, and wait: they can ask again if they still want it.\n\nKIFF said: Refused by KIFF.", true},
	} {
		got := runner.HeldOutcome(run.Requirement{CallID: "c1", Answer: c.answer}, c.res)
		if got.Text != c.want || got.IsError != c.isErr {
			t.Errorf("%s: %q (error %v)\nwant %q (error %v)", name, got.Text, got.IsError, c.want, c.isErr)
		}
	}
}

// A crashed turn's call says what became of it: made once, or never sent, and by whom it was refused.
func TestResumedOutcome(t *testing.T) {
	const restarted = "The run stopped while this call was out, and was restarted. KIFF answered the call again by its operation ID"
	for name, c := range map[string]struct {
		res   tool.Result
		want  string
		isErr bool
	}{
		"made":                   {tool.Result{Text: "refunded re_1", State: "forwarded"}, restarted + ", so it was made once, not twice. The tool answered:\n\nrefunded re_1", false},
		"made, the tool failed":  {tool.Result{Text: "card declined", IsError: true, State: "forwarded"}, restarted + ", so it was made once, not twice. The tool answered:\n\ncard declined", true},
		"refused by KIFF":        {tool.Result{Text: "Refused.", IsError: true, State: tool.StateRefused}, restarted + ": it refused it, so it was not sent.\n\nKIFF said: Refused.", true},
		"its connection busy":    {tool.Result{Text: "Busy.", IsError: true, State: tool.StateBusy, Code: "browser_busy"}, restarted + ": its connection refused it before sending anything, so it was not sent.\n\nThe connection said: Busy.", true},
		"its connection refused": {tool.Result{Text: "Not signed in.", IsError: true, State: "forwarded", Code: "waits_for_approval"}, restarted + ": its connection refused it before sending anything, so it was not sent.\n\nThe connection said: Not signed in.", true},
		"the response was lost":  {tool.Result{Text: "Lost.", IsError: true, State: "unknown"}, restarted + ": it sent it, but the tool's response was lost, so whether it took effect is unknown. Don't repeat it; check first.\n\nKIFF said: Lost.", true},
	} {
		got := runner.ResumedOutcome(c.res)
		if got.Text != c.want || got.IsError != c.isErr {
			t.Errorf("%s: %q (error %v)\nwant %q (error %v)", name, got.Text, got.IsError, c.want, c.isErr)
		}
	}
}

// An approved step whose connection was busy when KIFF came to send it: the run is told that nothing was sent, whose
// yes went to that try and to say why before it asks again, and its record counts one call that failed, none sent and
// none unknown, so whoever shows the run never says that nobody knows.
func TestAnApprovedCallItsConnectionWasTooBusyForIsSaidAsNotSent(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for your yes."), say("It wasn't done: the browser was busy."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{
			Text: "This account's browser is busy. Nothing was sent.", IsError: true, State: tool.StateBusy, Code: "browser_busy"}}}, nil
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("ended %s, %v", got.Status, err)
	}
	if want := map[string]run.Tally{"stripe_refund": {Failed: 1}}; !reflect.DeepEqual(got.Tally, want) || got.Sent != 0 || len(got.Done) != 0 {
		t.Fatalf("counted %+v, sent %d, done %+v; want %+v and nothing sent", got.Tally, got.Sent, got.Done, want)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	told := last[len(last)-1].Blocks[0]
	if !told.IsError || !strings.Contains(told.Result, "It was not sent. "+runner.SayWhyFirst) || strings.Contains(told.Result, "KIFF then sent it") {
		t.Fatalf("the model read %q", told.Result)
	}
}

// A refused turn ends the run COMPLETED, stopped "refused", with the
// category it was refused for (#68).
func TestARefusedRunRecordsWhy(t *testing.T) {
	f := newFixture(t, model.Reply{Stop: model.Refused, Refusal: "cyber"})
	r := f.start(server.Start{Input: "x"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || got.Stop != string(agent.Refused) || got.Refusal != "cyber" {
		t.Fatalf("stored %s, stop %q, refusal %q", got.Status, got.Stop, got.Refusal)
	}
}

// A message the owner writes while the run goes is taken at its next
// checkpoint, marked taken on the run, recorded and read by the model; one
// written while the run is paused is taken once it continues (#102).
func TestTheOwnerSteersARunThatGoes(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Refunded €20 only."))
	r := f.start(server.Start{Input: "refund order 12"})
	f.refund.onCall = func() {
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "only the €20 one", "", "", run.Requester{}, f.clock.now()); err != nil {
			t.Error(err)
		}
	}
	var steered []string
	got, err := f.r.Execute(ctx, "t1", r.ID, func(e agent.Event) {
		if e.Kind == agent.Steered {
			steered = append(steered, e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || !slices.Equal(written(got.Taken()), []string{"only the €20 one"}) || len(got.Untaken()) != 0 {
		t.Fatalf("ended %+v", got)
	}
	reqs := f.model.requests()
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	// The result, the count of the calls that acted, then what the owner wrote.
	if len(last.Blocks) != 3 || !strings.HasPrefix(last.Blocks[1].Text, agent.TallyNote+"stripe_refund: 1 sent, ") || last.Blocks[2].Text != agent.SteerNote+"only the €20 one" {
		t.Fatalf("the model read %+v", last)
	}
	if !slices.Equal(steered, []string{"only the €20 one"}) {
		t.Fatalf("streamed %q", steered)
	}
	owner := 0
	for _, k := range f.events(got) {
		if k == session.OwnerMessage {
			owner++
		}
	}
	if owner != 2 {
		t.Fatalf("recorded %d owner messages, want the input and the one taken", owner)
	}
}

// A call that waits on the owner reads whether its own run holds an owner message it hasn't taken
// (tool.SteeringWaits): one written to another run of the account doesn't
// count, and reading it takes nothing, so the run still takes it at its next checkpoint.
// Plant: leave SteerWaiting unwired, or read the account's newest steering, and the first or second read fails.
func TestACallReadsOnlyItsOwnRunsUntakenMessage(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Refunded €20 only."))
	other := f.start(server.Start{Input: "something else"})
	r := f.start(server.Start{Input: "refund order 12"})
	var before, after bool
	f.refund.onCtx = func(ctx context.Context) {
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", other.ID, "for the other run", "", "", run.Requester{}, f.clock.now()); err != nil {
			t.Error(err)
		}
		before = tool.SteeringWaitsFrom(ctx)(ctx)
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "only the €20 one", "", "", run.Requester{}, f.clock.now()); err != nil {
			t.Error(err)
		}
		after = tool.SteeringWaitsFrom(ctx)(ctx)
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if before {
		t.Fatal("another run's message counted for this run")
	}
	if !after {
		t.Fatal("this run's own untaken message wasn't seen")
	}
	if !slices.Equal(written(got.Taken()), []string{"only the €20 one"}) || len(got.Untaken()) != 0 {
		t.Fatalf("the read took the message, or the checkpoint didn't: %+v", got)
	}
}

// A message the run has already taken (at its checkpoint before the model's turn) doesn't count: a call that
// waits on the owner later in the run reads no correction waiting.
// Plant: count taken messages too, and the read says yes.
func TestACallDoesntCountAMessageItsRunAlreadyTook(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Refunded €20 only."))
	r := f.start(server.Start{Input: "refund order 12"})
	if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "only the €20 one", "", "", run.Requester{}, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	read := true
	f.refund.onCtx = func(ctx context.Context) { read = tool.SteeringWaitsFrom(ctx)(ctx) }
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(written(got.Taken()), []string{"only the €20 one"}) {
		t.Fatalf("the checkpoint didn't take the message before the call: %+v", got)
	}
	if read {
		t.Fatal("a message the run already took counted as waiting")
	}
}

// failingGets is the run store with Get failing while fail is set.
type failingGets struct {
	run.Runs
	fail bool
}

func (s *failingGets) Get(ctx context.Context, tenant, id string) (run.Run, error) {
	if s.fail {
		return run.Run{}, errors.New("store unavailable")
	}
	return s.Runs.Get(ctx, tenant, id)
}

// A run that can't be read counts as one with a message waiting: a call that waits on the owner hands its
// pause to the model and sends nothing again, rather than re-send a step the owner may have corrected.
// Plant: say no on a failed read, and the read during the outage says no.
func TestAnUnreadableRunCountsAsAMessageWaiting(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Done."))
	r := f.start(server.Start{Input: "refund order 12"})
	runs := &failingGets{Runs: f.runs}
	f.r.Runs = runs
	var during, after bool
	f.refund.onCtx = func(ctx context.Context) {
		runs.fail = true
		during = tool.SteeringWaitsFrom(ctx)(ctx)
		runs.fail = false
		after = tool.SteeringWaitsFrom(ctx)(ctx)
	}
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !during {
		t.Fatal("a run that couldn't be read said no message waits")
	}
	if after {
		t.Fatal("once readable, a run with nothing written still said a message waits")
	}
}

// A message written while the run is paused waits on it, and the run takes
// it at its first checkpoint once it continues.
func TestAPausedRunTakesWhatTheOwnerWroteWhenItContinues(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Waiting."), say("Done, and noted."))
	r := f.start(server.Start{Input: "refund"})
	paused := f.pause(r)
	if paused.Status != run.Paused {
		t.Fatalf("paused %+v", paused)
	}
	if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "note it for next time", "", "", run.Requester{}, f.clock.now()); err != nil {
		t.Fatal(err)
	}
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "forwarded"}}}, nil
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || !slices.Equal(written(got.Taken()), []string{"note it for next time"}) {
		t.Fatalf("ended %+v", got)
	}
	reqs := f.model.requests()
	last := reqs[len(reqs)-1].Messages
	tail := last[len(last)-1]
	if tail.Blocks[len(tail.Blocks)-1].Text != agent.SteerNote+"note it for next time" {
		t.Fatalf("the continued run read %+v last", tail)
	}
}

// A message written while the agent writes its answer is taken before the run
// is stored as answered, and gets a turn of its own.
func TestAMessageWrittenDuringTheAnswerGetsATurn(t *testing.T) {
	f := newFixture(t, say("Refunded."), say("It was €20."))
	r := f.start(server.Start{Input: "refund order 12"})
	f.model.onTurn = func(n int) {
		if n == 1 {
			if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "how much was it?", "", "", run.Requester{}, f.clock.now()); err != nil {
				t.Error(err)
			}
		}
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || got.Output != "It was €20." || got.Turns != 2 || !slices.Equal(written(got.Taken()), []string{"how much was it?"}) {
		t.Fatalf("ended %+v", got)
	}
}

// A message taken right before a turn that fails is given back, not taken, so
// the caller sends it on: no turn read it.
func TestAMessageNoTurnReadIsGivenBack(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`)) // the turn after the tool fails: no more replies
	r := f.start(server.Start{Input: "refund"})
	f.refund.onCall = func() {
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "only the €20 one", "", "", run.Requester{}, f.clock.now()); err != nil {
			t.Error(err)
		}
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error {
		t.Fatalf("ended %+v, %v, want an error", got, err)
	}
	if !slices.Equal(written(got.Untaken()), []string{"only the €20 one"}) {
		t.Fatalf("steering %+v, want the message given back", got.Steering)
	}
}

// A message taken once the agent answered is read by the turn it's given,
// before any checkpoint: if that turn fails, it's given back, not taken.
func TestAMessageTakenAfterTheAnswerIsGivenBack(t *testing.T) {
	f := newFixture(t, say("Done.")) // the turn after the answer fails: no more replies
	r := f.start(server.Start{Input: "refund"})
	f.model.onTurn = func(n int) {
		if n == 1 {
			if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "only the €20 one", "", "", run.Requester{}, f.clock.now()); err != nil {
				t.Error(err)
			}
		}
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || got.Status != run.Error {
		t.Fatalf("ended %+v, %v, want an error", got, err)
	}
	if !slices.Equal(written(got.Untaken()), []string{"only the €20 one"}) {
		t.Fatalf("steering %+v, want the message given back", got.Steering)
	}
}

// A run asked to stop while the agent answered keeps its answer: a message
// that came meanwhile gets no turn, and stays not taken.
func TestACancelDuringTheAnswerTakesNoMessage(t *testing.T) {
	f := newFixture(t, say("Done."), say("never said"))
	r := f.start(server.Start{Input: "refund"})
	f.model.onTurn = func(n int) {
		if n != 1 {
			return
		}
		if _, _, err := run.SteerSaid(ctx, f.runs, "t1", r.ID, "and the other one", "", "", run.Requester{}, f.clock.now()); err != nil {
			t.Error(err)
		}
		if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error { n.Cancel = true; return nil }); err != nil {
			t.Error(err)
		}
	}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Output != "Done." || got.Turns != 1 || !slices.Equal(written(got.Untaken()), []string{"and the other one"}) {
		t.Fatalf("ended %+v", got)
	}
}

// A held call the owner didn't approve (here its hold expired) is theirs to
// ask for again, never the run's: the identical call made again in the same
// run isn't sent and KIFF isn't asked, so one request never becomes a chain
// of holds. Another call goes as before.
func TestAnUnapprovedHoldIsntAskedAgain(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42,"amount":60}`), say("Waiting for the owner."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
		n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), "expired"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}}}, nil
	}
	// The model asks again, the same call written differently, then another order.
	f.model.add(use("c2", "stripe_refund", `{ "amount": 60, "order": 42 }`), use("c3", "stripe_refund", `{"order":43,"amount":60}`), say("Order 43 is refunded; order 42 needs you."))
	before := len(f.refund.trials)
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == run.Paused {
		t.Fatalf("the run paused again: %+v", got.Requirements)
	}
	if calls := len(f.refund.trials) - before; calls != 1 {
		t.Fatalf("the refund tool was called %d times after the expiry, want 1 (order 43 only)", calls)
	}
	results := map[string]string{}
	for _, req := range f.model.reqs {
		for _, m := range req.Messages {
			for _, b := range m.Blocks {
				if b.Kind == model.ToolResult {
					results[b.CallID] = b.Result
				}
			}
		}
	}
	if !strings.Contains(results["c1"], runner.AskTheOwner) {
		t.Errorf("the expired hold's result: %q", results["c1"])
	}
	if results["c2"] != runner.NotAgain {
		t.Errorf("the same call again: %q, want NotAgain", results["c2"])
	}
	if results["c3"] != "refunded" {
		t.Errorf("another order: %q", results["c3"])
	}
}

// What the owner didn't approve holds for the whole run, not just the next
// pause: after another hold in between, approved, the first call made again
// still isn't sent.
func TestAnUnapprovedHoldIsntAskedAgainAfterAnotherPause(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for the owner."))
	r := f.start(server.Start{Input: "refund orders 42 and 50"})
	f.pause(r)
	answer := func(a string) {
		t.Helper()
		if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
			for i := range n.Requirements {
				n.Requirements[i].Answered, n.Requirements[i].Answer = f.clock.now(), a
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Hold 1 expires; the run asks for order 50, which is held too.
	answer("expired")
	f.r.Collect = func(_ context.Context, _ agent.Agent, reqs []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: reqs[0].CallID, Tool: "stripe_refund", Result: tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}}}, nil
	}
	f.model.add(use("c2", "stripe_refund", `{"order":50}`), say("Order 50 waits for you too."))
	f.refund.result = tool.Result{Text: "KIFF holds this call for the owner", State: tool.StateHeld}
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Paused || got.Requirements[0].CallID != "c2" {
		t.Fatalf("the second pause: %v %+v", err, got)
	}
	if len(got.NotAgain) != 1 || got.NotAgain[0].Tool != "stripe_refund" || string(got.NotAgain[0].Input) != `{"order":42}` {
		t.Fatalf("kept on the run: %+v", got.NotAgain)
	}
	// Hold 2 is approved; the run then sends order 42 again.
	answer("approved")
	f.r.Collect = func(_ context.Context, _ agent.Agent, reqs []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: reqs[0].CallID, Tool: "stripe_refund", Result: tool.Result{Text: "refunded", State: "forwarded"}}}, nil
	}
	f.refund.result = tool.Result{Text: "refunded"}
	f.model.add(use("c3", "stripe_refund", `{"order":42}`), say("Done."))
	before := len(f.refund.trials)
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status == run.Paused {
		t.Fatalf("the third turn: %v %+v", err, got)
	}
	if calls := len(f.refund.trials) - before; calls != 0 {
		t.Fatalf("order 42 reached the tool %d times after its hold expired", calls)
	}
	var c3 string
	for _, req := range f.model.reqs {
		for _, m := range req.Messages {
			for _, b := range m.Blocks {
				if b.Kind == model.ToolResult && b.CallID == "c3" {
					c3 = b.Result
				}
			}
		}
	}
	if c3 != runner.NotAgain {
		t.Errorf("order 42 again after another pause: %q, want NotAgain", c3)
	}
}

// ownTexts is texts without a continued run's note of its record
// (agent.RecordNote), which follows the held calls' results.
func ownTexts(msgs []model.Message) []string {
	return slices.DeleteFunc(texts(msgs), func(t string) bool {
		return strings.HasPrefix(t, "user: "+agent.RecordNote) || strings.HasPrefix(t, "user: "+agent.TallyNote)
	})
}

// lookUp is a tool that only reads. Each call runs onCall, if set.
type lookUp struct {
	name   string
	onCall func()
}

func (r *lookUp) Spec() model.ToolSpec {
	return model.ToolSpec{Name: r.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (r *lookUp) Access() tool.Access { return tool.Read }
func (r *lookUp) Gateway() bool       { return true }
func (r *lookUp) Call(context.Context, json.RawMessage) (tool.Result, error) {
	if r.onCall != nil {
		r.onCall()
	}
	return tool.Result{Text: "pi_1: 20.00 EUR"}, nil
}

// A turn whose calls act is stored before they go out, as the run's last safe
// step, and again with their results once they're in; a turn that only reads
// isn't. The run keeps none once it ends.
func TestARunStoresATurnBeforeItActs(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"payment":"pi_1"}`), use("c2", "stripe_read", `{}`), say("Refunded."))
	read := &lookUp{name: "stripe_read"}
	f.extra = []tool.Tool{read}
	r := f.start(server.Start{Input: "refund pi_1"})
	var sending, after *run.Turn
	f.refund.onCall = func() { sending = f.get(r.ID).Acting }
	read.onCall = func() { after = f.get(r.ID).Acting }
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil || got.Status != run.Completed {
		t.Fatalf("got %+v, %v", got, err)
	}
	callIn := func(turn *run.Turn) string {
		for _, b := range turn.Reply.Blocks {
			if b.Kind == model.ToolUse {
				return b.CallID
			}
		}
		return ""
	}
	if sending == nil || callIn(sending) != "c1" || len(sending.Results) != 0 {
		t.Fatalf("while the refund went: %+v, want its turn without results", sending)
	}
	// The read's turn didn't replace it: the refund's turn, with its result.
	if after == nil || callIn(after) != "c1" || len(after.Results) != 1 || after.Results[0].CallID != "c1" {
		t.Fatalf("while the read went: %+v, want the refund's turn with its result", after)
	}
	if stored := f.get(r.ID); stored.Acting != nil {
		t.Fatalf("an ended run keeps %+v", stored.Acting)
	}
}

// failActing is a run store whose write of a run's first acting turn fails.
type failActing struct{ *memory.Runs }

func (s failActing) Put(cx context.Context, prev, next run.Run) error {
	if prev.Acting == nil && next.Acting != nil {
		return errors.New("throttled")
	}
	return s.Runs.Put(cx, prev, next)
}

// A turn that can't be stored before it acts isn't made: nothing is sent that
// a crash couldn't carry on from.
func TestATurnNotStoredIsNotMade(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{}`), say("Refunded."))
	f.r.Runs = failActing{f.runs}
	r := f.start(server.Start{Input: "refund"})
	sent := false
	f.refund.onCall = func() { sent = true }
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err == nil || sent || got.Status != run.Error || len(got.Done) != 0 {
		t.Fatalf("got %+v, %v, sent %v; want an error and nothing sent", got, err, sent)
	}
}

// A run counts the calls KIFF refused outright and those it held that the
// owner refused, over all its parts and pauses: its usage report says them
// beside the AI it used, which they don't change.
func TestARunCountsItsRefusedAndDeclinedCalls(t *testing.T) {
	f := newFixture(t, use("c0", "stripe_refund", `{"order":41}`), use("c1", "stripe_refund", `{"order":42}`), say("Waiting for the owner."))
	refused := tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}
	held := tool.Result{Text: "KIFF holds this call for the owner", State: tool.StateHeld}
	calls := 0
	f.refund.onCall = func() {
		// Order 41 is outside the Card, so KIFF refuses it outright; every
		// other refund is held for the owner.
		if calls++; calls == 1 {
			f.refund.result = refused
		} else {
			f.refund.result = held
		}
	}
	r := f.start(server.Start{Input: "refund orders 41, 42 and 43"})
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Paused || got.Refused != 1 || got.Declined != 0 {
		t.Fatalf("first pause: %s, %d refused, %d declined; want 1 and 0", got.Status, got.Refused, got.Declined)
	}
	// The owner refuses order 42; the run then asks for 43, held again.
	if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
		n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), "refused"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(_ context.Context, _ agent.Agent, reqs []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: reqs[0].CallID, Tool: "stripe_refund", Result: tool.Result{Text: "Refused by the owner.", IsError: true, State: tool.StateRefused}}}, nil
	}
	f.model.add(use("c2", "stripe_refund", `{"order":43}`), say("Order 43 waits for you."))
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Paused || got.Refused != 1 || got.Declined != 1 {
		t.Fatalf("second pause: %s, %d refused, %d declined; want 1 and 1", got.Status, got.Refused, got.Declined)
	}
	// The owner refuses 43 too, and the run ends.
	if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
		n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), "refused"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.model.add(say("None of the refunds went through."))
	if got, err = f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got.Status != run.Completed || got.Refused != 1 || got.Declined != 2 || got.Cost == 0 {
		t.Fatalf("ended %s with %d refused, %d declined, cost %d; want 1 and 2, its AI still counted", got.Status, got.Refused, got.Declined, got.Cost)
	}
}

// A held call the owner approved that KIFF then refused to send (its Card
// changed since) is KIFF's refusal, not the owner's.
func TestAnApprovedHoldKIFFRefusedToSendCountsAsRefused(t *testing.T) {
	f := newFixture(t, use("c1", "stripe_refund", `{"order":42}`), say("Waiting for the owner."))
	r := f.start(server.Start{Input: "refund order 42"})
	f.pause(r)
	f.answer(r)
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "stripe_refund", Result: tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}}}, nil
	}
	f.model.add(say("It wasn't sent."))
	got, err := f.r.Execute(ctx, "t1", r.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Refused != 1 || got.Declined != 0 {
		t.Fatalf("%d refused, %d declined; want 1 and 0", got.Refused, got.Declined)
	}
}

// A person's chat that went quiet past the live window opens a new one
// (server.liveChat), but to them it's one chat: every run of the new one
// reads the quiet one's last turns first, theirs and the agent's words
// (30 Nov: a chat quiet for half an hour lost the shop's page the person had
// given, and the agent said it had no notes). Only their own chat with the
// agent carries, within the agent's history bound.
func TestANewChatCarriesTheLastTurnsOfTheQuietOneItFollows(t *testing.T) {
	f := newFixture(t, say("Which pens?"), say("Added the blue pens."), say("Buying the blue pens again."), say("Two, then."))
	zoe := run.Requester{Kind: run.ByMember, ID: "zoe"}
	first := f.start(server.Start{Input: "buy pens at https://shop.example/pens", Requester: zoe})
	if _, err := f.r.Execute(ctx, "t1", first.ID, nil); err != nil {
		t.Fatal(err)
	}
	more := f.start(server.Start{Session: first.Session, Input: "the blue ones", Requester: zoe})
	if _, err := f.r.Execute(ctx, "t1", more.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.clock.add(time.Hour)
	next := f.start(server.Start{Input: "buy again", Requester: zoe, Follows: first.Session})
	if !next.NewSession || next.Follows != first.Session || next.Session == first.Session {
		t.Fatalf("the new chat's run: new_session %v, follows %q, session %q", next.NewSession, next.Follows, next.Session)
	}
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs := f.model.requests()
	got := texts(reqs[2].Messages)
	if len(got) != 2 || got[1] != "user: buy again" {
		t.Fatalf("the new chat's first run saw %q", got)
	}
	carried := got[0]
	for _, want := range []string{"user: Your previous chat with this person went quiet", "Them: buy pens at https://shop.example/pens\n\nYou: Which pens?\n\nThem: the blue ones\n\nYou: Added the blue pens."} {
		if !strings.Contains(carried, want) {
			t.Fatalf("the carried turns %q lack %q", carried, want)
		}
	}
	// The new chat's next run reads them too, before its own history.
	again := f.start(server.Start{Session: next.Session, Input: "two of them", Requester: zoe})
	if _, err := f.r.Execute(ctx, "t1", again.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if got := texts(reqs[3].Messages); !slices.Equal(got, []string{carried, "user: buy again", "assistant: Buying the blue pens again.", "user: two of them"}) {
		t.Fatalf("the new chat's next run saw %q", got)
	}

	// Another person's chat named as followed: nothing carried.
	f.model.add(say("Hello."))
	luis := f.start(server.Start{Input: "hi", Requester: run.Requester{Kind: run.ByMember, ID: "luis"}, Follows: first.Session})
	if _, err := f.r.Execute(ctx, "t1", luis.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if got := texts(reqs[4].Messages); !slices.Equal(got, []string{"user: hi"}) {
		t.Fatalf("luis's chat saw %q", got)
	}

	// Within the agent's history bound: only the newest turns that fit.
	d := registrytest.Definition("t1", "rae")
	d.HistoryTokens = 20 // carries 10 tokens, about 40 bytes
	_ = f.agents.Put(ctx, d)
	f.model.add(say("Ok."))
	bounded := f.start(server.Start{Input: "and again", Requester: zoe, Follows: first.Session})
	if _, err := f.r.Execute(ctx, "t1", bounded.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	got = texts(reqs[5].Messages)
	if len(got) != 2 || !strings.HasSuffix(got[0], "\n\nThem: the blue ones\n\nYou: Added the blue pens.") || strings.Contains(got[0], "Which pens?") {
		t.Fatalf("a bounded carry saw %q", got)
	}
	// A newest turn alone over the bound keeps its end.
	d.HistoryTokens = 4 // carries 2 tokens, 8 bytes
	_ = f.agents.Put(ctx, d)
	f.model.add(say("Ok."))
	tiny := f.start(server.Start{Input: "once more", Requester: zoe, Follows: first.Session})
	if _, err := f.r.Execute(ctx, "t1", tiny.ID, nil); err != nil {
		t.Fatal(err)
	}
	reqs = f.model.requests()
	if got := texts(reqs[6].Messages); len(got) != 2 || !strings.HasSuffix(got[0], "\n\n…ue pens.") {
		t.Fatalf("a turn over the bound carried %q", got)
	}
}

// botGateway is a door bot's send tool through KIFF's gateway, under its
// connection's name, with its name at its vendor as KIFF lists it. It keeps
// the input of each call it gets.
type botGateway struct {
	name, vendor string
	result       tool.Result
	got          []string
}

func (b *botGateway) Spec() model.ToolSpec {
	return model.ToolSpec{Name: b.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (b *botGateway) Access() tool.Access { return tool.Write }
func (b *botGateway) Gateway() bool       { return true }
func (b *botGateway) VendorTool() string  { return b.vendor }
func (b *botGateway) Call(_ context.Context, in json.RawMessage) (tool.Result, error) {
	b.got = append(b.got, string(in))
	return b.result, nil
}

// After the owner refuses a door bot's post, the run wraps the bot's tool so
// the same post isn't asked again; another post through it still carries the
// AI disclosure first, by the tool's vendor name through the wrapper.
func TestARefusedBotPostLeavesTheNextOneDisclosed(t *testing.T) {
	const line = "Written by an AI agent for Maria Lopez."
	f := newFixture(t, use("c1", "post_to_slack", `{"channel":"C1","markdown_text":"Your order shipped."}`), say("Waiting for the owner."))
	def := registrytest.Definition("t1", "rae")
	def.Disclose = &agent.Disclosure{Line: line, In: []agent.DisclosureIn{{Tool: "SLACKBOT_SEND_MESSAGE", Fields: []string{"markdown_text"}}}}
	if err := f.agents.Put(ctx, def); err != nil {
		t.Fatal(err)
	}
	bot := &botGateway{name: "post_to_slack", vendor: "SLACKBOT_SEND_MESSAGE", result: tool.Result{Text: "KIFF holds this call for the owner", State: tool.StateHeld}}
	f.extra = []tool.Tool{bot}
	r := f.start(server.Start{Input: "tell the channel"})
	if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Paused {
		t.Fatalf("the held post: %+v %v", got.Status, err)
	}
	if _, err := run.Change(ctx, f.runs, f.get(r.ID), f.clock.now(), func(n *run.Run) error {
		n.Requirements[0].Answered, n.Requirements[0].Answer = f.clock.now(), "refused"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.r.Collect = func(context.Context, agent.Agent, []run.Requirement) ([]agent.ToolResultBody, error) {
		return []agent.ToolResultBody{{CallID: "c1", Tool: "post_to_slack", Result: tool.Result{Text: "Refused by KIFF.", IsError: true, State: tool.StateRefused}}}, nil
	}
	bot.result = tool.Result{Text: "posted"}
	f.model.add(use("c2", "post_to_slack", `{"channel":"C1","markdown_text":"Your order is on its way."}`), say("Posted."))
	if _, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(bot.got) != 2 {
		t.Fatalf("the bot got %d calls, want 2: %q", len(bot.got), bot.got)
	}
	for _, in := range bot.got {
		if !strings.Contains(in, `"markdown_text":"`+line+`\n\n`) || strings.Count(in, line) != 1 {
			t.Fatalf("a post went without the line first, once: %s", in)
		}
	}
}

// written is what each of steering's messages says.
func written(steering []run.Steering) []string {
	var out []string
	for _, s := range steering {
		out = append(out, s.Text)
	}
	return out
}
