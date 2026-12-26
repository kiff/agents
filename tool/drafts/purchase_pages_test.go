package drafts_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// A purchase that runs, with its page tool that runs beside it, is shown as the agent is told to write it, and KIFF is sent
// both as they were shown, each for the browser's own tool.
func TestAPurchaseAndItsPageToolReachKIFFAsShown(t *testing.T) {
	const pages = `{"tool":"browse_act","each_call":"runs"}`
	const buys = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["book_stores"]},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","amount":"100","currency":"EUR","window":"rolling_7d","past":"asks"}]}`
	shown, err := show.New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","text":"It buys books.","rules":[`+pages+`,`+buys+`]}`))
	if err != nil || shown.IsError {
		t.Fatalf("shown: %v %s", err, shown.Text)
	}
	var card struct{ Rules []json.RawMessage }
	if err := json.Unmarshal(shown.Component, &card); err != nil || len(card.Rules) != 2 {
		t.Fatalf("%v %s", err, shown.Component)
	}
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected", Names: []string{"browse_act_cccc", "browse_pay_cccc"},
		Tools: []tool.GrantTool{{Tool: "browse_act", Name: "browse_act_cccc"}, {Tool: "browse_pay", Name: "browse_pay_cccc"}}}}}
	tl, sent := kiffSays(t, shop, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x"}`)
	ctx := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		return tool.Notice{ID: "rules-1", Rules: card.Rules}, nil
	})
	if r, err := tl.Call(ctx, json.RawMessage(submitNotice)); err != nil || r.IsError || len(*sent) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	var rules []struct {
		Tool     string `json:"tool"`
		EachCall string `json:"each_call"`
		Limits   []any  `json:"limits"`
	}
	var actions []struct{ Tool, Action string }
	_ = json.Unmarshal((*sent)[0]["rules"], &rules)
	_ = json.Unmarshal((*sent)[0]["actions"], &actions)
	if len(rules) != 2 || rules[0].Tool != "browse_act" || rules[0].EachCall != "runs" || len(rules[0].Limits) != 0 || rules[1].EachCall != "runs" || len(rules[1].Limits) != 2 {
		t.Errorf("rules: %s", (*sent)[0]["rules"])
	}
	if len(actions) != 2 || actions[0].Action != "browse_act_cccc" || actions[1].Action != "browse_pay_cccc" {
		t.Errorf("actions: %s", (*sent)[0]["actions"])
	}
}

// The reads of a shop's pages run beside a purchase that does, and KIFF is sent each as it was shown. One that its owner asked
// to be asked before asks, with their words on it: more careful stays theirs to choose.
func TestAShopsReadsReachKIFFAsShown(t *testing.T) {
	const buys = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"]},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","amount":"100","currency":"EUR","window":"rolling_7d","past":"asks"}]}`
	const reads = `{"tool":"browse_open","each_call":"runs"},{"tool":"browse_checkout","each_call":"asks","asked":"ask me before the checkout"}`
	shown, err := show.New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","text":"It buys books.","rules":[`+reads+`,`+buys+`]}`))
	if err != nil || shown.IsError {
		t.Fatalf("shown: %v %s", err, shown.Text)
	}
	var card struct{ Rules []json.RawMessage }
	if err := json.Unmarshal(shown.Component, &card); err != nil || len(card.Rules) != 3 {
		t.Fatalf("%v %s", err, shown.Component)
	}
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected", Names: []string{"browse_open_cccc", "browse_checkout_cccc", "browse_pay_cccc"},
		Tools: []tool.GrantTool{{Tool: "browse_open", Name: "browse_open_cccc"}, {Tool: "browse_checkout", Name: "browse_checkout_cccc"}, {Tool: "browse_pay", Name: "browse_pay_cccc"}}}}}
	tl, sent := kiffSays(t, shop, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x"}`)
	ctx := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
		return tool.Notice{ID: "rules-1", Rules: card.Rules}, nil
	})
	if r, err := tl.Call(ctx, json.RawMessage(submitNotice)); err != nil || r.IsError || len(*sent) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	var rules []struct {
		Tool     string `json:"tool"`
		EachCall string `json:"each_call"`
	}
	_ = json.Unmarshal((*sent)[0]["rules"], &rules)
	if len(rules) != 3 || rules[0].EachCall != "runs" || rules[1].EachCall != "asks" || rules[2].EachCall != "runs" {
		t.Errorf("rules: %s", (*sent)[0]["rules"])
	}
}
