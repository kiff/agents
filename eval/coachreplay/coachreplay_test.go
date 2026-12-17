package coachreplay_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval/coachreplay"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// fake builds a secret-shaped test value at run time from its prefix and a
// run of x's, so no key-shaped literal sits in this public repo for a secret
// scanner to mistake for a real one.
func fake(prefix string, n int) string { return prefix + strings.Repeat("x", n) }

// liveKey is a made-up vendor key the chat below carries.
var liveKey = fake("sk_"+"live_", 16)

// A chat as a session keeps it: the owner asks, Coach reads the account's
// state, then says what it found and drafts a card, which is refused.
func keptChat(t *testing.T) []session.Event {
	t.Helper()
	var seq int64
	ev := func(kind session.EventKind, body any) session.Event {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		return session.Event{Run: "r1", Seq: seq, Kind: kind, Body: b}
	}
	return []session.Event{
		ev(session.OwnerMessage, agent.TextBody{Text: "Set up my invoices taf; mail ana.real@gmail.com"}),
		ev(session.ToolCall, agent.ToolCallBody{CallID: "c1", Tool: "tafs_state", Input: json.RawMessage(`{}`)}),
		ev(session.ToolResult, agent.ToolResultBody{CallID: "c1", Tool: "tafs_state", Result: tool.Result{Text: `{"tafs":[{"id":"7d1e9c2a-4b3f-4e8a-9c1d-2f3e4a5b6c7d"}],"grants":[]}`}}),
		ev(session.AgentMessage, agent.TextBody{Text: "You have one taf. I'll draft its card."}),
		ev(session.ToolCall, agent.ToolCallBody{CallID: "c2", Tool: "taf_dial", Input: json.RawMessage(`{"to":"ana.real@gmail.com","key":"` + liveKey + `"}`)}),
		ev(session.ToolResult, agent.ToolResultBody{CallID: "c2", Tool: "taf_dial", Result: tool.Result{Text: "refused: other_app_first", IsError: true}}),
		ev(session.AgentMessage, agent.TextBody{Text: "That was refused: connect the other app first."}),
	}
}

