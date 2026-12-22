package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestTheThreadIsReadAsTheAppReadsIt(t *testing.T) {
	th, err := threadOf([]byte(`{"working":{"session":"s1","run":"run1"},"components":[
	  {"session":"s1","run":"r1","component":{"type":"approval","id":"a1","grant":"g1","draft":"d1","tools":["pipedrive_list_persons"],"signs":{"card":true}}},
	  {"session":"s1","run":"r1","component":{"type":"confirm","id":"c1","agrees":"n1","options":[{"value":"yes","label":"Yes"}]},"answer":{"answer":"yes"}},
	  {"session":"s1","component":"not a card"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !th.Working || len(th.Cards) != 2 {
		t.Fatalf("working %v, cards %d", th.Working, len(th.Cards))
	}
	a, c := th.Cards[0], th.Cards[1]
	if a.Card.Grant != "g1" || a.Card.Draft != "d1" || len(a.Tools) != 1 || a.Signs == nil || !*a.Signs || a.Answered {
		t.Fatalf("approval %+v", a)
	}
	if !c.Answered || c.Card.Agrees != "n1" || c.Signs != nil {
		t.Fatalf("confirm %+v", c)
	}
	idle, _ := threadOf([]byte(`{"working":null,"components":[]}`))
	if idle.Working {
		t.Fatal("a chat with no run at work reads as working")
	}
}

func TestTheCapReadsTheChatsOwnCostInDollars(t *testing.T) {
	th, err := threadOf([]byte(`{"working":null,"usage":{"turns":3,"tokens_in":9000,"cost_micro_usd":1250000},"components":[]}`))
	if err != nil || th.Spent != 1_250_000 {
		t.Fatalf("spent %d (%v); want US$1.25 from usage.cost_micro_usd", th.Spent, err)
	}
}

// testdata/coach-conversation.json is kiff/tafs' contracts/coach-conversation.json
// as it is there: a chat its own tests write from what it serves, never by hand.
func TestAChatIsReadAsTafsCloudServesIt(t *testing.T) {
	b, err := os.ReadFile("testdata/coach-conversation.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Answer json.RawMessage `json:"answer"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	th, err := threadOf(c.Answer)
	if err != nil {
		t.Fatal(err)
	}
	if !th.Working || th.Spent != 1 || th.Refused != 1 || len(th.Said) != 4 || len(th.Cards) != 3 {
		t.Fatalf("read %+v", th)
	}
	if th.Said[0].From != "owner" || th.Said[3].Text != "Refunds is set up." {
		t.Fatalf("said %+v", th.Said)
	}
	for i, kind := range []string{"questions", "approval", "result"} {
		if th.Cards[i].Card.Type != kind || !th.Cards[i].Answered || th.Cards[i].Session != "sess1" {
			t.Fatalf("card %d: %+v", i, th.Cards[i])
		}
	}
}
