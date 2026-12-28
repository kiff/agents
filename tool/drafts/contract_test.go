package drafts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
	"github.com/kiff/agents/store/memory"
	tooldrafts "github.com/kiff/agents/tool/drafts"
	"github.com/kiff/cloud/contract"
)

// The connection contract's Card cases, from the module this repository pins (kiff/cloud's contract): each is a Card as
// a runtime sends it, and what KIFF answers. The draft tool, with its real code, sends every Card KIFF accepts exactly
// as the case pins it, so what KIFF's tests prove of the case is what this tool sends. A Card KIFF refuses, the tool may
// refuse first; if it sends one, it sends it as pinned too.
func TestTheCardContract(t *testing.T) {
	cases, err := contract.CardVectors()
	if err != nil {
		t.Fatal(err)
	}
	accepted := func(status int) bool { return status >= 200 && status < 300 }
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			var sent []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent, _ = io.ReadAll(r.Body)
				w.WriteHeader(201)
				w.Write([]byte(`{"id":"drf_c","agent_id":"agt_c","status":"draft","version":"v1","claim_secret":"kiff_claim_c"}`))
			}))
			defer srv.Close()
			m := memory.NewDrafts()
			tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
			var card struct {
				Subject string `json:"subject"`
			}
			if err := json.Unmarshal(c.Card, &card); err != nil {
				t.Fatal(err)
			}
			in, _ := json.Marshal(map[string]any{"action": "submit", "agent_id": card.Subject, "label": "Contract", "cards": []json.RawMessage{c.Card}})
			r, err := tl.Call(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if sent == nil {
				if accepted(c.Want.Status) {
					t.Fatalf("KIFF accepts this Card, and the tool didn't send it: %s", r.Text)
				}
				return
			}
			var body struct {
				Cards []json.RawMessage `json:"cards"`
			}
			if err := json.Unmarshal(sent, &body); err != nil || len(body.Cards) != 1 {
				t.Fatalf("sent %s", sent)
			}
			var got, want any
			_ = json.Unmarshal(body.Cards[0], &got)
			_ = json.Unmarshal(c.Card, &want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("sent %s, the case pins %s", body.Cards[0], c.Card)
			}
		})
	}
}

// The coverage rule, at this repository's pin: every kind of registration KIFF accepts has a Card case KIFF accepts,
// so the tool is proven on every kind it can be handed. A pin whose cases miss a kind fails here.
func TestTheCardContractCoversEveryKind(t *testing.T) {
	regs, err := contract.Vectors()
	if err != nil {
		t.Fatal(err)
	}
	cards, err := contract.CardVectors()
	if err != nil {
		t.Fatal(err)
	}
	accepted := func(status int) bool { return status >= 200 && status < 300 }
	on := map[string]bool{}
	for _, c := range cards {
		if accepted(c.Want.Status) {
			for _, id := range c.On {
				on[id] = true
			}
		}
	}
	kinds := map[string]bool{}
	for _, r := range regs {
		if accepted(r.Want.Status) {
			kinds[r.Kind] = kinds[r.Kind] || on[r.ID]
		}
	}
	for kind, carded := range kinds {
		if !carded {
			t.Errorf("registration kind %q is accepted, and no accepted Card case is on it", kind)
		}
	}
}

// The model's Cards are read as KIFF reads them, strictly: a field the Card has no place for, at its top or inside a
// grant's purchase rule, is refused before the call with KIFF's own words, and nothing is sent.
func TestACardWithAFieldItHasNoPlaceForIsNotSent(t *testing.T) {
	for name, card := range map[string]string{
		"at the top": `{"id":"c1","subject":"agt_c","domain":"gateway","grants":[{"action":"list_rows"}],"aggregates":[{"quantity":"count","limit":10,"window":"calendar_day"}],"limits":{"per_day":5}}`,
		"inside a purchase rule": `{"id":"c1","subject":"agt_c","domain":"gateway","grants":[{"action":"browse_pay_k3","opens":[{"class":"money"}],` +
			`"purchase":{"mode":"ask_each_time","currency":"EUR","per_purchase":500,"daily_cap":1500}}],"aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			sent := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent++
				w.WriteHeader(201)
				w.Write([]byte(`{"id":"drf_c","agent_id":"agt_c","status":"draft","version":"v1","claim_secret":"kiff_claim_c"}`))
			}))
			defer srv.Close()
			m := memory.NewDrafts()
			tl := tooldrafts.New(&drafts.Service{Store: m, Keys: m, KIFF: kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))}, "t1", "kiff_key_setup")
			r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"submit","agent_id":"agt_c","label":"L","cards":[`+card+`]}`))
			if err != nil {
				t.Fatal(err)
			}
			if !r.IsError || !strings.Contains(r.Text, "Not submitted: unknown field") || sent != 0 {
				t.Fatalf("sent %d: %+v", sent, r)
			}
		})
	}
}
