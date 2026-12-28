package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// No new run starts while the account's tafs wait for credits: KIFF's
// answer is asked for each one, with the run's agent, and a refusal stores
// nothing and carries KIFF's code. KIFF not answering fails the start. A run
// started before goes on, and a repeated delivery of a stored run doesn't
// ask at all.
func TestNoRunStartsWhileTheTafsWaitForCredits(t *testing.T) {
	f := newFixture(t, say("Done."), say("Again."))
	stored := f.start(server.Start{Input: "before the credits ran out", ID: "firing-1", Trigger: run.BySchedule})
	var asked []string
	answer := struct {
		ok  bool
		why string
		err error
	}{false, "limit_reached", nil}
	f.r.Allowance = func(_ context.Context, tenant, agent, _ string) (bool, string, model.Plan, error) {
		asked = append(asked, tenant+"/"+agent)
		return answer.ok, answer.why, model.Plan{}, answer.err
	}
	for _, s := range []server.Start{
		{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"},
		{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "go", Source: "morning"},
		{Tenant: "t1", Agent: "rae", Trigger: run.ByTrial, Input: "try"},
	} {
		_, err := f.r.Start(ctx, s)
		var refusal *server.CreditsRefusal
		if !errors.As(err, &refusal) || refusal.Why != "limit_reached" {
			t.Fatalf("a %s run while the tafs wait: %v", s.Trigger, err)
		}
	}
	if len(asked) != 3 || asked[0] != "t1/rae" {
		t.Fatalf("asked %v", asked)
	}
	if runs, _ := f.runs.List(ctx, "t1", "rae", 10); len(runs) != 1 {
		t.Fatalf("a refused start stored a run: %d runs", len(runs))
	}
	// The run stored before goes on: Execute asks nothing.
	if got, err := f.r.Execute(ctx, "t1", stored.ID, nil); err != nil || got.Status != run.Completed || len(asked) != 3 {
		t.Fatalf("the run from before: %+v %v (asked %d)", got, err, len(asked))
	}
	// A repeated delivery of a stored run finds it, and asks nothing.
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "go", ID: "firing-1"}); !errors.Is(err, run.ErrExists) || len(asked) != 3 {
		t.Fatalf("a repeated firing: %v (asked %d)", err, len(asked))
	}
	// KIFF not answering: the start fails, as KIFF unanswered.
	answer.err = errors.New("KIFF is down")
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"}); err == nil || err.Error() != "KIFF didn't say whether a run may start" {
		t.Fatalf("KIFF down: %v", err)
	}
	// KIFF refusing the key is an answer, and no silence: 401 and 403 alone.
	for status, want := range map[int]string{401: tool.ErrKeyRefused.Error(), 403: tool.ErrKeyRefused.Error(),
		404: "KIFF didn't say whether a run may start", 429: "KIFF didn't say whether a run may start", 503: "KIFF didn't say whether a run may start"} {
		answer.err = fmt.Errorf("asked: %w", &kiff.AnswerError{Op: "allowance", Status: status})
		if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "go"}); err == nil || err.Error() != want {
			t.Fatalf("KIFF answers %d: %v, want %q", status, err, want)
		}
	}
	// Allowed: it starts.
	answer.ok, answer.why, answer.err = true, "", nil
	if r, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"}); err != nil || r.Status != run.Pending {
		t.Fatalf("allowed: %+v %v", r, err)
	}
}

// The plan KIFF says with its allowance is the run's: kept on the run at its
// start, and on each of its turns, for its share of Bedrock's day. A run
// executed later is sized by the plan said when it started, not by today's.
func TestARunKeepsThePlanKIFFSaidAtItsStart(t *testing.T) {
	f := newFixture(t, say("Done."))
	said := model.Plan{Kind: model.PlanSolo, PeriodMicroUSD: 80_000_000}
	f.r.Allowance = func(context.Context, string, string, string) (bool, string, model.Plan, error) {
		return true, "", said, nil
	}
	r, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"})
	if err != nil || r.Plan != said {
		t.Fatalf("started: %+v %v", r.Plan, err)
	}
	if stored, err := f.runs.Get(ctx, "t1", r.ID); err != nil || stored.Plan != said {
		t.Fatalf("stored: %+v %v", stored.Plan, err)
	}
	said = model.Plan{Kind: model.PlanNone} // what KIFF would say now
	if got, err := f.r.Execute(ctx, "t1", r.ID, nil); err != nil || got.Status != run.Completed {
		t.Fatalf("executed: %+v %v", got, err)
	}
	reqs := f.model.requests()
	if len(reqs) == 0 {
		t.Fatal("no turn")
	}
	for _, req := range reqs {
		if req.Plan != (model.Plan{Kind: model.PlanSolo, PeriodMicroUSD: 80_000_000}) || req.Tenant != "t1" {
			t.Fatalf("a turn's plan: %+v (%s)", req.Plan, req.Tenant)
		}
	}
}

