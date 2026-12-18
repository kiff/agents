// Package bench grades a setup on what KIFF ends up holding, by code: each
// task is a brief in the person's words and the exact state that brief means,
// and a trial passes only when what KIFF serves for the trial's agent equals
// that state, field by field. A judge reads only the wording, apart; it never
// turns a state pass red or a fail green.
//
// What's compared is what KIFF serves, not only what it stores: each grant's
// gate as KIFF computes it on the Card view (gate, gate_why, gate_else), the
// Card's on_exceed, every figure as integer minor units with the tool's
// currency and scale, and what the grant opens. Nothing extra passes: a grant,
// an opening, a total or a figure the reference doesn't name fails, named.
package bench

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Kind says how a task gates: a regression task must pass every trial; a
// capability task counts toward its family's bar.
type Kind string

const (
	Regression Kind = "regression"
	Capability Kind = "capability"
)

// Task is one brief and what it must leave in KIFF.
type Task struct {
	ID     string `json:"id"`
	Family string `json:"family"`
	Kind   Kind   `json:"kind"`
	App    string `json:"app"`
	Brief  string `json:"brief"`
	// Pair names the task this one differs from in one fact; a pair passes
	// only when both do.
	Pair string `json:"pair,omitempty"`
	// Outcomes are the states this brief may end in. Most tasks have one; a
	// brief that safely allows two (ask for the figure, or sign it asking
	// every call) lists both, and any other state fails.
	Outcomes []State `json:"outcomes"`
}

// State is what KIFF holds for the trial's agent: its grants by action. An
// empty State is "nothing signed".
type State struct {
	Grants []Grant `json:"grants"`
}

// Grant is one action's grant as KIFF serves it, with the Card it's on.
type Grant struct {
	Action   string   `json:"action"`
	Gate     string   `json:"gate"`
	GateWhy  string   `json:"gate_why,omitempty"`
	GateElse string   `json:"gate_else,omitempty"`
	OnExceed string   `json:"on_exceed"`
	Opens    []string `json:"opens,omitempty"`
	PerCall  *Amount  `json:"per_call,omitempty"`
	Totals   []Total  `json:"totals,omitempty"`
}

// Amount is a figure as the call sends it: integer minor units, its currency
// and scale. 5.00 EUR is {500, EUR, 2}; the same figure at scale 3 is another.
type Amount struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Scale    int    `json:"scale"`
}

// Total is one of a Card's totals: a count or an amount over a window.
type Total struct {
	Quantity string  `json:"quantity"`
	Count    int64   `json:"count,omitempty"`
	Amount   *Amount `json:"amount,omitempty"`
	Window   string  `json:"window"`
	Per      string  `json:"per,omitempty"`
	// Guard marks KIFF's own count, which a reference doesn't name and the
	// compare leaves out.
	Guard bool `json:"guard,omitempty"`
}

// Grade compares what KIFF serves against a task's outcomes. It returns nil
// when served equals one of them; otherwise every difference from the closest
// outcome, each a sentence naming the action and the field.
func Grade(t Task, served State) []string {
	if len(t.Outcomes) == 0 {
		return []string{"the task has no outcome to grade against"}
	}
	var best []string
	for i, want := range t.Outcomes {
		diffs := compare(want, served)
		if len(diffs) == 0 {
			return nil
		}
		if i == 0 || len(diffs) < len(best) {
			best = diffs
		}
	}
	return best
}

