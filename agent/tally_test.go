package agent_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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

// seqTool answers its calls with results, in order, and the last one after.
type seqTool struct {
	name    string
	access  tool.Access
	results []tool.Result
	n       int
	mu      sync.Mutex
}

func (s *seqTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: s.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (s *seqTool) Access() tool.Access { return s.access }
func (s *seqTool) Gateway() bool       { return true }
func (s *seqTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.results[min(s.n, len(s.results)-1)]
	s.n++
	return r, nil
}

// uses is a reply that calls tools: pairs of call id and tool.
func uses(pairs ...string) model.Reply {
	var blocks []model.Block
	for i := 0; i < len(pairs); i += 2 {
		blocks = append(blocks, model.Block{Kind: model.ToolUse, CallID: pairs[i], Tool: pairs[i+1], Input: json.RawMessage(`{"charge":"ch_` + pairs[i] + `"}`)})
	}
	return model.Reply{Blocks: blocks, Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
}

// counts is the count the model read last in req: the text after its last
// message's results, "" when none follows them.
func counts(req model.Request) string {
	last := req.Messages[len(req.Messages)-1]
	for _, b := range last.Blocks {
		if b.Kind == model.Text && (strings.HasPrefix(b.Text, agent.TallyNote) || strings.HasPrefix(b.Text, agent.RecordTallyNote)) {
			return b.Text
		}
	}
	return ""
}

var (
	sent    = tool.Result{Text: "refunded", State: "allowed"}
	failed  = tool.Result{Text: "charge already refunded", IsError: true}
	refused = tool.Result{Text: "over the Card's limit", IsError: true, State: tool.StateRefused}
	held    = tool.Result{Text: "Held for the owner.", IsError: true, State: tool.StateHeld,
		Hold: &tool.Hold{Operation: "op-1", Exception: "exc_1", Expires: holdExpires}}
)

// outcomeConst is a named outcome in the package's source: its name and its words.
var outcomeConst = regexp.MustCompile(`(?m)^(?:const |\t)(Outcome[A-Z]\w*) *= "([^"]*)"$`)

// Every outcome a Called event names goes to one count, and a call that was
// never made to none: the count is the record's, outcome by outcome.
func TestTallyOf(t *testing.T) {
	counted := map[string]string{
		agent.OutcomeDone:                             "sent",
		agent.OutcomeApproved:                         "sent",
		agent.OutcomeChanged:                          "sent",
		agent.OutcomeCame:                             "sent",
		agent.OutcomeHeld:                             "held",
		agent.OutcomeRefused:                          "refused",
		agent.OutcomeDeclined:                         "refused",
		"held by KIFF, expired, not sent":             "refused",
		agent.OutcomeFailed:                           "failed",
		agent.OutcomeBusy:                             "failed",
		agent.OutcomeWaiting:                          "unknown",
		agent.OutcomeNotCame:                          "unknown",
		"sent, but whether it took effect is unknown": "unknown",
		agent.OutcomeNotMade:                          "",
		agent.OutcomeStopped:                          "",
		agent.OutcomeKept:                             "",
		agent.OutcomeUnsent:                           "",
		agent.OutcomeSame:                             "",
	}
	for outcome, want := range counted {
		if got := agent.TallyOf(outcome); got != want {
			t.Errorf("TallyOf(%q) = %q, want %q", outcome, got, want)
		}
	}
	// Every outcome the package names stands above, read from its source: one named later and counted
	// nowhere falls to "unknown", which tells a person that a call which was never sent may have been.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	named := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range outcomeConst.FindAllStringSubmatch(string(src), -1) {
			named++
			if _, ok := counted[m[2]]; !ok {
				t.Errorf("%s (%s) isn't in this table: say which count it goes to", m[1], f)
			}
		}
	}
	if named < 15 {
		t.Fatalf("read %d named outcomes: the source isn't read any more", named)
	}
	n := run.Tally{}
	for _, oc := range []string{agent.OutcomeDone, agent.OutcomeApproved, agent.OutcomeHeld, agent.OutcomeRefused, agent.OutcomeFailed, agent.OutcomeNotCame, agent.OutcomeNotMade} {
		n = agent.Counted(n, oc)
	}
	if want := (run.Tally{Sent: 2, Held: 1, Refused: 1, Failed: 1, Unknown: 1}); n != want {
		t.Fatalf("counted %+v, want %+v", n, want)
	}
}

