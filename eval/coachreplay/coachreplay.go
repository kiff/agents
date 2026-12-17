// Package coachreplay plays a recorded Coach chat back with no model call and
// no model bill. A replay file (contracts/coach-replays/<flow>.json, shared
// with the tafs runtime's replay tests) holds the turns Coach really took:
// what it said, each tool it called with its arguments, and what came back.
// Model serves those turns as the model, and Tools serve the recorded
// answers, so agents' own handling of every turn (the Card's read-back, a
// confirm only after its notice, the disclosure) runs on every change. The
// paid Eval then checks only the model itself.
//
// A replay file holds only fixture values (Check): replay files live in
// public repos, and recordings come from test accounts.
package coachreplay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// Replay is one recorded chat: Coach's turns in order, and State, what the
// account held when it was recorded (its tafs, grants and drafts), which the
// runtime's replay seeds its store from.
type Replay struct {
	About string `json:"about,omitempty"`
	// Source is "recorded" (from a kept chat, scrubbed) or "hand-written".
	Source   string          `json:"source,omitempty"`
	Recorded json.RawMessage `json:"recorded,omitempty"`
	State    json.RawMessage `json:"state,omitempty"`
	Turns    []Turn          `json:"turns"`
}

// Turn is one model turn: the person's words it answers, when they came
// just before it (Owner), Coach's own text (Text), then its calls.
type Turn struct {
	Owner string `json:"owner,omitempty"`
	Text  string `json:"text,omitempty"`
	Calls []Call `json:"calls,omitempty"`
}

// Call is a tool Coach called, with its input, and what came back. Result
// is a JSON value: an answer that is JSON is kept as JSON, any other as a
// string (Text).
type Call struct {
	Tool    string          `json:"tool"`
	Input   json.RawMessage `json:"input"`
	Result  json.RawMessage `json:"result"`
	IsError bool            `json:"is_error,omitempty"`
	// Side is "agents" on a call to one of agents' own tools (planque, show):
	// the tafs runtime's replay doesn't send it to tafs cloud, and agents'
	// replay of the shared files runs it here (replays_test.go).
	Side string `json:"side,omitempty"`
	// Partial is a call read from its kept trace (session.CallTrace) when the call itself has expired, and the trace
	// kept less than all of it: its input as it was, or only its field names (each null); what came back as it was
	// when it was an error, else nothing. A replay doesn't compare what comes back for it.
	Partial bool `json:"partial,omitempty"`
}

// Text is the result as the tool's text: a string as it is, any other JSON
// value compact.
func (c Call) Text() string {
	var s string
	if json.Unmarshal(c.Result, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, c.Result) == nil {
		return b.String()
	}
	return string(c.Result)
}

// resultOf keeps a tool's text as a JSON object or array when it is one,
// else as a JSON string.
func resultOf(text string) json.RawMessage {
	t := bytes.TrimSpace([]byte(text))
	if len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
		return json.RawMessage(t)
	}
	b, _ := json.Marshal(text)
	return b
}

// same says whether a tool's text is the recorded result: equal as JSON
// values when both are JSON, else equal as text.
func same(text string, c Call) bool {
	var got, want any
	if json.Unmarshal([]byte(text), &got) == nil && json.Unmarshal([]byte(c.Text()), &want) == nil {
		return reflect.DeepEqual(got, want)
	}
	return text == c.Text()
}

// stateTool is the tool whose first answer is the account's state.
const stateTool = "tafs_state"

