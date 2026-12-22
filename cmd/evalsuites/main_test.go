package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kiff/agents/eval"
)

// -carried's line is the carried steps between bars, in the suites' order,
// "||" for none, and each one's run said on the side, never in the line.
func TestCarriedLineIsTheStepsBetweenBars(t *testing.T) {
	s, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	const (
		doors = "API doors, a request from another application"
		hands = "Hand-offs between tafs, a sender and a receiver"
		cards = "Chargebacks, two seeded runs"
	)
	runs := []eval.EarlierRun{{ID: 40, Steps: map[string]string{doors: "failure", hands: "success", cards: "success"}}}
	var why bytes.Buffer
	line := carriedLine(s, []string{eval.All}, runs, &why)
	// In the suites' order (Names: cards before the hand-offs).
	if want := "|" + cards + "|" + hands + "|"; line != want {
		t.Fatalf("line %q, want %q", line, want)
	}
	if !strings.Contains(why.String(), hands+": carried, passed in run 40") || strings.Contains(why.String(), doors) {
		t.Fatalf("why: %q", why.String())
	}
	if line := carriedLine(s, []string{"waits"}, runs, &why); line != "||" {
		t.Fatalf("nothing carried: %q", line)
	}
	if line := carriedLine(s, []string{eval.All}, nil, &why); line != "||" {
		t.Fatalf("no runs: %q", line)
	}
}
