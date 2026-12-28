package drafts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
	tooldrafts "github.com/kiff/agents/tool/drafts"
	"github.com/kiff/cloud/contract"
)

var home = contract.CardAddress{Name: "A. Martin", Line1: "1 rue de la Paix", PostalCode: "75002", City: "Paris", Country: "FR"}

// drafted submits card in ctx, and is the addresses its purchases reached KIFF with, and what the model read.
func drafted(t *testing.T, ctx context.Context, card string) ([]*contract.CardAddress, string) {
	t.Helper()
	var to []*contract.CardAddress
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got struct {
			Cards []contract.Card `json:"cards"`
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		for _, c := range got.Cards {
			for _, g := range c.Grants {
				if g.Purchase != nil {
					to = append(to, g.Purchase.DeliverTo)
				}
			}
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"id":"drf_1","agent_id":"agt_shop","status":"draft","version":"v1","claim_secret":"kiff_claim_s3cret"}`))
	}))
	defer srv.Close()
	m := memory.NewDrafts()
	r, err := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup").
		Call(ctx, json.RawMessage(`{"action":"submit","agent_id":"agt_shop","label":"Shop","cards":[`+card+`]}`))
	if err != nil || r.IsError {
		t.Fatalf("not submitted: %v %s", err, r.Text)
	}
	return to, r.Text
}

// A taf that buys knows where to deliver: the one address its person saved goes on the Card the model drafted with none.
// The model is told that it's there, and never reads it.
func TestAPurchaseIsDraftedWithTheSavedAddress(t *testing.T) {
	to, text := drafted(t, run.WithDeliverTo(context.Background(), home), run1Card)
	if len(to) != 1 || to[0] == nil || *to[0] != home {
		t.Fatalf("KIFF got %+v, want the saved address", to)
	}
	if !strings.Contains(text, "the address the owner saved") {
		t.Errorf("the model isn't told that an address is on the Card: %s", text)
	}
	for _, f := range []string{home.Name, home.Line1, home.PostalCode, home.City} {
		if strings.Contains(text, f) {
			t.Errorf("the model reads %q of the address: %s", f, text)
		}
	}
}

// An address the person named for this taf stands, whatever they saved.
func TestAnAddressThePersonNamedStands(t *testing.T) {
	office := contract.CardAddress{Line1: "2 avenue Foch", PostalCode: "75016", City: "Paris", Country: "FR"}
	named, _ := json.Marshal(office)
	card := strings.Replace(run1Card, `"purchase":{`, `"purchase":{"deliver_to":`+string(named)+`,`, 1)
	to, text := drafted(t, run.WithDeliverTo(context.Background(), home), card)
	if len(to) != 1 || to[0] == nil || *to[0] != office {
		t.Fatalf("KIFF got %+v, want the address named", to)
	}
	if strings.Contains(text, "saved in Settings") {
		t.Errorf("the model is told the saved address is on it: %s", text)
	}
}

// With no address at all, KIFF would refuse each purchase of a taf already signed: the model hears it at the draft, before
// anybody is asked to approve. A Card that buys nothing hears nothing of addresses.
func TestAPurchaseWithNoAddressIsSaidAtTheDraft(t *testing.T) {
	to, text := drafted(t, context.Background(), run1Card)
	if len(to) != 1 || to[0] != nil {
		t.Fatalf("KIFF got %+v, want no address", to)
	}
	if !strings.Contains(text, "no address is on the Card") || !strings.Contains(text, "ask the owner where it's delivered") {
		t.Errorf("the model isn't told: %s", text)
	}
	if _, text = drafted(t, run.WithDeliverTo(context.Background(), home), `{"id":"reads","subject":"agt_shop","domain":"gateway","grants":[{"action":"list_orders_vqdf"}],"aggregates":[]}`); strings.Contains(text, "address") {
		t.Errorf("a Card that buys nothing speaks of an address: %s", text)
	}
}

// A draft made from the notice names no address to KIFF, whose /complete takes it on the owner's own session. Where KIFF waits
// for one, the model hears which it is: the notice's own, the one they keep, or neither, and then it asks before any approval.
func TestANoticesPurchaseIsAskedWhereItGoes(t *testing.T) {
	const buys = `[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","ways":["card_on_page"],"categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"asks"}]}]`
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