// FromEvents writes a kept session's Coach turns as a replay: each turn's
// text, then its calls with what came back (tool_call and tool_result
// events, matched by call id, or a call's kept trace once those have expired:
// Call.Partial). State is the first tafs_state answer, when it is JSON. Scrub
// before it is kept anywhere.
func FromEvents(events []session.Event) (Replay, error) {
	var r Replay
	at := map[string][2]int{}       // call id → turn, call
	fromTraces := map[string]bool{} // the calls read from a trace, not from their kept call
	closed := true                  // the next text or call starts a new turn
	owner := ""                     // the person's words the next turn answers
	open := func() *Turn {
		if closed || len(r.Turns) == 0 {
			r.Turns = append(r.Turns, Turn{Owner: owner})
			closed, owner = false, ""
		}
		return &r.Turns[len(r.Turns)-1]
	}
	traced := false // traces follow their results one by one: the turn they're in closes at the next other event
	for _, e := range events {
		if traced && e.Kind != session.CallTrace {
			closed, traced = true, false
		}
		switch e.Kind {
		case session.OwnerMessage:
			var b agent.TextBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				return r, fmt.Errorf("event %d: %w", e.Seq, err)
			}
			closed, owner = true, b.Text
		case session.AgentMessage:
			var b agent.TextBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				return r, fmt.Errorf("event %d: %w", e.Seq, err)
			}
			if b.Aside {
				continue
			}
			if t := open(); t.Text != "" || len(t.Calls) > 0 {
				r.Turns = append(r.Turns, Turn{Text: b.Text})
			} else {
				t.Text = b.Text
			}
		case session.ToolCall:
			var b agent.ToolCallBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				return r, fmt.Errorf("event %d: %w", e.Seq, err)
			}
			t := open()
			at[b.CallID] = [2]int{len(r.Turns) - 1, len(t.Calls)}
			t.Calls = append(t.Calls, Call{Tool: b.Tool, Input: b.Input})
		case session.ToolResult:
			var b agent.ToolResultBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				return r, fmt.Errorf("event %d: %w", e.Seq, err)
			}
			i, ok := at[b.CallID]
			if !ok {
				return r, fmt.Errorf("event %d: a result for call %s, which no kept call made", e.Seq, b.CallID)
			}
			c := &r.Turns[i[0]].Calls[i[1]]
			c.Result, c.IsError = resultOf(b.Text), b.IsError
			if c.Tool == stateTool && r.State == nil && !b.IsError && json.Valid([]byte(b.Text)) {
				r.State = json.RawMessage(b.Text)
			}
			closed = true // the model's next words are its next turn
		case session.CallTrace:
			var b session.CallTraceBody
			if err := json.Unmarshal(e.Body, &b); err != nil {
				return r, fmt.Errorf("event %d: %w", e.Seq, err)
			}
			c := fromTrace(b)
			if i, kept := at[b.CallID]; kept {
				if !fromTraces[b.CallID] {
					continue // the call and its result are kept whole: read once
				}
				// A held call is traced twice, at its hold and with what it came to once its run went on: the later
				// trace is the call's result, in its place.
				r.Turns[i[0]].Calls[i[1]] = c
				traced = true
				continue
			}
			t := open()
			at[b.CallID] = [2]int{len(r.Turns) - 1, len(t.Calls)}
			fromTraces[b.CallID] = true
			t.Calls = append(t.Calls, c)
			if c.Tool == stateTool && r.State == nil && !c.Partial && !c.IsError && json.Valid([]byte(b.Result)) {
				r.State = json.RawMessage(b.Result)
			}
			traced = true
		}
	}
	return r, nil
}

// fromTrace is the call a kept trace holds (FromEvents).
func fromTrace(b session.CallTraceBody) Call {
	c := Call{Tool: b.Tool, Input: b.Input, IsError: b.IsError, Result: json.RawMessage("null"),
		Partial: b.Input == nil || b.Result == "" && b.ResultBytes > 0}
	if b.Input == nil {
		in := map[string]any{}
		for _, f := range b.Fields {
			in[f] = nil
		}
		c.Input, _ = json.Marshal(in)
	}
	switch {
	case !c.Partial:
		c.Result = resultOf(b.Result)
	case b.IsError && b.Error != "":
		c.Result = resultOf(b.Error)
	}
	return c
}

