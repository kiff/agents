package testaccount

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// SoloTiersShown reads whether KIFF sells Solo's heavier tiers now, as the apps read it: GET /v1/me/usage's
// store.plans lists Solo Plus and Solo Max only while KIFF's solo_tiers switch is on (an account already on one also
// sees its own row, never both). ok is false when the answer carries no plans to read.
func SoloTiersShown(ctx context.Context, kiffc *Client) (on bool, ids []string, ok bool, err error) {
	u, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/usage", nil)
	if err != nil || u.Err() != nil {
		return false, nil, false, fmt.Errorf("reading the account's usage: %v %v", err, u.Err())
	}
	store, _ := u.Body["store"].(map[string]any)
	plans, _ := store["plans"].([]any)
	for _, p := range plans {
		if m, _ := p.(map[string]any); m != nil {
			if id, _ := m["id"].(string); id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return false, nil, false, nil
	}
	return slices.Contains(ids, "plus") && slices.Contains(ids, "max"), ids, true, nil
}

// CheckSoloTiers holds the tiers KIFF sells to what the run expects (E2E_SOLO_TIERS: "on" or "off"), so the day the
// switch flips is checked by the next run, and a switch flipped by mistake fails one. Unset, it only says what it
// read. A test key never pays (KIFF refuses its checkout), so this reads what KIFF offers, never a purchase.
func CheckSoloTiers(ctx context.Context, kiffc *Client, expect string, say func(string, ...any)) error {
	on, ids, ok, err := SoloTiersShown(ctx, kiffc)
	if err != nil {
		return err
	}
	if !ok {
		if expect != "" {
			return fmt.Errorf("Solo's tiers: KIFF's usage lists no plans, so E2E_SOLO_TIERS=%s can't be checked", expect)
		}
		say("Solo's tiers: KIFF's usage lists no plans")
		return nil
	}
	state := map[bool]string{true: "on", false: "off"}[on]
	switch expect {
	case "":
		say("Solo's tiers: %s (store.plans %v; E2E_SOLO_TIERS unset, so not checked)", state, ids)
		return nil
	case "on", "off":
		if state != expect {
			return fmt.Errorf("Solo's tiers are %s at KIFF (store.plans %v), and E2E_SOLO_TIERS says %s: the solo_tiers switch and the release list disagree", state, ids, expect)
		}
		say("Solo's tiers: %s, as E2E_SOLO_TIERS says (store.plans %v)", state, ids)
		return nil
	}
	return fmt.Errorf("E2E_SOLO_TIERS is %q: on, off, or unset", expect)
}
