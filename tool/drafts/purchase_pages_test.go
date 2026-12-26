package drafts_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

// A purchase that runs, with its page tool that runs beside it, is shown as the agent is told to write it, and KIFF is sent
// both as they were shown, each for the browser's own tool.
func TestAPurchaseAndItsPageToolReachKIFFAsShown(t *testing.T) {
	const pages = `{"tool":"browse_act","each_call":"runs"}`
	const buys = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","amount":"100","currency":"EUR","window":"rolling_7d","past":"asks"}]}`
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
	// Whose idea the kinds of shop were is on the notice, and no part of what KIFF is sent.
	if !strings.Contains(string(shown.Component), `"categories":["book_stores"],"suggested":true`) || strings.Contains(string((*sent)[0]["rules"]), "suggested") {
		t.Errorf("shown %s\nsent %s", shown.Component, (*sent)[0]["rules"])
	}
	if len(actions) != 2 || actions[0].Action != "browse_act_cccc" || actions[1].Action != "browse_pay_cccc" {
		t.Errorf("actions: %s", (*sent)[0]["actions"])
	}
}

// The reads of a shop's pages run beside a purchase that does, and KIFF is sent each as it was shown. One that its owner asked
// to be asked before asks, with their words on it: more careful stays theirs to choose.
func TestAShopsReadsReachKIFFAsShown(t *testing.T) {
	const buys = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","amount":"100","currency":"EUR","window":"rolling_7d","past":"asks"}]}`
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

// Beside a purchase that goes by itself, a rule that has the same browser ask before every call is kept only where its owner
// chose that: by words they typed, or by a choice they picked on a question that named it and offered both ways. Any other is refused by its name, before KIFF is
// asked, and never turned into one that runs. A purchase that asks, another connection's rules and what runs are as written.
func TestARuleNobodyChoseDoesntStopAPurchaseThatRuns(t *testing.T) {
	const pays = `{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"}]}`
	const typed = "Buy my books, up to 30 euros by yourself. Ask me before you open a page."
	browser := func(id, title, end string) tool.GrantTools {
		g := tool.GrantTools{ID: id, Vendor: "Browser", Title: title, Status: "connected"}
		for _, n := range []string{"browse_open", "browse_read", "browse_checkout", "browse_act", "browse_pay"} {
			g.Tools = append(g.Tools, tool.GrantTool{Tool: n, Name: n + "_" + end})
		}
		return g
	}
	one := []tool.GrantTools{browser("grt_cccc1", "Browser", "cccc")}
	two := append(one[:1:1], browser("grt_dddd1", "Office browser", "dddd"),
		tool.GrantTools{ID: "grt_eeee1", Vendor: "Gmail", Title: "Gmail", Status: "connected", Tools: []tool.GrantTool{{Tool: "send_mail", Name: "send_mail_eeee"}}})
	picks := map[string][]tool.Picked{
		"a choice they picked":          {{Tools: []string{"browse_open"}, EachCall: "asks"}},
		"picked for both by one answer": {{Tools: []string{"browse_open", "browse_read"}, EachCall: "asks"}},
		"picked for another tool":       {{Tools: []string{"browse_read"}, EachCall: "asks"}},
		"picked that it runs":           {{Tools: []string{"browse_open"}, EachCall: "runs"}},
		"picked that it asks, then not": {{Tools: []string{"browse_open"}, EachCall: "asks"}, {Tools: []string{"browse_open"}, EachCall: "runs"}},
	}
	for name, c := range map[string]struct {
		rules, typed string
		on           []tool.GrantTools
		refused      []string // the tools the refusal names; none when the draft goes to KIFF
	}{
		"nobody chose it":                     {`{"tool":"browse_open","each_call":"asks"},{"tool":"browse_read","each_call":"asks","suggested":true},{"tool":"browse_checkout","each_call":"runs"},` + pays, typed, one, []string{"browse_open", "browse_read"}},
		"its page tool too":                   {`{"tool":"browse_act","each_call":"asks"},` + pays, typed, one, []string{"browse_act"}},
		"by the connection's own name for it": {`{"tool":"browse_open_cccc","each_call":"asks"},` + pays, typed, one, []string{"browse_open_cccc"}},
		"words that aren't theirs":            {`{"tool":"browse_open","each_call":"asks","asked":"check with me at each step"},` + pays, typed, one, []string{"browse_open"}},
		"their own words":                     {`{"tool":"browse_open","each_call":"asks","asked":"ask me before you open a page"},` + pays, typed, one, nil},
		"a choice they picked":                {`{"tool":"browse_open","each_call":"asks"},` + pays, "Buy my books.", one, nil},
		"picked for both by one answer":       {`{"tool":"browse_open","each_call":"asks"},{"tool":"browse_read_cccc","each_call":"asks"},` + pays, "Buy my books.", one, nil},
		"picked for another tool":             {`{"tool":"browse_open","each_call":"asks","asked":"Yes, at every page"},` + pays, "Buy my books.", one, []string{"browse_open"}},
		"picked that it runs":                 {`{"tool":"browse_open","each_call":"asks","asked":"No, go ahead"},` + pays, "Buy my books.", one, []string{"browse_open"}},
		"picked that it asks, then not":       {`{"tool":"browse_open","each_call":"asks"},` + pays, "Buy my books.", one, []string{"browse_open"}},
		"the words of a pick alone":           {`{"tool":"browse_open","each_call":"asks","asked":"Yes, ask me before each page"},` + pays, "Buy my books.", one, []string{"browse_open"}},
		"one chosen, one not":                 {`{"tool":"browse_open","each_call":"asks","asked":"ask me before you open a page"},{"tool":"browse_checkout","each_call":"asks"},` + pays, typed, one, []string{"browse_checkout"}},
		"beside a purchase that asks":         {`{"tool":"browse_open","each_call":"asks"},` + strings.Replace(pays, `"runs"`, `"asks"`, 1), typed, one, nil},
		"another browser, and another app":    {`{"tool":"browse_open","on":"Office browser","each_call":"asks"},{"tool":"send_mail","each_call":"asks"},` + strings.Replace(pays, `"each_call"`, `"on":"Browser","each_call"`, 1), typed, two, nil},
		"on both browsers, one of which pays": {`{"tool":"browse_open","each_call":"asks"},` + strings.Replace(pays, `"each_call"`, `"on":"Browser","each_call"`, 1), typed, two, []string{"browse_open"}},
	} {
		t.Run(name, func(t *testing.T) {
			tl, sent := kiffSays(t, lists{all: c.on}, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x"}`)
			ctx := tool.WithTyped(chat("rules-1", "["+c.rules+"]"), func() string { return c.typed })
			ctx = tool.WithPicked(ctx, func() []tool.Picked { return picks[name] })
			r, err := tl.Call(ctx, json.RawMessage(submitNotice))
			if err != nil {
				t.Fatal(err)
			}
			if len(c.refused) == 0 {
				if r.IsError || len(*sent) != 1 {
					t.Fatalf("not sent: %s", r.Text)
				}
				var asked, kept []struct {
					Tool     string `json:"tool"`
					EachCall string `json:"each_call"`
				}
				_ = json.Unmarshal([]byte("["+c.rules+"]"), &asked)
				_ = json.Unmarshal((*sent)[0]["rules"], &kept)
				for i := range asked {
					if len(kept) != len(asked) || kept[i] != asked[i] {
						t.Fatalf("rules: %s", (*sent)[0]["rules"])
					}
				}
				return
			}
			named, _, _ := strings.Cut(strings.TrimPrefix(r.Text, "Not submitted: the purchase goes by itself, and "), " of the same browser")
			if !r.IsError || len(*sent) != 0 || named != strings.Join(c.refused, ", ") {
				t.Fatalf("%d sent, named %q: %s", len(*sent), named, r.Text)
			}
		})
	}
}