// Model plays a replay's turns back as the model, in order, and checks what
// came back for each turn's calls against the recording (Diffs).
type Model struct {
	turns []Turn

	mu    sync.Mutex
	next  int
	diffs []string
}

// NewModel is the model of a replay.
func NewModel(r Replay) *Model { return &Model{turns: r.Turns} }

// Turn returns the next recorded turn, after checking the request's results
// for the turn before it.
func (m *Model) Turn(ctx context.Context, req model.Request, onText func(string)) (model.Reply, error) {
	if err := ctx.Err(); err != nil {
		return model.Reply{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.next > 0 {
		m.compare(m.next-1, req)
	}
	if m.next >= len(m.turns) {
		return model.Reply{}, fmt.Errorf("coachreplay: the recording has no turn %d", m.next+1)
	}
	t := m.turns[m.next]
	m.next++
	r := model.Reply{Stop: model.EndTurn}
	if t.Text != "" {
		r.Blocks = append(r.Blocks, model.Block{Kind: model.Text, Text: t.Text})
		if onText != nil {
			onText(t.Text)
		}
	}
	for i, c := range t.Calls {
		r.Blocks = append(r.Blocks, model.Block{Kind: model.ToolUse, CallID: callID(m.next-1, i), Tool: c.Tool, Input: c.Input})
		r.Stop = model.CallTools
	}
	return r, nil
}

func callID(turn, call int) string { return fmt.Sprintf("replay_%d_%d", turn+1, call+1) }

func (m *Model) compare(n int, req model.Request) {
	calls := m.turns[n].Calls
	if len(calls) == 0 || len(req.Messages) == 0 {
		return
	}
	got := map[string]model.Block{}
	for _, b := range req.Messages[len(req.Messages)-1].Blocks {
		if b.Kind == model.ToolResult {
			got[b.CallID] = b
		}
	}
	for i, c := range calls {
		b, ok := got[callID(n, i)]
		switch {
		case !ok:
			m.diffs = append(m.diffs, fmt.Sprintf("turn %d, %s: no result came back", n+1, c.Tool))
		case b.IsError != c.IsError || !c.Partial && !same(b.Result, c):
			m.diffs = append(m.diffs, fmt.Sprintf("turn %d, %s: got %q (error %v), recorded %q (error %v)", n+1, c.Tool, b.Result, b.IsError, c.Text(), c.IsError))
		}
	}
}

// Diffs is every difference so far between what came back and the recording.
func (m *Model) Diffs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.diffs...)
}

// Played is how many recorded turns were played.
func (m *Model) Played() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.next
}

// Tools are a replay's tools: each answers its calls with the answers
// recorded for it, in order, as a tool outside the agent would. access names
// a tool's access (Read when not named); gateway says they go through KIFF's
// gateway.
func Tools(r Replay, access map[string]tool.Access, gateway bool) []tool.Tool {
	byName := map[string]*replayed{}
	var out []tool.Tool
	for _, t := range r.Turns {
		for _, c := range t.Calls {
			rt := byName[c.Tool]
			if rt == nil {
				rt = &replayed{name: c.Tool, access: access[c.Tool], gateway: gateway}
				byName[c.Tool] = rt
				out = append(out, rt)
			}
			rt.answers = append(rt.answers, tool.Result{Text: c.Text(), IsError: c.IsError})
		}
	}
	return out
}

type replayed struct {
	name    string
	access  tool.Access
	gateway bool

	mu      sync.Mutex
	answers []tool.Result
}

func (t *replayed) Spec() model.ToolSpec {
	return model.ToolSpec{Name: t.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (t *replayed) Access() tool.Access { return t.access }
func (t *replayed) Gateway() bool       { return t.gateway }
func (t *replayed) Call(context.Context, json.RawMessage) (tool.Result, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.answers) == 0 {
		return tool.Result{}, fmt.Errorf("coachreplay: %s was called more often than recorded", t.name)
	}
	r := t.answers[0]
	t.answers = t.answers[1:]
	return r, nil
}