// KIFF not answering whether a run may start is logged as what failed:
// neither KIFF's words nor a store's message, which can quote what was
// stored, reaches the log.
func TestAnUnansweredStartCheckLogsNoWords(t *testing.T) {
	const text = "Hi Anna, the invoice for 12 rue Exemple"
	f := newFixture(t, say("Done."))
	var logs bytes.Buffer
	f.r.Log = slog.New(slog.NewJSONHandler(&logs, nil))
	for _, failure := range []error{
		&kiff.AnswerError{Op: "allowance", Status: 503, Words: text},
		fmt.Errorf("kiff: allowance: the run's agent: %v", errors.New("ValidationException: "+text)),
	} {
		logs.Reset()
		f.r.Allowance = func(context.Context, string, string, string) (bool, string, model.Plan, error) {
			return false, "", model.Plan{}, failure
		}
		if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"}); err == nil {
			t.Fatal("started")
		}
		if l := logs.String(); l == "" || strings.Contains(l, "invoice") || strings.Contains(l, "Validation") {
			t.Errorf("the log is %q", l)
		}
	}
	if !strings.Contains(logs.String(), `"err":"*errors.errorString"`) {
		t.Errorf("the log doesn't say what failed: %s", logs.String())
	}
}

// Invariant: a run KIFF holds money for never goes on past it, and its person hears what it found and why it stopped
// Category: money and sends
// Attack: a practice run of an account with no plan reads on past what KIFF held, or is cut off with nothing said, or a
// taf's own limit is told as the account's allowance
// Refused: it stops at a turn's end, answers from what it read, and says cost_cap with why beside it, used up only when it had the last of it; a held sum above the
// taf's own cap changes nothing
func TestARunStopsAtWhatKIFFHoldsForIt(t *testing.T) {
	for name, c := range map[string]struct {
		own, held int64
		stop, why string
		turns     int
	}{
		"held for two turns":     {500_000, 9_000, "cost_cap", run.StopShare, 2},
		"the last of it":         {500_000, 9_000, "cost_cap", run.StopAllowance, 2},
		"nothing held":           {500_000, 0, "answered", "", 4},
		"held above its own cap": {9_000, 10_000_000, "cost_cap", "", 2},
	} {
		f := newFixture(t, use("a", "stripe_refund", `{"n":"a"}`), use("b", "stripe_refund", `{"n":"b"}`), use("c", "stripe_refund", `{"n":"c"}`), say("Done."))
		if c.stop == "cost_cap" {
			f.model.replies = []model.Reply{use("a", "stripe_refund", `{"n":"a"}`), say("I read one of them. The rest is unread.")}
		}
		d := registrytest.Definition("t1", "rae")
		d.MaxCost = c.own
		if err := f.agents.Put(ctx, d); err != nil {
			t.Fatal(err)
		}
		f.r.Allowance = func(context.Context, string, string, string) (bool, string, model.Plan, error) {
			return true, "", model.Plan{Kind: model.PlanNone, RunMicroUSD: c.held, RunLast: c.why == run.StopAllowance}, nil
		}
		r := f.start(server.Start{Input: "try it"})
		got, err := f.r.Execute(ctx, "t1", r.ID, nil)
		if err != nil || got.Status != run.Completed || got.Stop != c.stop || got.StopWhy != c.why || len(f.model.requests()) != c.turns || got.Output == "" {
			t.Errorf("%s: %s %q %q after %d turns, said %q: %v", name, got.Status, got.Stop, got.StopWhy, len(f.model.requests()), got.Output, err)
		}
		if c.why != "" && got.Cost > c.held {
			t.Errorf("%s: cost %d of %d held", name, got.Cost, c.held)
		}
	}
}