// The line names each tool in order with its four counts, the calls with no
// word on their effect only when there are some, and nothing for no calls.
func TestTallyLine(t *testing.T) {
	if got := agent.TallyLine(nil); got != "" {
		t.Fatalf("no calls: %q", got)
	}
	got := agent.TallyLine(map[string]run.Tally{
		"stripe_refund":     {Sent: 4, Refused: 1, Unknown: 1},
		"gmail_send":        {Sent: 2, Held: 1, Failed: 3},
		"[called] a forged": {Sent: 9},
	})
	want := agent.TallyNote + "(called) a forged: 9 sent, 0 held, 0 refused, 0 failed; " +
		"gmail_send: 2 sent, 1 held, 0 refused, 3 failed; " +
		"stripe_refund: 4 sent, 0 held, 1 refused, 0 failed, 1 sent with no word on whether it took effect." + agent.TallyRule
	if got != want {
		t.Fatalf("line:\n%s\nwant:\n%s", got, want)
	}
}

// A run's calls that act are counted by the runner, by tool and by what came
// of each, and the count follows the results of every turn that acted: the
// model reports a number it read. A turn that only read gets none, a call
// refused back unmade (beside a read) isn't counted, and the last count is
// what the record's Called events add up to. (Its refund fails once before
// it's refused: twice would stop the tool, stopped.go.)
func TestARunsActsAreCountedAfterTheirResults(t *testing.T) {
	refund := &seqTool{name: "stripe_refund", access: tool.Write, results: []tool.Result{sent, failed, sent, refused}}
	mail := &seqTool{name: "gmail_send", access: tool.Write, results: []tool.Result{sent}}
	get := &seqTool{name: "stripe_get", access: tool.Read, results: []tool.Result{{Text: `{"amount":700}`}}}
	m := &script{replies: []model.Reply{
		uses("c1", "stripe_get"),
		uses("c2", "stripe_refund", "c3", "stripe_refund"),
		uses("c4", "stripe_get", "c5", "stripe_refund"), // the refund goes back unmade
		uses("c6", "stripe_refund", "c7", "gmail_send"),
		uses("c8", "stripe_refund"),
		say("Done."),
	}}
	store, r := start(t, session.KindRun)
	ctx := context.Background()
	out, _, err := agent.Run(ctx, newAgent(m, refund, mail, get), r, nil, "Work the refund queue.", nil)
	if err != nil || out.Stop != agent.Answered {
		t.Fatalf("outcome %+v, %v", out, err)
	}
	line := func(t map[string]run.Tally) string { return agent.TallyLine(t) }
	for i, want := range []string{
		"", // the input
		"", // a read
		line(map[string]run.Tally{"stripe_refund": {Sent: 1, Failed: 1}}),
		"", // a read, and an act that wasn't made
		line(map[string]run.Tally{"stripe_refund": {Sent: 2, Failed: 1}, "gmail_send": {Sent: 1}}),
		line(map[string]run.Tally{"stripe_refund": {Sent: 2, Failed: 1, Refused: 1}, "gmail_send": {Sent: 1}}),
	} {
		if got := counts(m.reqs[i]); got != want {
			t.Errorf("turn %d read the count\n%q\nwant\n%q", i+1, got, want)
		}
	}
	// One count per turn, after the results, never inside one.
	for i, req := range m.reqs {
		last := req.Messages[len(req.Messages)-1]
		n := 0
		for j, b := range last.Blocks {
			if b.Kind == model.ToolResult && strings.Contains(b.Result, agent.TallyNote) {
				t.Errorf("turn %d: a result carries the count: %q", i+1, b.Result)
			}
			if b.Kind == model.Text && strings.HasPrefix(b.Text, agent.TallyNote) {
				n++
				if j != len(last.Blocks)-1 {
					t.Errorf("turn %d: the count is block %d of %d, want last", i+1, j+1, len(last.Blocks))
				}
			}
		}
		if n > 1 {
			t.Errorf("turn %d read %d counts", i+1, n)
		}
	}
	// The record agrees: its Called events, counted, are the last line.
	if err := r.End(ctx); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(ctx, "t1", r.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	record := map[string]run.Tally{}
	for _, e := range events {
		if e.Kind != session.Called {
			continue
		}
		var b agent.CalledBody
		if err := json.Unmarshal(e.Body, &b); err != nil {
			t.Fatal(err)
		}
		if b.Tool == "stripe_get" {
			continue
		}
		record[b.Tool] = agent.Counted(record[b.Tool], b.Outcome)
	}
	if got, want := agent.TallyLine(record), counts(m.reqs[5]); got != want {
		t.Fatalf("the record adds up to\n%q\nthe model read\n%q", got, want)
	}
}

// The count carries on across a pause. The turn that says what the run waits
// for reads the held call as held; the run keeps the count without it, with
// its turn; continued, the call is counted as it ended (refused here), and
// the calls after it count on from there.
func TestTheCountCarriesOnAcrossAPause(t *testing.T) {
	refund := &seqTool{name: "stripe_refund", access: tool.Write, results: []tool.Result{sent, held, sent}}
	m := &script{replies: []model.Reply{
		uses("c1", "stripe_refund"),
		uses("c2", "stripe_refund"),
		say("One refund waits for you."),
		uses("c3", "stripe_refund"),
		say("Two refunded, one refused."),
	}}
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	a := newAgent(m, refund)
	stored, s := paused(t, store, rec, a)
	if got, want := counts(m.reqs[2]), agent.TallyLine(map[string]run.Tally{"stripe_refund": {Sent: 1, Held: 1}}); got != want {
		t.Fatalf("the turn that says what waits read\n%q\nwant\n%q", got, want)
	}
	if got := stored.Paused.Tally; len(got) != 1 || got["stripe_refund"] != (run.Tally{Sent: 1}) {
		t.Fatalf("the paused turn keeps %+v, want the one sent call", got)
	}
	// As a store keeps it: the count survives the turn's JSON.
	kept, err := json.Marshal(stored.Paused)
	if err != nil {
		t.Fatal(err)
	}
	stored.Paused = &run.Turn{}
	if err := json.Unmarshal(kept, stored.Paused); err != nil {
		t.Fatal(err)
	}
	stored.Requirements[0].Answer = "refused"
	ctx := context.Background()
	r, err := rec.Resume(ctx, s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	not := []agent.ToolResultBody{{CallID: "c2", Tool: "stripe_refund", Result: tool.Result{Text: "not sent", IsError: true, State: tool.StateRefused}}}
	out, _, err := agent.Continue(ctx, a, r, nil, stored, not, nil)
	if err != nil || out.Stop != agent.Answered {
		t.Fatalf("continued: %+v, %v", out, err)
	}
	if got, want := counts(m.reqs[3]), agent.TallyLine(map[string]run.Tally{"stripe_refund": {Sent: 1, Refused: 1}}); got != want {
		t.Fatalf("continued, the run read\n%q\nwant\n%q", got, want)
	}
	if got, want := counts(m.reqs[4]), agent.TallyLine(map[string]run.Tally{"stripe_refund": {Sent: 2, Refused: 1}}); got != want {
		t.Fatalf("after its next call, the run read\n%q\nwant\n%q", got, want)
	}
}

// A paused turn that acted beside the call the run waits for says its count
// again when the run continues: its results are sent as the run kept them.
func TestAContinuedRunReadsThePausedTurnsCount(t *testing.T) {
	refund := &seqTool{name: "stripe_refund", access: tool.Write, results: []tool.Result{sent, held}}
	m := &script{replies: []model.Reply{
		uses("c1", "stripe_refund", "c2", "stripe_refund"),
		say("One refund waits for you."),
		say("Both refunded."),
	}}
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	a := newAgent(m, refund)
	stored, s := paused(t, store, rec, a)
	stored.Requirements[0].Answer = "approved"
	ctx := context.Background()
	r, err := rec.Resume(ctx, s, stored.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The two went side by side: either may be the one KIFF held.
	ok := []agent.ToolResultBody{{CallID: stored.Requirements[0].CallID, Tool: "stripe_refund", Result: sent}}
	if _, _, err := agent.Continue(ctx, a, r, nil, stored, ok, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := counts(m.reqs[2]), agent.TallyLine(map[string]run.Tally{"stripe_refund": {Sent: 2}}); got != want {
		t.Fatalf("continued, the run read\n%q\nwant\n%q", got, want)
	}
}

// A call whose outcome comes later, as the vendor's event, was sent: the
// turn that says what the run waits for reads it so, and the continued run
// counts it as sent when the event came, and as sent with no word on its
// effect when the wait ran out.
func TestACallWhoseOutcomeComesLaterIsCounted(t *testing.T) {
	for _, c := range []struct {
		came bool
		want run.Tally
	}{
		{true, run.Tally{Sent: 1}},
		{false, run.Tally{Unknown: 1}},
	} {
		reply := &seqTool{name: "desk_reply", access: tool.Write, results: []tool.Result{{Text: `{"id":"reply_1"}`, State: tool.StateWaiting,
			Wait: &tool.Wait{Grant: "grt_desk", Event: "DESK_NEW_TICKET", Key: "reply_1", TimeoutS: 900}}}}
		m := &script{replies: []model.Reply{uses("c1", "desk_reply"), say("Waiting for the desk."), say("Done.")}}
		store := memory.New()
		rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		a := newAgent(m, reply)
		stored, s := paused(t, store, rec, a)
		// While it waits, the call is sent with no word yet on what came of it: never counted as gone through.
		if got, want := counts(m.reqs[1]), agent.TallyLine(map[string]run.Tally{"desk_reply": {Unknown: 1}}); got != want {
			t.Fatalf("the turn that says what waits read\n%q\nwant\n%q", got, want)
		}
		if len(stored.Paused.Tally) != 0 {
			t.Fatalf("the paused turn keeps %+v, want nothing: the run waits for its only call", stored.Paused.Tally)
		}
		result := tool.Result{Text: "The wait for the vendor's event ran out.", IsError: true}
		if c.came {
			stored.Requirements[0].Answered = time.Now()
			result = tool.Result{Text: `{"ticket":"tk_1"}`}
		}
		ctx := context.Background()
		r, err := rec.Resume(ctx, s, stored.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := agent.Continue(ctx, a, r, nil, stored, []agent.ToolResultBody{{CallID: "c1", Tool: "desk_reply", Result: result}}, nil); err != nil {
			t.Fatal(err)
		}
		if got, want := counts(m.reqs[2]), agent.TallyLine(map[string]run.Tally{"desk_reply": c.want}); got != want {
			t.Fatalf("came %v: continued, the run read\n%q\nwant\n%q", c.came, got, want)
		}
	}
}

// A run that crashed between an acting turn's two checkpoints is carried on
// from the first, stored with the count from before the turn. The turn's
// calls come back as the run's requirements, with their first outcomes, so
// the count takes them in: it isn't short by that turn's calls.
func TestACrashedTurnsCallsAreCountedWhenTheRunIsCarriedOn(t *testing.T) {
	refund := &seqTool{name: "stripe_refund", access: tool.Write, results: []tool.Result{sent}}
	m := &script{replies: []model.Reply{
		uses("c1", "stripe_refund"),
		uses("c2", "stripe_refund"),
		say("Never read: the run crashed."),
		say("Two refunded."),
	}}
	store := memory.New()
	rec, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := rec.Open(ctx, "t1", "rae", session.KindRun)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rec.Start(ctx, s, "r1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a := newAgent(m, refund)
	var stored []run.Turn
	a.Checkpoint = func(_ context.Context, turn run.Turn, _, _ string) error {
		stored = append(stored, turn)
		return nil
	}
	if _, _, err := agent.Run(ctx, a, r, nil, "Work the refund queue.", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	// The second turn's first checkpoint: its calls out, no result kept.
	crashed := stored[2]
	if len(crashed.Results) != 0 || crashed.Tally["stripe_refund"] != (run.Tally{Sent: 1}) {
		t.Fatalf("the turn stored before it acted: %+v", crashed)
	}
	if got := stored[3].Tally["stripe_refund"]; got != (run.Tally{Sent: 2}) {
		t.Fatalf("the turn stored with its results counts %+v, want both", got)
	}
	carried := run.Run{ID: "r1", Tenant: "t1", Agent: "rae", Session: s.ID, Status: run.Running, Input: "Work the refund queue.",
		Turns: 2, Resumes: 1, Paused: &crashed,
		Requirements: []run.Requirement{{CallID: "c2", Tool: "stripe_refund", Input: json.RawMessage(`{"charge":"ch_c2"}`), Kind: run.KindResume}}}
	r, err = rec.Resume(ctx, s, "r1")
	if err != nil {
		t.Fatal(err)
	}
	a.Checkpoint = nil
	first := []agent.ToolResultBody{{CallID: "c2", Tool: "stripe_refund", Result: sent}}
	if _, _, err := agent.Continue(ctx, a, r, nil, carried, first, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := counts(m.reqs[len(m.reqs)-1]), agent.TallyLine(map[string]run.Tally{"stripe_refund": {Sent: 2}}); got != want {
		t.Fatalf("carried on, the run read\n%q\nwant\n%q", got, want)
	}
}

// With record totals on, a read KIFF refuses is counted as refused (Eval
// 43243736555: two reads refused, a count of none, and a report that none were
// refused), a read that went through isn't counted, the model is told to give
// no totals, and the run's count comes back on its outcome (Outcome.Count).
// Off, as live agents run until callers show the count, the model reads the
// count and the rule it always did, and a refused read isn't counted.
func TestRecordTotalsCountARefusedReadAndAskForNoTotals(t *testing.T) {
	for _, record := range []bool{true, false} {
		get := &seqTool{name: "shop_get_order", access: tool.Read, results: []tool.Result{refused, {Text: `{"order":"o1"}`}}}
		refund := &seqTool{name: "stripe_refund", access: tool.Write, results: []tool.Result{sent}}
		m := &script{replies: []model.Reply{
			uses("c1", "shop_get_order"),
			uses("c2", "shop_get_order"),
			uses("c3", "stripe_refund"),
			say("Done."),
		}}
		_, r := start(t, session.KindRun)
		a := newAgent(m, get, refund)
		a.RecordTotals = record
		out, _, err := agent.Run(context.Background(), a, r, nil, "Work the queue.", nil)
		if err != nil || out.Stop != agent.Answered {
			t.Fatalf("record %v: outcome %+v, %v", record, out, err)
		}
		want := map[string]run.Tally{"stripe_refund": {Sent: 1}}
		line, after := agent.TallyLine, ""
		if record {
			want["shop_get_order"] = run.Tally{Refused: 1}
			line, after = agent.RecordTallyLine, agent.RecordTallyLine(map[string]run.Tally{"shop_get_order": {Refused: 1}})
		}
		if got := counts(m.reqs[1]); got != after {
			t.Errorf("record %v: after the refused read, the model read\n%q\nwant\n%q", record, got, after)
		}
		if got := counts(m.reqs[2]); got != "" {
			t.Errorf("record %v: after a read that went through, the model read a count: %q", record, got)
		}
		if got, w := counts(m.reqs[3]), line(want); got != w {
			t.Errorf("record %v: after the refund, the model read\n%q\nwant\n%q", record, got, w)
		}
		if got := out.Count(); len(got) != len(want) || got["shop_get_order"] != want["shop_get_order"] || got["stripe_refund"] != want["stripe_refund"] {
			t.Fatalf("record %v: the run's count %+v, want %+v", record, got, want)
		}
	}
	if !strings.Contains(agent.RecordTallyRule, "never write a number of what was sent") || !strings.Contains(agent.RecordTallyRule, "the items they acted on") {
		t.Fatalf("the record rule still asks the model to give a number: %q", agent.RecordTallyRule)
	}
	if !strings.HasSuffix(agent.RecordTallyLine(map[string]run.Tally{"a": {Sent: 1}}), agent.RecordTallyRule) || !strings.HasPrefix(agent.RecordTallyLine(map[string]run.Tally{"a": {Sent: 1}}), agent.RecordTallyNote) {
		t.Fatal("the record line isn't the record note and rule")
	}
}
