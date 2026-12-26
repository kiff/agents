package main

import (
	"encoding/json"
	"testing"

	"github.com/kiff/agents/tool/kiff"
)

// Every field KIFF gives of a pay goes on by the runtime's route, a new one too: what's read and then lost on the way is said
// to nobody.
func TestEachWordOfAPayIsPassedOn(t *testing.T) {
	full := kiff.Pay{Proposal: "op-1", Status: "done", Asked: true, Money: "captured", Ended: "fill", Paid: &kiff.Paid{Amount: 250, Scale: 2, Currency: "EUR", Shop: "Test Pens"}}
	given, _ := json.Marshal(full)
	var fields map[string]any
	if _ = json.Unmarshal(given, &fields); len(fields) != 6 {
		t.Fatalf("a pay has %d fields here; fill the new one above: %s", len(fields), given)
	}
	if passed, _ := json.Marshal(payOf(full)); string(passed) != string(given) {
		t.Fatalf("KIFF gave %s, passed on %s", given, passed)
	}
}
