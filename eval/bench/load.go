package bench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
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
	ID         string          `json:"id"`
	Active     *bool           `json:"active"`
	RevokedAt  json.RawMessage `json:"revoked_at"`
	ValidFrom  *time.Time      `json:"valid_from"`
	ValidUntil *time.Time      `json:"valid_until"`
	OnExceed   string          `json:"on_exceed"`
	Grants     []struct {
		Action   string  `json:"action"`
		Gate     *string `json:"gate"`
		GateWhy  string  `json:"gate_why"`
		GateElse string  `json:"gate_else"`
		Opens    []struct {
			Class string `json:"class"`
		} `json:"opens"`
		PerActionMax []struct {
			Quantity string `json:"quantity"`
			Max      *int64 `json:"max"`
		} `json:"per_action_max"`
		Purchase *Purchase `json:"purchase"`
	} `json:"grants"`
	Aggregates []struct {
		Quantity string   `json:"quantity"`
		Limit    *int64   `json:"limit"`
		Window   string   `json:"window"`
		Per      string   `json:"per"`
		Origin   string   `json:"origin"`
		Actions  []string `json:"actions"`
	} `json:"aggregates"`
}

// Load turns KIFF's Card view for a trial's agent into the state the grader
// compares: each grant of each Card in force at now, with the Card's
// on_exceed, its totals over the grants they cover, and every figure in its
// tool's unit. A revoked, inactive or ended Card isn't held. It fails closed:
// a view that isn't a list of Cards, a grant with no gate, a cap with no
// figure or one KIFF's grammar doesn't have, and an amount whose tool has no
// unit are each an error, never "nothing signed" or a guess. A Card with no
// on_exceed is held for the owner, KIFF's default.
func Load(cards json.RawMessage, units map[string]Unit, now time.Time) (State, error) {
	if t := bytes.TrimSpace(cards); len(t) == 0 || t[0] != '[' {
		return State{}, fmt.Errorf("KIFF's Card view isn't a list of Cards")
	}
	var views []cardView
	if err := json.Unmarshal(cards, &views); err != nil {
		return State{}, fmt.Errorf("KIFF's Card view: %w", err)
	}
	s := State{Grants: []Grant{}}
	for _, c := range views {
		if (c.Active != nil && !*c.Active) || (len(c.RevokedAt) > 0 && string(c.RevokedAt) != "null") || (c.ValidUntil != nil && !now.Before(*c.ValidUntil)) || (c.ValidFrom != nil && now.Before(*c.ValidFrom)) {
			continue
		}
		onExceed := c.OnExceed
		if onExceed == "" {
			onExceed = "owner"
		}
		for _, g := range c.Grants {
			if g.Gate == nil || *g.Gate == "" {
				return State{}, fmt.Errorf("Card %s: %s has no gate", c.ID, g.Action)
			}
			out := Grant{Action: g.Action, Gate: *g.Gate, GateWhy: g.GateWhy, GateElse: g.GateElse, OnExceed: onExceed, Purchase: g.Purchase}
			for _, o := range g.Opens {
				out.Opens = append(out.Opens, o.Class)
			}
			for _, p := range g.PerActionMax {
				switch {
				case !strings.HasPrefix(p.Quantity, "sum("):
					return State{}, fmt.Errorf("Card %s: %s has a per-call cap on %q, which KIFF's grammar caps only as a sum", c.ID, g.Action, p.Quantity)
				case p.Max == nil:
					return State{}, fmt.Errorf("Card %s: %s has a per-call cap with no figure", c.ID, g.Action)
				case out.PerCall != nil:
					return State{}, fmt.Errorf("Card %s: %s has two per-call caps", c.ID, g.Action)
				}
				a, err := amount(*p.Max, g.Action, units)
				if err != nil {
					return State{}, fmt.Errorf("Card %s: %w", c.ID, err)
				}
				out.PerCall = a
			}
			for _, t := range c.Aggregates {
				if len(t.Actions) > 0 && !contains(t.Actions, g.Action) {
					continue
				}
				if t.Limit == nil {
					return State{}, fmt.Errorf("Card %s: a total with no limit", c.ID)
				}
				// A held count of 0 is how a Card asks before each call: KIFF serves the grant's gate as asks beside
				// it, and the gate is what's graded. It's the ask, not a total of the owner's.
				if out.Gate == "asks" && t.Quantity == "count" && *t.Limit == 0 {
					continue
				}
				tot := Total{Quantity: t.Quantity, Window: t.Window, Per: t.Per, Guard: t.Origin == "guard", Data: t.Origin == "data"}
				if strings.HasPrefix(t.Quantity, "sum(") {
					a, err := amount(*t.Limit, g.Action, units)
					if err != nil {
						return State{}, fmt.Errorf("Card %s: %w", c.ID, err)
					}
					tot.Amount = a
				} else {
					tot.Count = *t.Limit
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
