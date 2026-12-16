package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// A conversation the owner calls broken becomes a replay only if its calls are kept: tool_call and tool_result go
// with their run, since a read's result can carry a company's customer data. A definition that keeps call_trace gets
// each call kept, scrubbed: the input and the result whole only for the tools it names, else the input's field names
// and the result's size. The default keeps none.
func TestACallTraceKeepsOnlyWhatTheDefinitionNames(t *testing.T) {
	show := &fakeTool{name: "show", access: tool.Own, result: tool.Result{Text: "shown: notice rules"}}
	read := &fakeTool{name: "sheets_read", access: tool.Read, gateway: true, result: tool.Result{Text: `{"rows":[["Ana","ana@customer.example"]]}`}}
	refund := &fakeTool{name: "stripe_refund", access: tool.Write, gateway: true, result: tool.Result{Text: "card declined: do_not_honor", IsError: true}}
	m := &script{replies: []model.Reply{
		use("c1", "show", `{"type":"notice","id":"rules","text":"Rules"}`),
		use("c2", "sheets_read", `{"sheet":"s1","range":"A1:B9"}`),
		use("c3", "stripe_refund", `{"charge":"ch_1","amount":500}`),
		say("Done."),
	}}
	policy := session.DefaultPolicy(30 * 24 * time.Hour)
	policy[session.CallTrace] = session.Rule{Keep: session.Kept, Retention: 30 * 24 * time.Hour}
	store := memory.New()
	rec, err := session.NewRecorder(store, policy)
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Open(context.Background(), "t1", "coach", session.KindChat)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rec.Start(context.Background(), s, "r1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a := newAgent(m, show, read, refund)
	a.Trace = agent.Trace{Whole: []string{"show"}, Inputs: []string{"sheets_read"}}
	if _, _, err := agent.Run(context.Background(), a, r, nil, "Set it up.", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]session.CallTraceBody{}
	for _, e := range events {
		if e.Kind == session.ToolCall || e.Kind == session.ToolResult {
			t.Errorf("a %s outlived its run", e.Kind)
		}
		if e.Kind == session.CallTrace {
			var b session.CallTraceBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				t.Fatal(err)
			}
			got[b.Tool] = b
		}
	}
	// Named whole: its input and its result as they were.
	if b := got["show"]; b.CallID != "c1" || string(b.Input) != `{"type":"notice","id":"rules","text":"Rules"}` || b.Result != "shown: notice rules" || b.IsError {
		t.Errorf("show's trace: %+v", b)
	}
	// Named for its input: the input whole, the result as its size alone (customer rows never kept).
	if b := got["sheets_read"]; string(b.Input) != `{"sheet":"s1","range":"A1:B9"}` || b.Result != "" || b.ResultBytes != len(`{"rows":[["Ana","ana@customer.example"]]}`) {
		t.Errorf("the read's trace: %+v", b)
	}
	// Not named: the input's field names, the result's size, and a failure's words.
	if b := got["stripe_refund"]; b.Input != nil || len(b.Fields) != 2 || b.Fields[0] != "amount" || b.Fields[1] != "charge" || b.Result != "" || !b.IsError || b.Error != "card declined: do_not_honor" {
		t.Errorf("the refund's trace: %+v", b)
	}
	if len(got) != 3 {
		t.Fatalf("traces: %+v", got)
	}
}

// The default keeps no trace: every definition that doesn't ask for one is unchanged.
func TestNoCallTraceByDefault(t *testing.T) {
	show := &fakeTool{name: "show", access: tool.Own, result: tool.Result{Text: "shown"}}
	m := &script{replies: []model.Reply{use("c1", "show", `{"type":"notice","id":"n","text":"x"}`), say("Done.")}}
	store, r := start(t, session.KindRun)
	a := newAgent(m, show)
	a.Trace = agent.Trace{Whole: []string{"show"}}
	if _, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == session.CallTrace {
			t.Fatalf("a trace kept with no rule for it: %s", e.Body)
		}
	}
}
