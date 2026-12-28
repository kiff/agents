package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	runctx "github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// gatewayStandIn is KIFF's gateway as a client meets it on the wire: it asks its
// person once for each operation, and gives a done one its first answer again.
type gatewayStandIn struct {
	t       *testing.T
	yes     map[string]bool
	methods []string
	done    map[string]int
}

func (g *gatewayStandIn) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != kiff.URL {
		g.t.Errorf("a call went to %q, and KIFF's gateway is %q", r.URL, kiff.URL)
	}
	if r.Header.Get("Authorization") != "Bearer agent-key" {
		g.t.Error("a call went without the agent's key")
	}
	body, _ := io.ReadAll(r.Body)
	var msg struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		g.t.Error(err)
	}
	g.methods = append(g.methods, msg.Method)
	answer := func(status int, v any) *http.Response {
		b, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Mcp-Session-Id": {"s-1"}},
			Body: io.NopCloser(bytes.NewReader(b)), Request: r}
	}
	if msg.ID == nil {
		return answer(http.StatusAccepted, nil), nil
	}
	result := map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"experimental": map[string]any{kiff.HoldCapability: true}}}
	if msg.Method == "tools/call" {
		if msg.Params.Name != "browse_act_x9k2" {
			g.t.Errorf("the tool was called as %q, and it's served as browse_act_x9k2", msg.Params.Name)
		}
		operation, _ := msg.Params.Arguments[runctx.OperationArg].(string)
		if operation == "" {
			g.t.Error("a call went with no operation of its own")
		}
		said := func(text string, isError bool, meta map[string]any) map[string]any {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError, "_meta": map[string]any{kiff.MetaKey: meta}}
		}
		if !g.yes["exc-"+operation] {
			result = said("Held.", true, map[string]any{"state": "held", "operation_id": operation, "exception_id": "exc-" + operation})
		} else {
			if g.done[operation] == 0 {
				g.done[operation] = len(g.done) + 1
			}
			result = said(says(map[string]any{"page": map[string]any{"text": "Sent"}, "cart": g.done[operation]}), false, map[string]any{"state": "allowed"})
		}
	}
	return answer(http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result}), nil
}

// The way that a run on the test stack goes, from the first word to the gateway
// to a step that's made again: the shop's stand-in takes the calls after it.
func TestAHeldStepReachesTheGateway(t *testing.T) {
	g := &gatewayStandIn{t: t, yes: map[string]bool{}, done: map[string]int{}}
	call := throughGateway("agent-key", map[string]string{"browse_act": "browse_act_x9k2"}, &http.Client{Transport: g})
	s := sender{call: call, yes: func(_ context.Context, exception string) error { g.yes[exception] = true; return nil },
		operation: func() string { return "op-1" }}
	a, err := s.act(context.Background(), map[string]any{"url": "https://shop.test/item/pen"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a.yeses != 1 || a.end.IsError || !strings.Contains(a.end.Text, "Sent") {
		t.Fatalf("the step took %d yeses and ended %+v", a.yeses, a.end)
	}
	again, err := call(context.Background(), "browse_act", a.operation, a.input)
	if err != nil || again.State == tool.StateHeld || again.Text != a.end.Text {
		t.Errorf("the same step again gave %+v, %v", again, err)
	}
	if g.methods[0] != "initialize" {
		t.Errorf("the first word to the gateway was %q", g.methods[0])
	}
	if _, named := a.input[runctx.OperationArg]; named {
		t.Error("the operation was written into the step that its caller keeps")
	}
}

func TestAPageIsReadForWordsThatStandOnIt(t *testing.T) {
	const words = "1 EUR 5.3484"
	whole, bare := map[string]any{"page": map[string]any{"text": "Rates " + words}}, map[string]any{"page": map[string]any{"text": "Rates"}, "loading": "Still loading."}
	// A page read as text is the answer itself, with no "page" around it.
	read, short := map[string]any{"title": "Rates", "text": "Rates " + words}, map[string]any{"title": "Rates", "text": "Rates", "not_asked": "Not sent."}
	for name, c := range map[string]struct {
		open, read any
		says       []string
		wrong      string
	}{
		"both hold them":       {whole, read, []string{"browse_open: 18 characters, the words asked for stand in it: true, still loading: false", "browse_read: 18 characters, the words asked for stand in it: true"}, ""},
		"only the read does":   {bare, read, []string{"browse_open: 5 characters, the words asked for stand in it: false, still loading: true"}, ""},
		"neither does":         {bare, short, []string{"browse_read: 5 characters, the words asked for stand in it: false, still loading: false, a request of its own not asked: true"}, "stand in neither answer"},
		"an answer of no page": {map[string]any{"error": "closed"}, short, nil, "stand in neither answer"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			n := 0
			err := sender{operation: func() string { n++; return "op" }, call: func(_ context.Context, name, _ string, input map[string]any) (tool.Result, error) {
				if input["url"] != "https://rates.test/" || (input["text"] == true) != (name == "browse_read") {
					t.Errorf("%s was asked with %v", name, input)
				}
				if name == "browse_open" {
					return tool.Result{Text: says(c.open)}, nil
				}
				return tool.Result{Text: says(c.read)}, nil
			}}.reads(context.Background(), "https://rates.test/", words, &out)
			if (err == nil) != (c.wrong == "") || err != nil && !strings.Contains(err.Error(), c.wrong) {
				t.Errorf("it ended %v, want %q", err, c.wrong)
			}
			for _, s := range c.says {
				if !strings.Contains(out.String(), s) {
					t.Errorf("it said %q, want %q in it", out.String(), s)
				}
			}
			if n != 2 {
				t.Errorf("%d calls, each with an operation of its own; want 2", n)
			}
		})
	}
	held := sender{operation: func() string { return "op" }, call: func(context.Context, string, string, map[string]any) (tool.Result, error) {
		return tool.Result{State: tool.StateHeld}, nil
	}}
	if err := held.reads(context.Background(), "https://rates.test/", words, io.Discard); err == nil || !strings.Contains(err.Error(), "gave no page") {
		t.Errorf("a page that waits for a yes ended %v", err)
	}
}
