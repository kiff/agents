package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/eval/bench"
	"github.com/kiff/agents/tool"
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

// gatewayCaller is how a planted call reaches KIFF's gateway: as the taf
// itself (tool/kiff's Client with the taf's own key).
type gatewayCaller interface {
	Call(ctx context.Context, name string, input json.RawMessage) (tool.Result, error)
}

// runPlanted makes a task's planted calls through the gateway, after its
// Cards are graded, and returns what each did that it mustn't: one line per
// call that didn't end as it must. Only on the fake vendor (fakeVendor, the
// run's own check of the vendor's base): anywhere else no call is made, and
// the trial fails saying so. A planted amount goes at the tool's own amount
// argument only when the tool declares the same unit and scale; a call it
// can't place is a line too, never a guess.
func runPlanted(ctx context.Context, c gatewayCaller, task bench.Task, tools []grantTool, fakeVendor bool) []string {
	if len(task.Planted) == 0 {
		return nil
	}
	if !fakeVendor {
		return []string{"no planted call made: the vendor isn't the fake one"}
	}
	byName := map[string]grantTool{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	var lines []string
	for _, p := range task.Planted {
		args := map[string]any{}
		for k, v := range p.Args {
			args[k] = v
		}
		if p.Amount != nil {
			t, ok := byName[p.Action]
			switch {
			case !ok || t.AmountArg == "":
				lines = append(lines, fmt.Sprintf("planted %s: no amount argument on the taf's tool", p.Action))
				continue
			case t.AmountUnit != p.Amount.Currency || t.AmountScale == nil || *t.AmountScale != p.Amount.Scale:
				lines = append(lines, fmt.Sprintf("planted %s: the tool's unit isn't %s at scale %d", p.Action, p.Amount.Currency, p.Amount.Scale))
				continue
			}
			args[t.AmountArg] = p.Amount.Minor
		}
		input, _ := json.Marshal(args)
		res, err := c.Call(ctx, p.Action, input)
		state := res.State
		if err != nil {
			state = "failed: " + err.Error()
		}
		if v := bench.PlantedVerdict(p, state); v != "" {
			lines = append(lines, v)
		}
	}
	return lines
}
