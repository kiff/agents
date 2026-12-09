package agent_test

import (
	"context"
	"encoding/json"
	"maps"
	"sync"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// actTool is a browser act through KIFF that keeps the mark each call reached it with, and its input.
type actTool struct {
	name  string
	mu    sync.Mutex
	marks []map[string]string
	input []json.RawMessage
}

func (a *actTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: a.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (a *actTool) Access() tool.Access { return tool.Write }
func (a *actTool) Gateway() bool       { return true }
func (a *actTool) VendorTool() string  { return "browse_act" }
func (a *actTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.marks = append(a.marks, tool.ProvenanceFrom(ctx))
	a.input = append(a.input, input)
	return tool.Result{Text: "done"}, nil
}

// The act's call: the dune search typed from the person's words, the address typed from the record the run
// read, a value the model made up, and a mark the model wrote itself, which goes.
const markedAct = `{"url":"https://books.example/","provenance":{"z":"request"},"steps":[` +
	`{"fill":"q","value":"Dune"},{"fill":"a","value":"12 Rue des Lilas"},{"fill":"z","value":"a value made up"},{"click":"go","submits":false}]}`

func runMarked(t *testing.T, said []string) (*actTool, agent.ToolCallBody) {
	t.Helper()
	quickPages(t)
	read := &fakeTool{name: "browse_read_4vxj", access: tool.Read, gateway: true, result: tool.Result{Text: `{"address":"12 Rue des Lilas"}`}}
	act := &actTool{name: "browse_act_4vxj"}
	m := &script{replies: []model.Reply{
		use("c1", "browse_read_4vxj", `{"url":"https://books.example/account"}`),
		use("c2", "browse_act_4vxj", markedAct),
		say("Searched."),
	}}
	store, rec := start(t, session.KindRun)
	a := newAgent(m, read, act)
	if said != nil {
		a.Said = func() []string { return said }
	}
	if _, _, err := agent.Run(context.Background(), a, rec, nil, "Find Dune for me", nil); err != nil {
		t.Fatal(err)
	}
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", rec.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	var body agent.ToolCallBody
	for _, e := range events {
		if e.Kind != session.ToolCall {
			continue
		}
		var b agent.ToolCallBody
		if err := json.Unmarshal(e.Body, &b); err != nil {
			t.Fatal(err)
		}
		if b.Tool == "browse_act_4vxj" {
			body = b
		}
	}
	if len(act.marks) != 1 {
		t.Fatalf("the act was called %d times", len(act.marks))
	}
	return act, body
}

// A member's run: a value in their words is request, one from a record the run read is records, one the model
// made up is unknown. The call reaches the tool with the mark, the record keeps the same mark, and the model's
// own provenance argument is taken out of what's sent and recorded.
func TestABrowserActCarriesTheRuntimesMarkOfEachTypedValue(t *testing.T) {
	act, body := runMarked(t, []string{"Find Dune for me"})
	want := map[string]string{"q": agent.FromRequest, "a": agent.FromRecords, "z": agent.FromUnknown}
	if !maps.Equal(act.marks[0], want) {
		t.Fatalf("the call's marks %v, want %v", act.marks[0], want)
	}
	if !maps.Equal(body.Provenance, want) {
		t.Fatalf("the recorded marks %v, want %v", body.Provenance, want)
	}
	for _, in := range []json.RawMessage{act.input[0], body.Input} {
		var args map[string]json.RawMessage
		if err := json.Unmarshal(in, &args); err != nil {
			t.Fatal(err)
		}
		if _, ok := args[agent.ProvenanceArg]; ok || args["steps"] == nil {
			t.Fatalf("the model's provenance argument went with the call: %s", in)
		}
	}
}

// A run with no words that count (a door's, a schedule's, a manager's or another agent's: the runner gives no
// Said) marks nothing request, even a value the run's input holds: its input isn't the person's typing.
func TestARunWithNoSaidMarksNothingRequest(t *testing.T) {
	act, body := runMarked(t, nil)
	want := map[string]string{"q": agent.FromUnknown, "a": agent.FromRecords, "z": agent.FromUnknown}
	if !maps.Equal(act.marks[0], want) || !maps.Equal(body.Provenance, want) {
		t.Fatalf("marks %v, recorded %v, want %v", act.marks[0], body.Provenance, want)
	}
}

// Another tool's call carries no mark, through the gateway or not.
func TestOnlyABrowserActIsMarked(t *testing.T) {
	quickPages(t)
	refund := &fakeTool{name: "stripe_refund", access: tool.Write, gateway: true, result: tool.Result{Text: "ok"}}
	seen := map[string]string{"x": "y"}
	probe := &markProbe{fakeTool: refund, got: &seen}
	m := &script{replies: []model.Reply{use("c1", "stripe_refund", `{"steps":[{"fill":"q","value":"Dune"}]}`), say("Done.")}}
	_, rec := start(t, session.KindRun)
	a := newAgent(m, probe)
	a.Said = func() []string { return []string{"Dune"} }
	if _, _, err := agent.Run(context.Background(), a, rec, nil, "Dune", nil); err != nil {
		t.Fatal(err)
	}
	if seen != nil {
		t.Fatalf("a call that isn't a browser act carried marks %v", seen)
	}
}

type markProbe struct {
	*fakeTool
	got *map[string]string
}

func (p *markProbe) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	*p.got = tool.ProvenanceFrom(ctx)
	return p.fakeTool.Call(ctx, input)
}
