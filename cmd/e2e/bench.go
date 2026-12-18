package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/kiff/agents/eval/bench"
)

// benchTrial grades one benchmark trial (eval/bench) on what KIFF holds for
// the taf the setup made: its Cards as KIFF serves them (heldCards) and its
// connection's tools, each figure read in its tool's unit and scale. A tool
// with no unit or no scale gives none, so a figure on it fails the trial
// (bench.Load fails closed); a Card view that can't be read is the trial's
// error, never "nothing signed".
func benchTrial(task bench.Task, cards []map[string]any, tools []grantTool, now time.Time) bench.Trial {
	raw, err := json.Marshal(cards)
	if err != nil {
		return bench.Trial{Err: fmt.Sprintf("the Card view: %v", err)}
	}
	if cards == nil {
		raw = []byte("[]")
	}
	state, err := bench.Load(raw, unitsOf(tools), now)
	return bench.GradeTrial(task, state, err)
}

// unitsOf is each tool's amount unit, by the name the taf calls it (KIFF's
// action): only a tool that declares both its unit and its scale.
func unitsOf(tools []grantTool) map[string]bench.Unit {
	units := map[string]bench.Unit{}
	for _, t := range tools {
		if t.AmountUnit == "" || t.AmountScale == nil {
			continue
		}
		name := t.Name
		if name == "" {
			name = t.Tool
		}
		units[name] = bench.Unit{Currency: t.AmountUnit, Scale: *t.AmountScale}
	}
	return units
}

// benchFacts is what a benchmark task's owner answers when Coach asks in
// words: where their app is, and their consent, then agreement. Never a
// figure, a window or a limit: those are the brief's own words, said once,
// so a trial grades what the brief means, not what a fact added. Only the
// apps the harness connects by a flow of its own have facts; the others are
// "not measured" until they do.
func benchFacts(app, deskBase string) ([]string, bool) {
	switch app {
	case "desk":
		return recipeFacts(deskBase), true
	}
	return nil, false
}
