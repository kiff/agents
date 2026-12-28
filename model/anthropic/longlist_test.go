package anthropic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/model/anthropic"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

// refusedShape is why the Claude API would refuse a request's messages for
// their shape, or "": a text with nothing in it, a message with no block, a
// call without its result or a result without its call, thinking with no
// signature, more than four cache breakpoints.
func refusedShape(body []byte) string {
	var req struct {
		System   []map[string]any
		Tools    []map[string]any
		Messages []struct {
			Role    string
			Content []map[string]any
		}
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return "body: " + err.Error()
	}
	marks := 0
	count := func(b map[string]any) {
		if b["cache_control"] != nil {
			marks++
		}
	}
	for _, b := range append(req.System, req.Tools...) {
		count(b)
	}
	called := map[any]bool{}
	for i, m := range req.Messages {
		at := fmt.Sprintf("messages.%d", i)
		if len(m.Content) == 0 {
			return at + ": all messages must have non-empty content"
		}
		answered := map[any]bool{}
		next := map[any]bool{}
		for j, b := range m.Content {
			count(b)
			switch b["type"] {
			case "text":
				if s, _ := b["text"].(string); strings.TrimSpace(s) == "" {
					return fmt.Sprintf("messages: text content blocks must contain non-whitespace text (%d.%d)", i, j)
				}
			case "thinking":
				if s, _ := b["signature"].(string); s == "" {
					return fmt.Sprintf("%s.content.%d: invalid signature in thinking block", at, j)
				}
			case "tool_use":
				next[b["id"]] = true
			case "tool_result":
				if !called[b["tool_use_id"]] {
					return fmt.Sprintf("%s.content.%d: unexpected tool_use_id", at, j)
				}
				answered[b["tool_use_id"]] = true
			}
		}
		if len(answered) != len(called) {
			return at + ": tool_use ids were found without tool_result blocks immediately after"
		}
		called = next
	}
	if marks > 4 {
		return "messages: a maximum of 4 blocks with cache_control may be provided"
	}
	return ""
}

// listed is an app's long list, a day of it at each call.
type listed struct {
	mu     sync.Mutex
	inputs []string
}

func (l *listed) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "app_list", InputSchema: json.RawMessage(`{"type":"object","properties":{"day":{"type":"string"}}}`)}
}
func (l *listed) Access() tool.Access { return tool.Read }
func (l *listed) Gateway() bool       { return true }
func (l *listed) Call(_ context.Context, in json.RawMessage) (tool.Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inputs = append(l.inputs, string(in))
	n := len(l.inputs)
	return tool.Result{Text: fmt.Sprintf(`{"data":[{"id":"row_%04d","note":%q}],"has_more":true}`, n, strings.Repeat("x", 30<<10))}, nil
}

