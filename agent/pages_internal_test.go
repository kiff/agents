package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// Which calls open a page, and on which site: a browse_open always; a browse_read only of another address than its
// lane's last; www, the host's case and a fragment never make another page or site; any other tool opens none.
func TestWhichCallsOpenAPage(t *testing.T) {
	in := func(u string) json.RawMessage { return json.RawMessage(`{"url":"` + u + `"}`) }
	for _, c := range []struct {
		name, url, last, site string
		opens                 bool
	}{
		{"browse_open_4vxj", "https://www.Shop.example/a#top", "", "shop.example", true},
		{"browse_read_4vxj", "https://shop.example/a", "https://shop.example/a", "shop.example", false},
		{"browse_read_4vxj", "https://WWW.shop.example/a#x", "https://shop.example/a", "shop.example", false},
		{"browse_read_4vxj", "https://shop.example/b", "https://shop.example/a", "shop.example", true},
		{"get_charge", "https://shop.example/a", "", "", false},
		{"browse_open_4vxj", "not a url", "", "", false},
	} {
		site, _, opens := pageOf(c.name, in(c.url), c.last)
		if site != c.site || opens != c.opens {
			t.Errorf("%s %s (last %s): site %q opens %v", c.name, c.url, c.last, site, opens)
		}
	}
}

// A resumed run counts the pages it opened before from its own messages, so the budget holds across a pause: twenty
// opens in its history, and a twenty-first is refused back.
func TestAResumedRunKeepsItsPageCount(t *testing.T) {
	open := &budgetTool{name: "browse_open_4vxj"}
	byName := map[string]tool.Tool{open.name: open}
	var msgs []model.Message
	for i := range MaxOpensPerSite {
		id := fmt.Sprintf("o%d", i)
		input := json.RawMessage(fmt.Sprintf(`{"url":"https://shop.example/p/%d"}`, i))
		msgs = append(msgs,
			model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: id, Tool: open.name, Input: input}}},
			model.Message{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: id, Result: "page"}}})
	}
	s := Agent{}.stopIn(msgs, byName)
	if why := s.check(open, open.name, json.RawMessage(`{"url":"https://shop.example/next"}`)); why != AfterPageBudget {
		t.Fatalf("after twenty pages in its history: %q", why)
	}
	if why := s.check(open, open.name, json.RawMessage(`{"url":"https://other.example/"}`)); why != "" {
		t.Fatalf("another site: %q", why)
	}
	// A busy answer opened nothing: it doesn't count.
	b := newPageBudget()
	b.saw(open.name, json.RawMessage(`{"url":"https://shop.example/x"}`), pageSent(tool.Result{State: tool.StateBusy}), time.Now())
	if b.opens["shop.example"] != 0 {
		t.Fatal("a busy answer counted as a page")
	}
}

// A resumed run knows from its own messages that an answer came to it cut, and whether it was told to read on, so what it
// writes after its pause waits for the rest as before, and once.
func TestAResumedRunKnowsWhatWasCut(t *testing.T) {
	inbox, send := &budgetTool{name: "list_mails", reads: true}, &budgetTool{name: "send_mail"}
	byName := map[string]tool.Tool{inbox.name: inbox, send.name: send}
	turn := func(id, name, result string, isError bool) []model.Message {
		return []model.Message{
			{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: id, Tool: name, Input: json.RawMessage(`{}`)}}},
			{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: id, Result: result, IsError: isError}}}}
	}
	a := Agent{KeepSends: true, MaxToolResult: 256}
	next := func(msgs []model.Message) string {
		got := a.stopped(context.Background(), send, model.Block{CallID: "s", Tool: send.name}, a.stopIn(msgs, byName))
		if got == nil {
			return ""
		}
		return got.Result.Text
	}
	cut := turn("r1", inbox.name, capResult(strings.Repeat("a line of a mail. ", 40), 256), false)
	if got := next(cut); got != ReadOnFirst {
		t.Errorf("after a cut answer: %q", got)
	}
	if got := next(append(slices.Clone(cut), turn("s1", send.name, ReadOnFirst, true)...)); got != KeptText {
		t.Errorf("told already: %q", got)
	}
	if got := next(append(slices.Clone(cut), turn("r2", inbox.name, "the last two", false)...)); got != KeptText {
		t.Errorf("read on already: %q", got)
	}
	// A read that failed says nothing of what's left: the answer is still known as cut.
	if s := a.stopIn(append(slices.Clone(cut), turn("r2", inbox.name, "the app is down", true)...), byName); !s.cut[inbox.name] {
		t.Error("a failed read lifted it")
	}
}

type budgetTool struct {
	name  string
	reads bool
}

func (b *budgetTool) Spec() model.ToolSpec { return model.ToolSpec{Name: b.name} }
func (b *budgetTool) Access() tool.Access {
	if b.reads {
		return tool.Read
	}
	return tool.Write
}
func (b *budgetTool) Gateway() bool { return true }
func (b *budgetTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "page"}, nil
}
