package agent

import (
	"context"
	"encoding/json"
	"fmt"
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

type budgetTool struct{ name string }

func (b *budgetTool) Spec() model.ToolSpec { return model.ToolSpec{Name: b.name} }
func (b *budgetTool) Access() tool.Access  { return tool.Write }
func (b *budgetTool) Gateway() bool        { return true }
func (b *budgetTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "page"}, nil
}
