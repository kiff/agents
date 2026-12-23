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
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/store/memory"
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
	r, err := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, nil)}, "t1", "kiff_key_setup").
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