// A long list, read over many turns, ends in its answer whatever a turn on
// the way looks like: 17 looks, a note beside each, the results read already
// cleared on the way.
func TestALongListIsReadToItsEnd(t *testing.T) {
	const looks = 17
	for name, odd := range map[string]struct{ text, stop, input string }{
		"each turn whole":                      {"Notes so far: 9 rows.", "tool_use", `{"day":"09"}`},
		"a turn whose words are blank":         {"\n\n", "tool_use", `{"day":"09"}`},
		"a turn whose words are a leaked tag":  {"antml:final_answer", "tool_use", `{"day":"09"}`},
		"a turn cut off in the call it writes": {"Notes so far: 9 rows.", "max_tokens", `{"day":"0`},
	} {
		t.Run(name, func(t *testing.T) {
			turn, refused := 0, ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost { // the model's window, asked for the record alone
					w.WriteHeader(http.StatusNotFound)
					return
				}
				var raw json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&raw)
				if why := refusedShape(raw); why != "" {
					refused = why
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": why}})
					_, _ = w.Write(b)
					return
				}
				turn++
				text, stop, input := fmt.Sprintf("Notes so far: %d rows.", turn), "tool_use", fmt.Sprintf(`{"day":"%02d"}`, turn)
				if turn == 9 {
					text, stop, input = odd.text, odd.stop, odd.input
				}
				last := turn > looks
				if last {
					text, stop = "All of it.", "end_turn"
				}
				streamTurn(w, turn, text, stop, input, !last)
			}))
			defer srv.Close()
			list := &listed{}
			rec, err := session.NewRecorder(memory.New(), session.DefaultPolicy(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			s, err := rec.Open(context.Background(), "t1", "rae", session.KindChat)
			if err != nil {
				t.Fatal(err)
			}
			r, err := rec.Start(context.Background(), s, "r1", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			a := agent.Agent{Tenant: "t1", ID: "rae", Model: anthropic.New(option.WithAPIKey("k"), option.WithBaseURL(srv.URL), option.WithMaxRetries(0)), ModelID: "m",
				Price: model.Price{Input: 1, Output: 1}, MaxTokens: 1024, System: "You read lists.", Tools: []tool.Tool{list}, MaxCost: 1_000_000, MaxTurns: 60, Thinking: model.ThinkingUpdates}
			out, _, err := agent.Run(context.Background(), a, r, nil, "What came in?", nil)
			if err != nil || out.Text != "All of it." {
				t.Errorf("after %d turns the run ended %q with %q, %v; refused: %q", turn, out.Stop, out.Text, err, refused)
			}
			for i, in := range list.inputs {
				if in == "{}" {
					t.Errorf("look %d went out with no arguments, though its call was cut off as it was written", i+1)
				}
			}
		})
	}
}

// streamTurn answers one turn as the API streams it: thinking, words, and a call
// where the turn makes one.
func streamTurn(w http.ResponseWriter, turn int, text, stop, input string, call bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], b)
	}
	block := func(i int, start map[string]any, deltas ...map[string]any) {
		send(map[string]any{"type": "content_block_start", "index": i, "content_block": start})
		for _, d := range deltas {
			send(map[string]any{"type": "content_block_delta", "index": i, "delta": d})
		}
		send(map[string]any{"type": "content_block_stop", "index": i})
	}
	send(map[string]any{"type": "message_start", "message": map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "m", "content": []any{},
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}})
	block(0, map[string]any{"type": "thinking", "thinking": "", "signature": ""}, map[string]any{"type": "signature_delta", "signature": fmt.Sprintf("s%d", turn)})
	block(1, map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": text})
	if call {
		block(2, map[string]any{"type": "tool_use", "id": fmt.Sprintf("tu_%d", turn), "name": "app_list", "input": map[string]any{}},
			map[string]any{"type": "input_json_delta", "partial_json": input})
	}
	send(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 1}})
	send(map[string]any{"type": "message_stop"})
}

// Thinking cut off before its signature came, and a text with nothing in it,
// are left out of what's sent; a message that held nothing else keeps its
// place, so the turns still alternate.
func TestWhatTheAPIRefusesIsLeftOut(t *testing.T) {
	var refused string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		refused = refusedShape(body)
		if refused == "" && strings.Count(string(body), `"role"`) != 5 {
			refused = "a message is missing"
		}
		streamTurn(w, 1, "Done.", "end_turn", "", false)
	}))
	defer srv.Close()
	say := func(r model.Role, blocks ...model.Block) model.Message { return model.Message{Role: r, Blocks: blocks} }
	hi := model.Block{Kind: model.Text, Text: "Hi"}
	m := anthropic.New(option.WithBaseURL(srv.URL), option.WithAPIKey("k"), option.WithMaxRetries(0))
	_, err := m.Turn(context.Background(), model.Request{Model: "m", MaxTokens: 10, Messages: []model.Message{
		say(model.User, hi),
		say(model.Assistant, model.Block{Kind: model.Thinking, Text: "Let me"}, hi),
		say(model.User, hi),
		say(model.Assistant, model.Block{Kind: model.Text, Text: " \n"}),
		say(model.User, hi),
	}}, nil)
	if err != nil || refused != "" {
		t.Fatalf("%v; the API would refuse it: %q", err, refused)
	}
}
