package agent_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// laneTool is a browser tool that notes the order its calls arrive in and
// how many run at once, across every laneTool of the same log.
type laneTool struct {
	name   string
	log    *laneLog
	result tool.Result
}

type laneLog struct {
	mu      sync.Mutex
	order   []string
	running int
	most    int
	calls   int
}

func (l *laneTool) Spec() model.ToolSpec {
	return model.ToolSpec{Name: l.name, InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (l *laneTool) Access() tool.Access { return tool.Write }
func (l *laneTool) Gateway() bool       { return true }
func (l *laneTool) Call(_ context.Context, input json.RawMessage) (tool.Result, error) {
	l.log.mu.Lock()
	var in struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(input, &in)
	l.log.order = append(l.log.order, in.URL)
	l.log.running++
	l.log.calls++
	if l.log.running > l.log.most {
		l.log.most = l.log.running
	}
	l.log.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	l.log.mu.Lock()
	l.log.running--
	l.log.mu.Unlock()
	return l.result, nil
}

func browse(id, name, url string) model.Block {
	return model.Block{Kind: model.ToolUse, CallID: id, Tool: name, Input: json.RawMessage(`{"url":"` + url + `"}`)}
}

// A turn's browser calls to the same connection go one after another, in the order the model wrote them, whatever
// the taf's own instructions say: four opens in one turn reach the connection as four, never two at once. Another
// connection's calls, and every other tool, still go side by side.
func TestATurnsBrowserCallsToOneConnectionGoOneAfterAnother(t *testing.T) {
	same := &laneLog{}
	open := &laneTool{name: "browse_open_4vxj", log: same, result: tool.Result{Text: "page"}}
	read := &laneTool{name: "browse_read_4vxj", log: same, result: tool.Result{Text: "text"}}
	other := &laneLog{}
	elsewhere := &laneTool{name: "browse_open_kpzl", log: other, result: tool.Result{Text: "page"}}
	m := &script{replies: []model.Reply{
		sideBySide(browse("c1", "browse_open_4vxj", "https://shop.example/1"), browse("c2", "browse_open_4vxj", "https://shop.example/2"),
			browse("c3", "browse_read_4vxj", "https://shop.example/3"), browse("c4", "browse_open_4vxj", "https://shop.example/4"),
			browse("c5", "browse_open_kpzl", "https://other.example/1")),
		say("Read them."),
	}}
	_, rec := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), newAgent(m, open, read, elsewhere), rec, nil, "Compare prices.", nil); err != nil {
		t.Fatal(err)
	}
	if same.calls != 4 || same.most != 1 {
		t.Fatalf("the connection got %d calls, at most %d at once", same.calls, same.most)
	}
	want := []string{"https://shop.example/1", "https://shop.example/2", "https://shop.example/3", "https://shop.example/4"}
	for i, u := range want {
		if same.order[i] != u {
			t.Fatalf("order %v", same.order)
		}
	}
	if other.calls != 1 {
		t.Fatalf("the other connection: %d calls", other.calls)
	}
	for name, lane := range map[string]string{"browse_open_4vxj": "browse:4vxj", "browse_hand_result_4vxj": "browse:4vxj", "browse_": "", "browse_x_": "", "get_charge": "", "browse_open": ""} {
		if got := agent.BrowserLane(name); got != lane {
			t.Errorf("BrowserLane(%q) = %q, want %q", name, got, lane)
		}
	}
}

// A connection busy with another call sent nothing, so its answer never counts toward the run's failures: five
// busy answers in a row never stop the tool, while five real failures (each on its
// own page) still do.
func TestABusyConnectionsAnswerNeverCountsAsAFailure(t *testing.T) {
	run := func(r tool.Result) int {
		log := &laneLog{}
		open := &laneTool{name: "browse_open_4vxj", log: log, result: r}
		var replies []model.Reply
		for i := range agent.FailuresPerTool + 1 {
			replies = append(replies, model.Reply{Blocks: []model.Block{browse("c"+string(rune('a'+i)), "browse_open_4vxj", "https://shop.example/"+string(rune('a'+i)))},
				Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}})
		}
		replies = append(replies, say("Done."))
		_, rec := start(t, session.KindRun)
		if _, _, err := agent.Run(context.Background(), newAgent(&script{replies: replies}, open), rec, nil, "Open the shop.", nil); err != nil {
			t.Fatal(err)
		}
		return log.calls
	}
	busy := tool.Result{Text: "Refused by planque: this account's browser is busy with another call; try again in about 2 seconds. Nothing was sent.",
		IsError: true, State: tool.StateBusy}
	if n := run(busy); n != agent.FailuresPerTool+1 {
		t.Fatalf("busy answers stopped the tool: %d of %d calls made", n, agent.FailuresPerTool+1)
	}
	failed := tool.Result{Text: "the page couldn't be opened", IsError: true}
	if n := run(failed); n != agent.FailuresPerTool {
		t.Fatalf("real failures: %d calls made, want the tool stopped after %d", n, agent.FailuresPerTool)
	}
}
