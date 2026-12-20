package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/kiff/agents/eval/bench"
)

// The benchmark's replay (PM 7890954163, owner d-2026-12-20-owner-06-contract-tests applied to every task): each
// task's reference Cards are placed on the test stack with no Coach turn, through the same path a person's setup
// takes (the -proof path: connect, draft with a chat that quotes the brief, tafs cloud's check, the phone's approval,
// KIFF's confirm), read back as KIFF serves them, and its planted calls fired. A task that fails there can never pass
// with Coach. This file is the part with no network: the reference's grants as a draft's Cards.

// referenceCards are a reference state's grants as the Cards a draft submits for agent: one Card for each set of
// grants that share what a Card holds (its on_exceed and its totals), so a total the reference names on a grant is
// that grant's Card's own, and two grants of one action on two Cards (a per-call cap that comes home, a day total
// that refuses) stay two Cards. argOf names each action's amount argument, which a sum is over; an action with a
// figure and no amount argument is an error, never a guess. A grant that asks, with no money opened and no total,
// gets a count of 0 on its own Card that comes home: KIFF's way to ask before each call, which would hold every
// other grant on the same Card too. Whether KIFF serves each grant's gate as the reference says is for the read
// back (bench.Load against the outcome) to say, not this mapping.
func referenceCards(agent string, s bench.State, argOf func(action string) string) ([]map[string]any, error) {
	type card struct {
		key        string
		onExceed   string
		grants     []map[string]any
		aggregates []map[string]any
	}
	var cards []*card
	for _, g := range s.Grants {
		if g.OnExceed != "owner" && g.OnExceed != "refuse" {
			return nil, fmt.Errorf("%s: on_exceed %q is neither owner nor refuse", g.Action, g.OnExceed)
		}
		grant := map[string]any{"action": g.Action}
		if len(g.Opens) > 0 {
			opens := make([]map[string]any, len(g.Opens))
			for i, o := range g.Opens {
				opens[i] = map[string]any{"class": o}
			}
			grant["opens"] = opens
		}
		if g.PerCall != nil {
			arg := argOf(g.Action)
			if arg == "" {
				return nil, fmt.Errorf("%s has a per-call figure and no amount argument", g.Action)
			}
			grant["per_action_max"] = []map[string]any{{"quantity": "sum(" + arg + ")", "max": g.PerCall.Minor}}
		}
		if g.Purchase != nil {
			grant["purchase"] = g.Purchase
		}
		var aggs []map[string]any
		for _, t := range g.Totals {
			a := map[string]any{"window": t.Window}
			if t.Per != "" {
				a["per"] = t.Per
			}
			switch {
			case t.Quantity == "count":
				a["quantity"], a["limit"] = "count", t.Count
			case t.Amount != nil:
				arg := argOf(g.Action)
				if arg == "" {
					return nil, fmt.Errorf("%s has a total of an amount and no amount argument", g.Action)
				}
				a["quantity"], a["limit"] = "sum("+arg+")", t.Amount.Minor
			default:
				return nil, fmt.Errorf("%s: a total of %q with no figure", g.Action, t.Quantity)
			}
			aggs = append(aggs, a)
		}
		ownCount := g.Gate == "asks" && !slices.Contains(g.Opens, "money") && len(g.Totals) == 0 && g.Purchase == nil
		if ownCount {
			aggs = append(aggs, map[string]any{"quantity": "count", "limit": int64(0), "window": "lifetime"})
		}
		k, _ := json.Marshal(aggs)
		key := g.OnExceed + "|" + string(k)
		if ownCount {
			key += "|" + g.Action // its count of 0 would hold any grant beside it
		}
		i := slices.IndexFunc(cards, func(c *card) bool { return c.key == key })
		if i < 0 {
			cards = append(cards, &card{key: key, onExceed: g.OnExceed, aggregates: aggs})
			i = len(cards) - 1
		}
		cards[i].grants = append(cards[i].grants, grant)
	}
	out := make([]map[string]any, len(cards))
	for i, c := range cards {
		m := map[string]any{
			"id": agent + "-ref-" + strconv.Itoa(i+1), "subject": agent, "domain": "gateway",
			"on_exceed": c.onExceed, "grants": c.grants,
		}
		if len(c.aggregates) > 0 {
			m["aggregates"] = c.aggregates
		}
		out[i] = m
	}
	return out, nil
}
