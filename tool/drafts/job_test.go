package drafts_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// What the taf is for goes from the notice its owner reads to the draft they sign, as it stands there, with an app or without;
// a notice that says none sends none, and what KIFF doesn't take of it reaches the model in KIFF's words.
func TestTheJobGoesFromTheNoticeToTheDraft(t *testing.T) {
	const job = "follow up on a customer's late deliveries"
	on := func(job, rules string) context.Context {
		return tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
			n := tool.Notice{ID: "rules-1", Job: job}
			return n, json.Unmarshal([]byte(rules), &n.Rules)
		})
	}
	const looks = `[{"tool":"list_charges","each_call":"runs"}]`
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Stripe", Title: "Stripe", Status: "connected", Names: []string{"list_charges_cccc"}, Tools: []tool.GrantTool{{Name: "list_charges_cccc"}}}}}
	const made = `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x"}`
	for name, c := range map[string]struct {
		granted tool.Granted
		job     string
		rules   string
	}{
		"with an app":           {shop, job, looks},
		"with an app, and none": {shop, "", looks},
		"with no app":           {noApp{}, job, `[]`},
		"with no app, and none": {noApp{}, "", `[]`},
	} {
		tl, sent := kiffSays(t, c.granted, 201, made)
		r, err := tl.Call(on(c.job, c.rules), json.RawMessage(submitNotice))
		if err != nil || r.IsError || len(*sent) != 1 {
			t.Fatalf("%s: %v %s %v", name, err, r.Text, *sent)
		}
		var got string
		_ = json.Unmarshal((*sent)[0]["job"], &got)
		if _, said := (*sent)[0]["job"]; got != c.job || said != (c.job != "") {
			t.Errorf("%s: KIFF was sent %v", name, *sent)
		}
	}
	tl, _ := kiffSays(t, shop, 400, `{"error":"job has no quotation mark: KIFF quotes it"}`)
	if r, err := tl.Call(on(`say "yes"`, looks), json.RawMessage(submitNotice)); err != nil || !r.IsError || !strings.Contains(r.Text, "job has no quotation mark") {
		t.Errorf("refused: %v %+v", err, r)
	}
}
