package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	quickPages(t)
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
	quickPages(t)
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

// quickPages makes the gap between a site's pages a millisecond for a test.
func quickPages(t *testing.T) {
	gap := agent.PageGap
	agent.PageGap = time.Millisecond
	t.Cleanup(func() { agent.PageGap = gap })
}

// A run opens at most MaxOpensPerSite pages on one site: the next open there comes back unmade, with words to stop
// and say what was found, while another site, and a read of the rest of the page already open, still go.
func TestARunOpensAtMostItsPageBudgetOnASite(t *testing.T) {
	quickPages(t)
	log := &laneLog{}
	open := &laneTool{name: "browse_open_4vxj", log: log, result: tool.Result{Text: "page"}}
	read := &laneTool{name: "browse_read_4vxj", log: log, result: tool.Result{Text: "text"}}
	var replies []model.Reply
	one := func(b model.Block) model.Reply {
		return model.Reply{Blocks: []model.Block{b}, Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}}
	}
	for i := range agent.MaxOpensPerSite {
		replies = append(replies, one(browse(fmt.Sprintf("o%d", i), "browse_open_4vxj", fmt.Sprintf("https://www.shop.example/p/%d", i))))
	}
	last := fmt.Sprintf("https://shop.example/p/%d", agent.MaxOpensPerSite-1)
	replies = append(replies,
		one(browse("r1", "browse_read_4vxj", last)),                              // the rest of the page already open: no new page
		one(browse("o-past", "browse_open_4vxj", "https://shop.example/p/past")), // one page past the budget
		one(browse("o-other", "browse_open_4vxj", "https://other.example/")),     // another site
		say("Done."))
	m := &script{replies: replies}
	_, rec := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), newAgent(m, open, read), rec, nil, "Find the cheapest.", nil); err != nil {
		t.Fatal(err)
	}
	want := agent.MaxOpensPerSite + 2 // every open within the budget, the read of the same page, the other site
	if log.calls != want {
		t.Fatalf("calls made: %d, want %d (%v)", log.calls, want, log.order)
	}
	for _, u := range log.order {
		if u == "https://shop.example/p/past" {
			t.Fatal("a page past the budget was opened")
		}
	}
	// What the model read back for the page past the budget.
	var past model.Block
	for _, r := range m.reqs {
		msgs := r.Messages
		for _, b := range msgs[len(msgs)-1].Blocks {
			if b.CallID == "o-past" {
				past = b
			}
		}
	}
	if !past.IsError || past.Result != agent.AfterPageBudget {
		t.Fatalf("the page past the budget: %+v", past)
	}
}

// The pages that one turn opens count for the next of the same turn: the first takes the last place, and the second is left out.
func TestATurnsOwnPagesCountInItsBudget(t *testing.T) {
	quickPages(t)
	log := &laneLog{}
	open := &laneTool{name: "browse_open_4vxj", log: log, result: tool.Result{Text: "page"}}
	page := func(i int) model.Block {
		return browse(fmt.Sprintf("o%d", i), "browse_open_4vxj", fmt.Sprintf("https://shop.example/p/%d", i))
	}
	var replies []model.Reply
	for i := range agent.MaxOpensPerSite - 1 {
		replies = append(replies, model.Reply{Blocks: []model.Block{page(i)}, Stop: model.CallTools, Usage: model.Usage{InputTokens: 1000, OutputTokens: 100}})
	}
	m := &script{replies: append(replies, sideBySide(page(98), page(99)), say("Done."))}
	_, rec := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), newAgent(m, open), rec, nil, "Find the cheapest.", nil); err != nil {
		t.Fatal(err)
	}
	if log.calls != agent.MaxOpensPerSite || log.order[len(log.order)-1] != "https://shop.example/p/98" {
		t.Fatalf("%d pages were opened, want %d, the last one %q", log.calls, agent.MaxOpensPerSite, log.order[len(log.order)-1])
	}
}

// Pages on one site go at a person's pace: two opens there in one turn are at least PageGap apart; a busy answer
// opened nothing, so it neither counts nor starts the gap.
func TestASitesPagesGoAtAPersonsPace(t *testing.T) {
	gap := agent.PageGap
	agent.PageGap = 60 * time.Millisecond
	t.Cleanup(func() { agent.PageGap = gap })
	log := &laneLog{}
	open := &laneTool{name: "browse_open_4vxj", log: log, result: tool.Result{Text: "page"}}
	m := &script{replies: []model.Reply{
		sideBySide(browse("c1", "browse_open_4vxj", "https://shop.example/1"), browse("c2", "browse_open_4vxj", "https://shop.example/2")),
		say("Done."),
	}}
	_, rec := start(t, session.KindRun)
	began := time.Now()
	if _, _, err := agent.Run(context.Background(), newAgent(m, open), rec, nil, "Compare.", nil); err != nil {
		t.Fatal(err)
	}
	if log.calls != 2 || time.Since(began) < 60*time.Millisecond {
		t.Fatalf("two opens on one site took %s (%d calls)", time.Since(began), log.calls)
	}
}