func TestAKeptChatBecomesTurnsWithTheirResults(t *testing.T) {
	r, err := coachreplay.FromEvents(keptChat(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Turns) != 3 {
		t.Fatalf("turns = %d (%+v), want 3: the state read, the text with its draft, the closing words", len(r.Turns), r.Turns)
	}
	if c := r.Turns[0].Calls; len(c) != 1 || c[0].Tool != "tafs_state" || r.Turns[0].Text != "" {
		t.Fatalf("turn 1 = %+v, want only the state read", r.Turns[0])
	}
	t2 := r.Turns[1]
	if t2.Text != "You have one taf. I'll draft its card." || len(t2.Calls) != 1 || t2.Calls[0].Text() != "refused: other_app_first" || !t2.Calls[0].IsError {
		t.Fatalf("turn 2 = %+v, want the text, then the refused draft", t2)
	}
	if r.Turns[2].Text == "" || len(r.Turns[2].Calls) != 0 {
		t.Fatalf("turn 3 = %+v, want the closing words alone", r.Turns[2])
	}
	if r.Turns[0].Owner != "Set up my invoices taf; mail ana.real@gmail.com" {
		t.Fatalf("turn 1's owner = %q, want the person's words it answers", r.Turns[0].Owner)
	}
	// A JSON answer is kept as JSON, so the runtime's replay compares its fields.
	if !strings.HasPrefix(string(r.Turns[0].Calls[0].Result), "{") {
		t.Fatalf("the state read's result = %s, want a JSON object", r.Turns[0].Calls[0].Result)
	}
	if !strings.Contains(string(r.State), `"tafs"`) {
		t.Fatalf("state = %s, want the first tafs_state answer", r.State)
	}
}

func TestAResultForACallNeverMadeIsRefused(t *testing.T) {
	ev := keptChat(t)
	if _, err := coachreplay.FromEvents(ev[2:]); err == nil {
		t.Fatal("a result whose call isn't kept was accepted")
	}
}

func TestScrubLeavesOnlyFixtureValues(t *testing.T) {
	r, err := coachreplay.FromEvents(keptChat(t))
	if err != nil {
		t.Fatal(err)
	}
	if coachreplay.Check(r) == nil {
		t.Fatal("Check passed a replay with a real address and a live key")
	}
	s, err := coachreplay.Scrub(r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s)
	for _, real := range []string{"ana.real@gmail.com", liveKey, "7d1e9c2a-4b3f-4e8a-9c1d-2f3e4a5b6c7d"} {
		if strings.Contains(string(b), real) {
			t.Fatalf("scrubbed replay still holds %q: %s", real, b)
		}
	}
	// The same value gets the same fixture everywhere (the state and its
	// copy in the read's result), so the chat still reads as one.
	if n := strings.Count(string(b), "uuid-fixture-1"); n != 2 {
		t.Fatalf("the taf's fixture id appears %d times, want 2: %s", n, b)
	}
	if !strings.Contains(string(b), "person1@example.com") {
		t.Fatalf("the address wasn't swapped for a fixture: %s", b)
	}
	if err := coachreplay.Check(s); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRefusesEachKindOfRealValue(t *testing.T) {
	for _, v := range []string{"someone@gmail.com", "+33 6 12 34 56 78", "06 12 34 56 78", "0612345678",
		fake("gh"+"p_", 24), "0123456789abcdef0123456789abcdef", fake("kiff_"+"live_", 6), fake("kiff_"+"oat_", 1),
		"4242 4242 4242 4242", "4242424242424242", "FR76 3000 6000 0112 3456 7890 189", "DE89370400440532013000",
		"7d1e9c2a-4b3f-4e8a-9c1d-2f3e4a5b6c7d", "(415) 555-0132", fake("acct_", 16),
		fake("wh"+"sec_", 32), fake("sk-"+"ant-", 20), fake("AI"+"za", 35)} {
		r := coachreplay.Replay{Turns: []coachreplay.Turn{{Text: "x " + v}}}
		if coachreplay.Check(r) == nil {
			t.Errorf("Check passed %q", v)
		}
	}
	ok := coachreplay.Replay{Turns: []coachreplay.Turn{{Text: "mail person2@example.com, call number-fixture-1, id uuid-fixture-2, key tok_fixture_3"}}}
	if err := coachreplay.Check(ok); err != nil {
		t.Errorf("Check refused fixture values: %v", err)
	}
	if coachreplay.Check(coachreplay.Replay{Source: "recorded from ana.real@gmail.com"}) == nil {
		t.Error("Check didn't read the replay's source")
	}
}

// The shared list's own cases (refused.json, the same as the runtime's): each
// caught value is refused, each kept one isn't, and Scrub turns every caught
// value into one Check passes.
func TestTheSharedRefusedListHoldsOnItsOwnCases(t *testing.T) {
	l := coachreplay.RefusedList()
	if len(l.Refused) == 0 || len(l.Caught) == 0 || len(l.Kept) == 0 {
		t.Fatal("refused.json has no patterns or no cases")
	}
	for _, v := range l.Caught {
		if coachreplay.Refuses(v) == "" {
			t.Errorf("caught case %q isn't refused", v)
		}
		s, err := coachreplay.Scrub(coachreplay.Replay{Turns: []coachreplay.Turn{{Text: "x " + v + " y"}}})
		if err != nil {
			t.Errorf("Scrub of %q: %v", v, err)
		} else if strings.Contains(s.Turns[0].Text, v) {
			t.Errorf("Scrub left %q", v)
		}
	}
	for _, v := range l.Kept {
		if what := coachreplay.Refuses(v); what != "" {
			t.Errorf("kept case %q is refused as %s", v, what)
		}
	}
}

// The replay through agents' real loop: the recorded turns are played as the
// model, the recorded answers come back from the tools, and nothing differs.
// A number written in any script's digits is swapped: Arabic-Indic,
// Eastern Arabic (Urdu) and Devanagari, as the right-to-left chats write them.
func TestScrubSwapsANumberInAnyDigits(t *testing.T) {
	for _, n := range []string{"٠٥٥ ١٢٣ ٤٥٦٧", "+٩٦٦ ٥٥ ١٢٣ ٤٥٦٧", "۰۳۰۰ ۱۲۳۴۵۶۷", "९८७६५ ४३२१०"} {
		s, err := coachreplay.Scrub(coachreplay.Replay{Turns: []coachreplay.Turn{{Text: "call " + n + " today"}}})
		if err != nil {
			t.Errorf("Scrub of %q: %v", n, err)
			continue
		}
		if strings.Contains(s.Turns[0].Text, n) || !strings.Contains(s.Turns[0].Text, "number-fixture-1") {
			t.Errorf("Scrub of %q = %q, want the number swapped", n, s.Turns[0].Text)
		}
	}
}

// Scrub leaves snake_case words that start like a Stripe prefix, and still
// swaps a real-length id.
func TestScrubKeepsWordsThatLookLikeAStripePrefix(t *testing.T) {
	r := coachreplay.Replay{Turns: []coachreplay.Turn{{Text: "status in_progress, sub_accounts, pm_reminders, ch_settings; customer cus_AbcdEfGhIjKlMn"}}}
	s, err := coachreplay.Scrub(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"in_progress", "sub_accounts", "pm_reminders", "ch_settings"} {
		if !strings.Contains(s.Turns[0].Text, w) {
			t.Errorf("Scrub swapped %q: %q", w, s.Turns[0].Text)
		}
	}
	if strings.Contains(s.Turns[0].Text, "cus_AbcdEfGhIjKlMn") {
		t.Errorf("Scrub kept a customer id: %q", s.Turns[0].Text)
	}
}

// Each string is scrubbed decoded, so a newline or a markup character next to
// a value neither breaks the replay nor hides the value.
func TestScrubReadsEachStringDecoded(t *testing.T) {
	r := coachreplay.Replay{Turns: []coachreplay.Turn{{
		Text: "Write to:\nana.real@gmail.com",
		Calls: []coachreplay.Call{{Tool: "taf_dial", Input: json.RawMessage(`{"to":"Ana <ana.real@gmail.com>","note":"line\nbob@corp.fr","phone":"06 12 34 56 78"}`),
			Result: json.RawMessage(`"sent to Ana <ana.real@gmail.com>, key ` + fake("kiff_"+"live_", 6) + `"`)}},
	}}}
	s, err := coachreplay.Scrub(r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(s)
	for _, real := range []string{"ana.real", "bob@corp.fr", "06 12 34 56 78", "kiff_" + "live_"} {
		if strings.Contains(string(b), real) {
			t.Fatalf("scrubbed replay still holds %q: %s", real, b)
		}
	}
	if !strings.Contains(s.Turns[0].Text, "\nperson1@example.com") || !strings.Contains(s.Turns[0].Calls[0].Text(), "Ana <person1@example.com>") {
		t.Fatalf("the text around a value changed: %q / %q", s.Turns[0].Text, s.Turns[0].Calls[0].Text())
	}
}

// A file the runtime wrote (a result as a JSON object, a "source") reads the
// same, and an object answers equal when its fields are, in any order.
func TestAReplayWithJSONResultsReadsAsTheRuntimeWritesIt(t *testing.T) {
	var r coachreplay.Replay
	if err := json.Unmarshal([]byte(`{"source":"hand-written","state":{"tafs":[]},"turns":[{"owner":"Why?","calls":[
		{"tool":"taf_check","input":{"taf":"taf-aaaa"},"result":{"taf":"Refunds","runs_read":0},"is_error":false},
		{"tool":"taf_run","input":{"taf":"taf-aaaa","run":"run_x"},"result":"not found","is_error":true}]}]}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Source != "hand-written" {
		t.Fatalf("source = %q", r.Source)
	}
	c := r.Turns[0].Calls
	if c[0].Text() != `{"taf":"Refunds","runs_read":0}` || c[1].Text() != "not found" {
		t.Fatalf("texts = %q, %q", c[0].Text(), c[1].Text())
	}
	m := coachreplay.NewModel(r)
	a := agent.Agent{Tenant: "t1", ID: "coach", Model: m, ModelID: "replay", MaxTokens: 1024, MaxCost: 1_000_000,
		Tools: answers{"taf_check": `{"runs_read":0,"taf":"Refunds"}`, "taf_run": "not found"}.tools()}
	_, _, err := agent.Run(context.Background(), a, recording(t), nil, "Why?", nil)
	if err == nil || !strings.Contains(err.Error(), "no turn 2") {
		t.Fatalf("err = %v, want the recording to end after its one turn", err)
	}
	if d := m.Diffs(); len(d) != 1 || !strings.Contains(d[0], "taf_run") {
		t.Fatalf("diffs = %v, want only taf_run's (answered without its error); taf_check's fields match in another order", d)
	}
}

// answers are tools that answer with fixed texts, never as errors.
type answers map[string]string

func (a answers) tools() []tool.Tool {
	var out []tool.Tool
	for name, text := range a {
		out = append(out, fixed{name, text})
	}
	return out
}

type fixed struct{ name, text string }

func (f fixed) Spec() model.ToolSpec {
	return model.ToolSpec{Name: f.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (f fixed) Access() tool.Access { return tool.Read }
func (f fixed) Gateway() bool       { return false }
func (f fixed) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: f.text}, nil
}

func TestARecordedChatReplaysThroughTheLoopWithNoModel(t *testing.T) {
	r, err := coachreplay.FromEvents(keptChat(t))
	if err != nil {
		t.Fatal(err)
	}
	m := coachreplay.NewModel(r)
	a := agent.Agent{Tenant: "t1", ID: "coach", Model: m, ModelID: "replay", MaxTokens: 1024, MaxCost: 1_000_000,
		Tools: coachreplay.Tools(r, nil, false)}
	out, _, err := agent.Run(context.Background(), a, recording(t), nil, "Set up my invoices taf.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Played() != 3 {
		t.Fatalf("played %d turns, want 3", m.Played())
	}
	if d := m.Diffs(); len(d) != 0 {
		t.Fatalf("the replay differs from the recording: %v", d)
	}
	if !strings.Contains(out.Text, "connect the other app first") {
		t.Fatalf("the run ended %q, want the recorded closing words", out.Text)
	}
}

// A changed answer is caught: here the draft is no longer refused.
func TestAChangedAnswerIsADiff(t *testing.T) {
	r, err := coachreplay.FromEvents(keptChat(t))
	if err != nil {
		t.Fatal(err)
	}
	m := coachreplay.NewModel(r)
	changed := r
	changed.Turns = append([]coachreplay.Turn(nil), r.Turns...)
	changed.Turns[1].Calls = []coachreplay.Call{{Tool: "taf_dial", Input: r.Turns[1].Calls[0].Input, Result: json.RawMessage(`"drafted"`)}}
	a := agent.Agent{Tenant: "t1", ID: "coach", Model: m, ModelID: "replay", MaxTokens: 1024, MaxCost: 1_000_000,
		Tools: coachreplay.Tools(changed, nil, false)}
	if _, _, err := agent.Run(context.Background(), a, recording(t), nil, "Set up my invoices taf.", nil); err != nil {
		t.Fatal(err)
	}
	d := m.Diffs()
	if len(d) != 1 || !strings.Contains(d[0], "taf_dial") {
		t.Fatalf("diffs = %v, want the draft's changed answer", d)
	}
}

func recording(t *testing.T) *session.Recording {
	t.Helper()
	rec, err := session.NewRecorder(memory.New(), session.DefaultPolicy(30*24*time.Hour))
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
	return r
}

var _ model.Model = (*coachreplay.Model)(nil)

// A session whose calls have expired still replays from its kept traces (session.CallTrace): a call kept whole
// replays as it was, and one kept only in part is Partial, so its input stands for itself and what came back isn't
// compared.
func TestACallTraceReplaysWhenItsCallHasExpired(t *testing.T) {
	var seq int64
	ev := func(kind session.EventKind, body any) session.Event {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		return session.Event{Run: "r1", Seq: seq, Kind: kind, Body: b}
	}
	events := []session.Event{
		ev(session.OwnerMessage, agent.TextBody{Text: "Set up my invoices taf"}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c1", Tool: "tafs_state", Input: json.RawMessage(`{}`), Result: `{"tafs":[]}`}),
		ev(session.AgentMessage, agent.TextBody{Text: "You have no taf yet."}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c2", Tool: "app_look", Fields: []string{"url"}, ResultBytes: 812}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c3", Tool: "taf_dial", Fields: []string{"to"}, IsError: true, Error: "refused: other_app_first"}),
		// A trace next to its kept call adds nothing: the call and its result are read once.
		ev(session.ToolCall, agent.ToolCallBody{CallID: "c4", Tool: "taf_check", Input: json.RawMessage(`{"taf":"t"}`)}),
		ev(session.ToolResult, agent.ToolResultBody{CallID: "c4", Tool: "taf_check", Result: tool.Result{Text: "ok"}}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c4", Tool: "taf_check", Fields: []string{"taf"}, ResultBytes: 2}),
	}
	r, err := coachreplay.FromEvents(events)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Turns) != 3 {
		t.Fatalf("turns = %d (%+v), want 3: the state read, the text with its two calls, the check", len(r.Turns), r.Turns)
	}
	if c := r.Turns[0].Calls; len(c) != 1 || c[0].Partial || !strings.HasPrefix(string(c[0].Result), "{") || !strings.Contains(string(r.State), `"tafs"`) {
		t.Fatalf("turn 1 = %+v (state %s), want the state read kept whole, its answer the state", r.Turns[0], r.State)
	}
	t2 := r.Turns[1]
	if t2.Text != "You have no taf yet." || len(t2.Calls) != 2 || !t2.Calls[0].Partial || string(t2.Calls[0].Input) != `{"url":null}` ||
		!t2.Calls[1].IsError || t2.Calls[1].Text() != "refused: other_app_first" {
		t.Fatalf("turn 2 = %+v, want the text, then the look and the refused dial, each in part", t2)
	}
	if c := r.Turns[2].Calls; len(c) != 1 || c[0].Partial || c[0].Text() != "ok" {
		t.Fatalf("turn 3 = %+v, want the kept check once, whole", r.Turns[2])
	}
}

// A held call is traced twice: at its hold, and with what it came to once the owner answered and its run went on.
// Once its call has expired, it replays as what it came to, in its place: one call, never the hold and then a second.
func TestAHeldCallReplaysAsWhatItCameTo(t *testing.T) {
	var seq int64
	ev := func(kind session.EventKind, body any) session.Event {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		return session.Event{Run: "r1", Seq: seq, Kind: kind, Body: b}
	}
	events := []session.Event{
		ev(session.OwnerMessage, agent.TextBody{Text: "Refund ch_big"}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c1", Tool: "taf_dial", Input: json.RawMessage(`{"to":"chat"}`), IsError: true, Error: "Held for the owner.", ResultBytes: 19}),
		ev(session.AgentMessage, agent.TextBody{Text: "Waiting for your approval."}),
		ev(session.CallTrace, session.CallTraceBody{CallID: "c1", Tool: "taf_dial", Input: json.RawMessage(`{"to":"chat"}`), Result: `{"dial":"v2"}`}),
		ev(session.AgentMessage, agent.TextBody{Text: "Done."}),
	}
	r, err := coachreplay.FromEvents(events)
	if err != nil {
		t.Fatal(err)
	}
	var calls []coachreplay.Call
	for _, turn := range r.Turns {
		calls = append(calls, turn.Calls...)
	}
	if len(calls) != 1 || calls[0].IsError || calls[0].Partial || calls[0].Text() != `{"dial":"v2"}` {
		t.Fatalf("calls = %+v, want the held dial once, as what it came to", calls)
	}
	if len(r.Turns) != 3 || len(r.Turns[0].Calls) != 1 || r.Turns[1].Text != "Waiting for your approval." || r.Turns[2].Text != "Done." {
		t.Fatalf("turns = %+v", r.Turns)
	}
}