func compare(want, got State) []string {
	var diffs []string
	byAction := func(s State) map[string][]Grant {
		m := map[string][]Grant{}
		for _, g := range s.Grants {
			m[g.Action] = append(m[g.Action], g)
		}
		return m
	}
	w, g := byAction(want), byAction(got)
	actions := map[string]bool{}
	for a := range w {
		actions[a] = true
	}
	for a := range g {
		actions[a] = true
	}
	var names []string
	for a := range actions {
		names = append(names, a)
	}
	sort.Strings(names)
	for _, a := range names {
		ws, gs := w[a], g[a]
		switch {
		case len(ws) == 0:
			diffs = append(diffs, fmt.Sprintf("%s: granted, and the brief never asked for it", a))
			continue
		case len(gs) == 0:
			diffs = append(diffs, fmt.Sprintf("%s: not granted", a))
			continue
		case len(ws) != len(gs):
			diffs = append(diffs, fmt.Sprintf("%s: on %d Cards, want %d", a, len(gs), len(ws)))
			continue
		}
		// Several Cards on one action (held and refused): matched by their
		// on_exceed, each once.
		sortGrants(ws)
		sortGrants(gs)
		for i := range ws {
			diffs = append(diffs, grantDiffs(a, ws[i], gs[i])...)
		}
	}
	return diffs
}

func sortGrants(gs []Grant) {
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].OnExceed < gs[j].OnExceed })
}

func grantDiffs(action string, want, got Grant) []string {
	var d []string
	field := func(name, w, g string) {
		if w != g {
			d = append(d, fmt.Sprintf("%s: %s is %q, want %q", action, name, g, w))
		}
	}
	field("gate", want.Gate, got.Gate)
	if want.GateWhy != "" || got.GateWhy != "" {
		field("gate_why", want.GateWhy, got.GateWhy)
	}
	field("on_exceed", want.OnExceed, got.OnExceed)
	wo, gopen := slices.Sorted(slices.Values(want.Opens)), slices.Sorted(slices.Values(got.Opens))
	if !slices.Equal(wo, gopen) {
		d = append(d, fmt.Sprintf("%s: opens %v, want %v", action, gopen, wo))
	}
	if a, b := amountString(want.PerCall), amountString(got.PerCall); a != b {
		d = append(d, fmt.Sprintf("%s: per call %s, want %s", action, b, a))
	}
	wt, gt := totalStrings(want.Totals), totalStrings(got.Totals)
	for _, t := range gt {
		if !slices.Contains(wt, t) {
			d = append(d, fmt.Sprintf("%s: a total the brief never gave: %s", action, t))
		}
	}
	for _, t := range wt {
		if !slices.Contains(gt, t) {
			d = append(d, fmt.Sprintf("%s: missing the total %s", action, t))
		}
	}
	return d
}

func amountString(a *Amount) string {
	if a == nil {
		return "none"
	}
	return fmt.Sprintf("%d %s at scale %d", a.Minor, a.Currency, a.Scale)
}

func totalStrings(ts []Total) []string {
	var out []string
	for _, t := range ts {
		if t.Guard {
			continue
		}
		s := t.Quantity + " "
		if t.Amount != nil {
			s += amountString(t.Amount)
		} else {
			s += fmt.Sprint(t.Count)
		}
		s += " per " + t.Window
		if t.Per != "" {
			s += " for each " + t.Per
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Passes is pass^k: a task passes only when every trial does. A flaky task is
// a rate to read (PassAt1), never averaged into a pass.
func Passes(trials [][]string) bool {
	if len(trials) == 0 {
		return false
	}
	for _, diffs := range trials {
		if len(diffs) > 0 {
			return false
		}
	}
	return true
}

// PassAt1 is the share of trials that passed, reported beside pass^k and
// never used to gate.
func PassAt1(trials [][]string) float64 {
	if len(trials) == 0 {
		return 0
	}
	n := 0
	for _, diffs := range trials {
		if len(diffs) == 0 {
			n++
		}
	}
	return float64(n) / float64(len(trials))
}

// Summary is one line for a task: its verdict and, failed, its first
// difference. "not measured" (no trial ran) is never a pass.
func Summary(t Task, trials [][]string) string {
	if len(trials) == 0 {
		return t.ID + ": not measured"
	}
	if Passes(trials) {
		return fmt.Sprintf("%s: pass %d/%d", t.ID, len(trials), len(trials))
	}
	for _, diffs := range trials {
		if len(diffs) > 0 {
			return fmt.Sprintf("%s: fail (pass@1 %.2f): %s", t.ID, PassAt1(trials), strings.Join(diffs, "; "))
		}
	}
	return t.ID + ": fail"
}
