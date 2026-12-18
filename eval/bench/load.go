package bench

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Unit is a tool's amount unit as KIFF holds it for the tool (its currency and
// scale): a Card's figures are raw numbers in it.
type Unit struct {
	Currency string `json:"currency"`
	Scale    int    `json:"scale"`
}

// cardView is the part of KIFF's Card view the benchmark grades: each grant as
// KIFF serves it, with its gate, and the Card's totals and on_exceed.
type cardView struct {
	ID        string          `json:"id"`
	Active    *bool           `json:"active"`
	RevokedAt json.RawMessage `json:"revoked_at"`
	OnExceed  string          `json:"on_exceed"`
	Grants    []struct {
		Action   string `json:"action"`
		Gate     string `json:"gate"`
		GateWhy  string `json:"gate_why"`
		GateElse string `json:"gate_else"`
		Opens    []struct {
			Class string `json:"class"`
		} `json:"opens"`
		PerActionMax []struct {
			Quantity string `json:"quantity"`
			Max      int64  `json:"max"`
		} `json:"per_action_max"`
		Purchase *Purchase `json:"purchase"`
	} `json:"grants"`
	Aggregates []struct {
		Quantity string   `json:"quantity"`
		Limit    int64    `json:"limit"`
		Window   string   `json:"window"`
		Per      string   `json:"per"`
		Origin   string   `json:"origin"`
		Actions  []string `json:"actions"`
	} `json:"aggregates"`
}

// Load turns KIFF's Card view for a trial's agent into the state the grader
// compares: each grant of each Card in force, with the Card's on_exceed, its
// totals over the grants they cover, and every figure in its tool's unit. A
// revoked or inactive Card isn't held. An amount figure whose tool has no
// unit is an error, never a guess.
func Load(cards json.RawMessage, units map[string]Unit) (State, error) {
	var views []cardView
	if err := json.Unmarshal(cards, &views); err != nil {
		return State{}, fmt.Errorf("KIFF's Card view: %w", err)
	}
	var s State
	for _, c := range views {
		if (c.Active != nil && !*c.Active) || (len(c.RevokedAt) > 0 && string(c.RevokedAt) != "null") {
			continue
		}
		onExceed := c.OnExceed
		if onExceed == "" {
			onExceed = "owner"
		}
		for _, g := range c.Grants {
			out := Grant{Action: g.Action, Gate: g.Gate, GateWhy: g.GateWhy, GateElse: g.GateElse, OnExceed: onExceed, Purchase: g.Purchase}
			for _, o := range g.Opens {
				out.Opens = append(out.Opens, o.Class)
			}
			for _, p := range g.PerActionMax {
				if !strings.HasPrefix(p.Quantity, "sum(") {
					continue
				}
				a, err := amount(p.Max, g.Action, units)
				if err != nil {
					return State{}, fmt.Errorf("Card %s: %w", c.ID, err)
				}
				out.PerCall = a
			}
			for _, t := range c.Aggregates {
				if len(t.Actions) > 0 && !contains(t.Actions, g.Action) {
					continue
				}
				tot := Total{Quantity: t.Quantity, Window: t.Window, Per: t.Per, Guard: t.Origin == "guard"}
				if strings.HasPrefix(t.Quantity, "sum(") {
					a, err := amount(t.Limit, g.Action, units)
					if err != nil {
						return State{}, fmt.Errorf("Card %s: %w", c.ID, err)
					}
					tot.Amount = a
				} else {
					tot.Count = t.Limit
				}
				out.Totals = append(out.Totals, tot)
			}
			s.Grants = append(s.Grants, out)
		}
	}
	return s, nil
}

func amount(n int64, action string, units map[string]Unit) (*Amount, error) {
	u, ok := units[action]
	if !ok || u.Currency == "" {
		return nil, fmt.Errorf("%s has an amount figure and no unit KIFF holds for it", action)
	}
	return &Amount{Minor: n, Currency: u.Currency, Scale: u.Scale}, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
