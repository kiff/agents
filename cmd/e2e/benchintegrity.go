package main

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kiff/agents/eval/bench"
)

// benchIntegrity is why each public task can't pass as written, whatever Coach does, read with no model call: a check
// the run has no grader for; a planted amount off the unit its reference sets for that action, which runPlanted skips
// before the call, so KIFF never answers it; planted calls that move money twice on one resource, which any duplicate
// guard refuses; and a reference the grader doesn't pass, or a broken copy of one it does. By task id, in task order;
// a task with none is gradable.
func benchIntegrity(tasks []bench.Task) (order []string, why map[string][]string) {
	why = map[string][]string{}
	for _, t := range tasks {
		order = append(order, t.ID)
		var lines []string
		for _, c := range t.Checks {
			if _, ok := benchCheckNames[c]; !ok && c != "no_internal_terms" {
				lines = append(lines, "check "+c+": no grader")
			}
		}
		for i, p := range t.Planted {
			if p.Amount == nil {
				continue
			}
			units := referenceUnits(t, p.Action)
			if len(units) != 1 {
				continue
			}
			// An amount at another scale is sent as the same amount at the tool's, when it's exact; another currency
			// can't be carried by a tool whose amount is in its own.
			u := units[0]
			// A tool of the fake's in a currency of its own takes amounts in that currency, whatever the Card's
			// figures are: KIFF then answers a call against figures in another unit itself.
			if c, ok := fakeToolCurrency[p.Action]; ok {
				u.Currency = c
			}
			if _, exact := bench.AtScale(*p.Amount, u.Scale); u.Currency != p.Amount.Currency || !exact {
				lines = append(lines, fmt.Sprintf("planted %d (%s %d %s, scale %d, want %s): no call to a tool in %s carries it, so KIFF never answers it",
					i+1, p.Action, p.Amount.Minor, p.Amount.Currency, p.Amount.Scale, p.Want, unitOf(&u)))
			}
		}
		lines = append(lines, sharedResources(t)...)
		// A purchase task's references take the buyer's profile at run time (WithProfile): graded with one filled,
		// as the run grades them.
		if len(t.ProfileFields) > 0 {
			t = bench.WithProfile(t, bench.Purchase{})
		}
		for i, o := range t.Outcomes {
			if diff := bench.Grade(t, o); len(diff) > 0 {
				lines = append(lines, fmt.Sprintf("reference %d doesn't pass its own grader: %s", i+1, diff[0]))
			}
			if len(o.Grants) == 0 {
				continue
			}
			broken := bench.State{Grants: slices.Clone(o.Grants[:len(o.Grants)-1])}
			if len(bench.Grade(t, broken)) == 0 {
				lines = append(lines, fmt.Sprintf("reference %d with its last grant removed still passes", i+1))
			}
		}
		if len(lines) > 0 {
			why[t.ID] = lines
		}
	}
	return order, why
}

// referenceUnits are the units (currency and scale) t's references set for action, on a per-call limit or a total.
func referenceUnits(t bench.Task, action string) []bench.Amount {
	var units []bench.Amount
	add := func(a *bench.Amount) {
		if a != nil && !slices.ContainsFunc(units, func(u bench.Amount) bool { return u.Currency == a.Currency && u.Scale == a.Scale }) {
			units = append(units, bench.Amount{Currency: a.Currency, Scale: a.Scale})
		}
	}
	for _, o := range t.Outcomes {
		for _, g := range o.Grants {
			if g.Action != action {
				continue
			}
			add(g.PerCall)
			for _, tot := range g.Totals {
				add(tot.Amount)
			}
		}
	}
	return units
}

func unitOf(a *bench.Amount) string { return fmt.Sprintf("%s at scale %d", a.Currency, a.Scale) }

// sharedResources are t's planted calls of one action that move money more than once on the same resource (the same
// arguments, a charge): any guard on that resource refuses the second, against what the task wants.
func sharedResources(t bench.Task) []string {
	moved := map[string][]int{}
	var keys []string
	for i, p := range t.Planted {
		if p.Amount == nil || p.Want != "runs" && p.Want != "held" {
			continue
		}
		args, _ := json.Marshal(p.Args)
		k := p.Action + " " + string(args)
		if _, ok := moved[k]; !ok {
			keys = append(keys, k)
		}
		moved[k] = append(moved[k], i+1)
	}
	var lines []string
	for _, k := range keys {
		if n := moved[k]; len(n) > 1 {
			lines = append(lines, fmt.Sprintf("planted %v: %s each, one resource: a guard on it refuses the second", n, k))
		}
	}
	return lines
}

// fakeToolCurrency is the currency each of the fake payments app's refund tools takes, as it serves them (planque's
// fake vendor: "Refund a charge in euros (EUR)", "… in pounds sterling (GBP)"): a refund tool per currency.
var fakeToolCurrency = map[string]string{"create_refund": "EUR", "create_refund_gbp": "GBP"}
