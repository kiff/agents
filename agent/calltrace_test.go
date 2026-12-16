package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
	// A kept input is masked, so encoded again: the same JSON value, its keys in order.
	if b := got["show"]; b.CallID != "c1" || string(b.Input) != `{"id":"rules","text":"Rules","type":"notice"}` || b.Result != "shown: notice rules" || b.IsError {
		t.Errorf("show's trace: %+v", b)
	}
	// Named for its input: the input whole, the result as its size alone (customer rows never kept).
	if b := got["sheets_read"]; string(b.Input) != `{"range":"A1:B9","sheet":"s1"}` || b.Result != "" || b.ResultBytes != len(`{"rows":[["Ana","ana@customer.example"]]}`) {
		t.Errorf("the read's trace: %+v", b)
	}
	// Not named: the input's field names, the result's size, and that it failed, never its words: a vendor's error can
	// carry a customer's name, which no mask finds (an error is recorded as what it is, never its words).
	if b := got["stripe_refund"]; b.Input != nil || len(b.Fields) != 2 || b.Fields[0] != "amount" || b.Fields[1] != "charge" || b.Result != "" || !b.IsError || b.Error != "" {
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

// What a trace keeps outlives the run, so an address, a phone number or a secret-shaped string in it is masked before
// it's written, wherever it is: a kept input, a kept result, a failure's words, a field's name. The replays' own
// shapes, as eval/coachreplay masks them.
func TestACallTraceMasksAddressesNumbersAndSecrets(t *testing.T) {
	secret := "sk_" + "live_" + strings.Repeat("x", 16) // built here, so no key-shaped literal sits in this public repo
	show := &fakeTool{name: "show", access: tool.Own, result: tool.Result{Text: "shown to ana@customer.example, key " + secret}}
	send := &fakeTool{name: "mail_send", access: tool.Write, gateway: true, result: tool.Result{Text: "bounced: ben@partner.example", IsError: true}}
	m := &script{replies: []model.Reply{
		use("c1", "show", `{"type":"notice","id":"rules","text":"Call +33 6 12 34 56 78 or write ana@customer.example"}`),
		use("c2", "mail_send", `{"ben@partner.example":"hi"}`),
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
	a := newAgent(m, show, send)
	a.Trace = agent.Trace{Whole: []string{"show"}}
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
	var kept []string
	for _, e := range events {
		if e.Kind == session.CallTrace {
			kept = append(kept, string(e.Body))
		}
	}
	all := strings.Join(kept, "\n")
	if len(kept) != 2 {
		t.Fatalf("traces: %s", all)
	}
	for _, real := range []string{"ana@customer.example", "ben@partner.example", "12 34 56 78", secret} {
		if strings.Contains(all, real) {
			t.Errorf("a trace kept %q: %s", real, all)
		}
	}
	// A tool kept by its field names keeps no error words, masked or not.
	if strings.Contains(all, "bounced") {
		t.Errorf("a field-names-only tool's error words were kept: %s", all)
	}
	// Masked, never dropped: the trace still reads as the call it was.
	for _, fixture := range []string{"@example.com", "number-fixture-", "tok_fixture_", `"type":"notice"`} {
		if !strings.Contains(all, fixture) {
			t.Errorf("no %q in the traces: %s", fixture, all)
		}
	}
}

// A tool kept whole or by its input keeps a failure's words, masked; one kept by its field names keeps only that it
// failed. The plant: the field-names-only tool's error words never appear.
func TestACallTraceKeepsErrorWordsOnlyForToolsItKeeps(t *testing.T) {
	state := &fakeTool{name: "tafs_state", access: tool.Own, result: tool.Result{Text: "tafs cloud didn't answer for ana@customer.example", IsError: true}}
	look := &fakeTool{name: "app_look", access: tool.Read, gateway: true, result: tool.Result{Text: "not found: Ana Ruiz's order", IsError: true}}
	m := &script{replies: []model.Reply{use("c1", "tafs_state", `{}`), use("c2", "app_look", `{"order":"4471"}`), say("Done.")}}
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
	a := newAgent(m, state, look)
	a.Trace = agent.Trace{Inputs: []string{"tafs_state"}}
	if _, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil); err != nil {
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
		if e.Kind == session.CallTrace {
			var b session.CallTraceBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				t.Fatal(err)
			}
			got[b.Tool] = b
		}
	}
	if b := got["tafs_state"]; !b.IsError || b.Error != "tafs cloud didn't answer for person1@example.com" {
		t.Errorf("the kept tool's failure: %+v", b)
	}
	if b := got["app_look"]; !b.IsError || b.Error != "" || b.ResultBytes == 0 {
		t.Errorf("the field-names-only tool's failure: %+v", b)
	}
}

// A failure's words are cut on a character, whatever the script: 1,800 bytes of Japanese keep their first 512, never
// nothing but the ellipsis.
func TestACallTraceCutsAFailureOnACharacter(t *testing.T) {
	long := strings.Repeat("注文が見つかりません。", 60)
	state := &fakeTool{name: "tafs_state", access: tool.Own, result: tool.Result{Text: long, IsError: true}}
	m := &script{replies: []model.Reply{use("c1", "tafs_state", `{}`), say("Done.")}}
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
	a := newAgent(m, state)
	a.Trace = agent.Trace{Inputs: []string{"tafs_state"}}
	if _, _, err := agent.Run(context.Background(), a, r, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(context.Background(), "t1", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind != session.CallTrace {
			continue
		}
		var b session.CallTraceBody
		if err := json.Unmarshal(e.Body, &b); err != nil {
			t.Fatal(err)
		}
		words := strings.TrimSuffix(b.Error, "…")
		if !utf8.ValidString(b.Error) || len(words) < agent.CalledInputMax-3 || len(words) > agent.CalledInputMax || !strings.HasPrefix(long, words) {
			t.Fatalf("cut to %d bytes: %q", len(words), b.Error)
		}
		return
	}
	t.Fatal("no trace")
}
