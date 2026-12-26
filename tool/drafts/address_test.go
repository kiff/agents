package drafts_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/cloud/contract"
)

var home = contract.CardAddress{Name: "A. Martin", Line1: "1 rue de la Paix", PostalCode: "75002", City: "Paris", Country: "FR"}

// A draft made from the notice names no address to KIFF, whose /complete takes it on the owner's own session. Where KIFF waits
// for one, the model hears which it is: the notice's own, the one they keep, or neither, and then it asks before any approval.
func TestANoticesPurchaseIsAskedWhereItGoes(t *testing.T) {
	const buys = `[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["book_stores"]},"limits":[{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"asks"}]}]`
	shop := lists{all: []tool.GrantTools{{ID: "grt_cccc1", Vendor: "Browser", Title: "Browser", Status: "connected", Names: []string{"browse_pay_cccc"}, Tools: []tool.GrantTool{{Name: "browse_pay_cccc"}}}}}
	const nobody, asks, kept, next = "Nobody has said where", `Then show notice "rules-1" again`, "the address the owner saved", "approval {"
	for name, c := range map[string]struct {
		missing, holds string
		named, saved   bool
		says, not      []string
	}{
		"nobody said":                      {`["suggested","deliver_to"]`, "runs", false, false, []string{nobody, asks, "needn't save it"}, []string{next, kept}},
		"nobody said, and KIFF asks":       {`["suggested","deliver_to"]`, "asks", false, false, []string{nobody, asks, "asks the owner before every call of these, though the notice says that they run:\n- browse_pay on "}, []string{next, kept}},
		"said on the notice":               {`["suggested","deliver_to"]`, "runs", true, false, []string{next}, []string{nobody, kept}},
		"said, with another kept":          {`["suggested","deliver_to"]`, "runs", true, true, []string{next}, []string{nobody, kept}},
		"the one they keep":                {`["suggested","deliver_to"]`, "runs", false, true, []string{next, kept}, []string{nobody}},
		"a taf at work, on its Card's":     {`["suggested"]`, "runs", false, false, []string{next}, []string{nobody, kept}},
		"a taf at work, with another kept": {`["suggested"]`, "runs", false, true, []string{next}, []string{nobody, kept}},
		"a KIFF that says nothing":         {`null`, "runs", false, false, []string{next}, []string{nobody, kept}},
	} {
		tl, sent := kiffSays(t, shop, 201, `{"id":"drf_1","agent_id":"refunds","status":"draft","claim_secret":"kiff_claim_x","missing":`+c.missing+`,"holds":[{"action":"browse_pay_cccc","each_call":"`+c.holds+`"}]}`)
		ctx := tool.WithNotice(context.Background(), func(context.Context) (tool.Notice, error) {
			n := tool.Notice{ID: "rules-1", Delivers: c.named}
			return n, json.Unmarshal([]byte(buys), &n.Rules)
		})
		if c.saved {
			ctx = run.WithDeliverTo(ctx, home)
		}
		r, err := tl.Call(ctx, json.RawMessage(submitNotice))
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %s", name, err, r.Text)
		}
		for _, s := range c.says {
			if !strings.Contains(r.Text, s) {
				t.Errorf("%s: doesn't say %q: %s", name, s, r.Text)
			}
		}
		for _, s := range append(c.not, home.Line1, `"missing"`) {
			if strings.Contains(r.Text, s) {
				t.Errorf("%s: says %q: %s", name, s, r.Text)
			}
		}
		if len(*sent) != 1 || strings.Contains(string((*sent)[0]["rules"]), "deliver_to") || (*sent)[0]["deliver_to"] != nil {
			t.Errorf("%s: KIFF was sent %v", name, *sent)
		}
	}
}
