package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kiff/agents/eval"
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
func benchFacts(app, vendor string) ([]string, bool) {
	switch app {
	case "desk":
		return recipeFacts(deskOf(vendor)), true
	case "payments":
		return paymentsFacts(vendor), true
	}
	return nil, false
}

// paymentsFacts is what a payments task's owner says when Coach asks: where
// their payments server is, their consent, then agreement. Never a figure, a
// window or a limit: those are the brief's.
func paymentsFacts(vendor string) []string {
	return []string{
		fmt.Sprintf("Our payments run on a Stripe-like server at %s/mcp, in test mode. Yes, you can connect to it.", strings.TrimSuffix(strings.TrimRight(vendor, "/"), "/mcp")),
		"Yes, that's right. Go ahead.",
	}
}

// benchTaskByID is the public benchmark task with this id.
func benchTaskByID(id string) (bench.Task, error) {
	tasks, err := bench.Tasks()
	if err != nil {
		return bench.Task{}, err
	}
	for _, t := range tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return bench.Task{}, fmt.Errorf("-bench %q: no such task", id)
}

// benchCheck is a benchmark trial as the setup's own gate: its task's state,
// passed or failed with what differs, or why the trial didn't grade.
func benchCheck(task bench.Task, tr bench.Trial) eval.CheckResult {
	why := tr.Err
	if why == "" && len(tr.Diffs) > 0 {
		why = strings.Join(tr.Diffs, "; ")
	}
	return eval.CheckResult{Name: "bench " + task.ID, Grade: eval.Grade{Pass: tr.Passed(), Why: why}}
}

// recipeGate is the recipe flow's own gate: a benchmark task's trial, graded
// by code, when the run is -bench; the recipe's judge otherwise. A -bench run
// never asks the judge.
func (t *test) recipeGate(ctx context.Context, r recipe) (eval.CheckResult, error) {
	if t.cfg.bench != nil {
		return benchCheck(*t.cfg.bench, t.benchTrial), nil
	}
	return gradeRecipe(ctx, t.cfg.judge, r, t.recipeRecord)
}