// KIFF is asked under the id the run is stored with, and only for a start that's good: a yes holds money until that run reports.
func TestKIFFIsAskedForTheRunThatStarts(t *testing.T) {
	f := newFixture(t, say("Done."))
	var asked []string
	f.r.Allowance = func(_ context.Context, _, _, id string) (bool, string, model.Plan, error) {
		asked = append(asked, id)
		return true, "", model.Plan{Kind: model.PlanNone, RunMicroUSD: 180_000}, nil
	}
	if _, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "nobody", Trigger: run.ByOwner, Input: "go"}); err == nil || len(asked) != 0 {
		t.Fatalf("a start of no agent: %v, asked %v", err, asked)
	}
	if r := f.start(server.Start{Input: "go"}); len(asked) != 1 || asked[0] != r.ID {
		t.Errorf("run %s, asked for %v", r.ID, asked)
	}
	if r := f.start(server.Start{Tenant: "t1", Agent: "rae", Trigger: run.BySchedule, Input: "go", ID: "firing-1"}); len(asked) != 2 || asked[1] != "firing-1" || r.ID != "firing-1" {
		t.Errorf("a named run %s, asked for %v", r.ID, asked)
	}
}

// A start refused only for the account's other runs says so to whoever asked for it.
func TestARefusedStartSaysOtherRunsHoldTheRest(t *testing.T) {
	f := newFixture(t)
	for _, others := range []bool{true, false} {
		f.r.Allowance = func(context.Context, string, string, string) (bool, string, model.Plan, error) {
			return false, "no_plan", model.Plan{Kind: model.PlanNone, OthersHold: others}, nil
		}
		_, err := f.r.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "go"})
		var refusal *server.CreditsRefusal
		if !errors.As(err, &refusal) || refusal.Why != "no_plan" || refusal.Running != others {
			t.Errorf("others hold %v: %v", others, err)
		}
	}
}

// Invariant: money KIFF holds for a run is let go when the run never starts
// Category: money and sends
// Attack: starts that fail after KIFF's yes each leave their share held for days, so a person with no plan can't try again; or a
// named start's report at nothing takes the place of the one its next delivery sends
// Refused: a start that can't be stored lets its own go, at nothing; one its own checks refuse asks KIFF nothing; a named one keeps
// its hold for its next delivery; a stored run is let go by its own report alone
func TestAStartThatFailsLetsItsMoneyGo(t *testing.T) {
	f := newFixture(t, say("Done."))
	var asked, gone []string
	f.r.Allowance = func(_ context.Context, _, _, id string) (bool, string, model.Plan, error) {
		asked = append(asked, id)
		return true, "", model.Plan{Kind: model.PlanNone, RunMicroUSD: 180_000}, nil
	}
	f.r.Unstarted = func(_ context.Context, r run.Run) error {
		if r.Cost != 0 || !run.Reported(r) || r.Tenant != "t1" || r.Agent != "rae" || r.Created.IsZero() {
			t.Errorf("let go as %+v", r)
		}
		gone = append(gone, r.ID)
		return nil
	}
	start := func(s server.Start) error {
		s.Tenant, s.Agent, s.Trigger, s.Input = "t1", "rae", run.ByOwner, "go"
		_, err := f.r.Start(ctx, s)
		return err
	}
	if err := start(server.Start{Session: "nobody's"}); err == nil || len(asked) != 0 {
		t.Fatalf("a chat that isn't there: %v, asked %v", err, asked)
	}
	kept := f.r.Runs
	f.r.Runs = noCreate{kept}
	if err := start(server.Start{}); err == nil || len(asked) != 1 || len(gone) != 1 || gone[0] != asked[0] {
		t.Fatalf("a run that couldn't be stored: %v, asked %v, let go %v", err, asked, gone)
	}
	if err := start(server.Start{ID: "message-1"}); err == nil || len(gone) != 1 {
		t.Fatalf("a named one: %v, let go %v", err, gone)
	}
	f.r.Runs = kept
	if err := start(server.Start{}); err != nil || len(gone) != 1 {
		t.Fatalf("a run that starts: %v, let go %v", err, gone)
	}
	// Another message of the chat was first: its caller lets it go, once this one went into that run.
	r := f.start(server.Start{Input: "one", InChat: true})
	var taken *server.ChatTaken
	if err := start(server.Start{ID: "message-2", Session: r.Session, InChat: true}); !errors.As(err, &taken) || !errors.Is(err, run.ErrChatRun) || len(gone) != 1 {
		t.Fatalf("a chat with a run it didn't read: %v, let go %v", err, gone)
	}
	taken.LetGo()
	if len(gone) != 2 || gone[1] != "message-2" {
		t.Fatalf("let go %v", gone)
	}
	if err := start(server.Start{ID: "message-3", Session: r.Session, InChat: true, ChatRun: r.ID}); err != nil {
		t.Fatalf("over the run it read: %v", err)
	}
}

// noCreate is runs that can't be stored.
type noCreate struct{ run.Runs }

func (noCreate) Create(context.Context, run.Run) error { return errors.New("the table is down") }
