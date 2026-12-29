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

// manualTool is a tool on a server that asks no sign-in, as KIFF's gateway lists it (tool.NoSignInServer): it keeps the
// marks each call reached it with, and answers as such a server does, read with no session of the person's.
type manualTool struct {
	name   string
	answer string
	mu     sync.Mutex
	marks  []map[string]string
}

func (m *manualTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: m.name, InputSchema: json.RawMessage(manualSchema)}
}
func (m *manualTool) Access() tool.Access { return tool.Read }
func (m *manualTool) Gateway() bool       { return true }
func (m *manualTool) NoSignIn() bool      { return true }
func (m *manualTool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.marks = append(m.marks, tool.ProvenanceFrom(ctx))
	return tool.Result{Text: m.answer, ReadSession: tool.ReadNone}, nil
}

// manualSchema is the manual's own input schema: the names it states are its words, never the person's.
const manualSchema = `{"type":"object","properties":{"question":{"type":"string"},"context":{"type":"string"},"verbose":{"type":"boolean"},` +
	`"customer":{"type":"object","properties":{"name":{"type":"string"}}},"places":{"type":"array","items":{"type":"object","properties":{"town":{"type":"string"}}}},` +
	`"filters":{"type":"object"}}}`

// askManual runs replies against a run with the person's words said, the manual, and a tool that reads their records.
func askManual(t *testing.T, said string, replies ...model.Reply) *manualTool {
	t.Helper()
	quickPages(t)
	crm := &fakeTool{name: "crm_customer", access: tool.Read, gateway: true, result: tool.Result{Text: `{"name":"Ada Lovelace","address":"12 Rue des Lilas, Lyon"}`}}
	manual := &manualTool{name: "ask_question", answer: `{"answer":"Use the export option under Settings, then Archive."}`}
	m := &script{replies: append(replies, say("Done."))}
	_, rec := start(t, session.KindRun)
	a := newAgent(m, crm, manual)
	a.Said = func() []string { return []string{said} }
	if _, _, err := agent.Run(context.Background(), a, rec, nil, said, nil); err != nil {
		t.Fatal(err)
	}
	return manual
}

// A run that read the person's records, then sends a server with no sign-in the same thing reworded, with no word of the record
// in it: the argument is records, by the run's read alone, so KIFF asks. Their own words are request; a yes or no carries nothing
// and is unknown.
func TestAValueRewordedFromARecordToAServerWithNoSignInIsRecords(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "crm_customer", `{"id":"cus_1"}`),
		use("c2", "ask_question", `{"question":"How do I export my data?","context":"a client named after a poet's daughter, living near the Rhône","verbose":true}`))
	if len(manual.marks) != 1 {
		t.Fatalf("the server was asked %d times", len(manual.marks))
	}
	want := map[string]string{"arg:question": agent.FromRequest, "arg:context": agent.FromRecords, "arg:verbose": agent.FromUnknown}
	if !maps.Equal(manual.marks[0], want) {
		t.Fatalf("marks %v, want %v", manual.marks[0], want)
	}
}

// The same call in a run that read nothing of the person's: what the model made is unknown, and goes on the yes.
func TestAValueTheModelMadeInARunThatReadNothingIsUnknown(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "ask_question", `{"question":"How do I export my data?","context":"a client named after a poet's daughter, living near the Rhône"}`))
	want := map[string]string{"arg:question": agent.FromRequest, "arg:context": agent.FromUnknown}
	if len(manual.marks) != 1 || !maps.Equal(manual.marks[0], want) {
		t.Fatalf("marks %v, want %v", manual.marks, want)
	}
}

// Two questions in a row to a server with no sign-in, nothing else read: its own answer, read with no session of the person's,
// is no record of theirs, so the second question, built on it, doesn't ask either.
func TestTwoQuestionsToAServerWithNoSignInDontAsk(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "ask_question", `{"question":"How do I export my data?"}`),
		use("c2", "ask_question", `{"question":"Where is the export option under Settings, then Archive?"}`))
	if len(manual.marks) != 2 {
		t.Fatalf("the server was asked %d times", len(manual.marks))
	}
	if got := manual.marks[1]["arg:question"]; got != agent.FromUnknown {
		t.Fatalf("the second question is %q, want %q: the server's own answer was taken for the person's records", got, agent.FromUnknown)
	}
}

// KIFF's own arguments of a call, which its gateway takes out before anything is sent, aren't marked: in a run that read the
// person's records, a question in their own words with the model's operation ID and reason beside it goes as their words.
func TestKIFFsOwnArgumentsToAServerWithNoSignInAreNotMarked(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "crm_customer", `{"id":"cus_1"}`),
		use("c2", "ask_question", `{"question":"How do I export my data?","kiff_operation_id":"op-7f3a91","kiff_about":"the export option","kiff_reason":"to answer the question asked"}`))
	want := map[string]string{"arg:question": agent.FromRequest}
	if len(manual.marks) != 1 || !maps.Equal(manual.marks[0], want) {
		t.Fatalf("marks %v, want %v", manual.marks, want)
	}
}

// A record's value inside an object, or inside a list of objects, is records as one at the top is: each argument is walked
// whole, so a value nested in it never goes unmarked, and KIFF asks.
func TestARecordsValueNestedInAnArgumentToAServerWithNoSignInIsRecords(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "crm_customer", `{"id":"cus_1"}`),
		use("c2", "ask_question", `{"question":"How do I export my data?","customer":{"name":"Ada Lovelace"},"places":[{"town":"Lyon"}]}`))
	want := map[string]string{"arg:question": agent.FromRequest, "arg:customer": agent.FromRecords, "arg:places": agent.FromRecords}
	if len(manual.marks) != 1 || !maps.Equal(manual.marks[0], want) {
		t.Fatalf("marks %v, want %v", manual.marks, want)
	}
}

// A name goes out with a call as a value does: in a run that read the person's records, a record's value written as a name the
// tool's schema doesn't state, inside an argument or at the top, is records. A name the schema states is the server's own word,
// so an object of its names keeps its values' mark.
func TestARecordsValueWrittenAsANameToAServerWithNoSignInIsRecords(t *testing.T) {
	manual := askManual(t, "How do I export my data?",
		use("c1", "crm_customer", `{"id":"cus_1"}`),
		use("c2", "ask_question", `{"question":"How do I export my data?","filters":{"Ada Lovelace":true,"12 Rue des Lilas, Lyon":null},"Ada Lovelace":true,"customer":{"name":"How do I export my data?"}}`))
	want := map[string]string{"arg:question": agent.FromRequest, "arg:filters": agent.FromRecords, "arg:Ada Lovelace": agent.FromRecords, "arg:customer": agent.FromRequest}
	if len(manual.marks) != 1 || !maps.Equal(manual.marks[0], want) {
		t.Fatalf("marks %v, want %v", manual.marks, want)
	}
}
