package testaccount

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// SetupAgentID is the agent the test account's Setup (Coach) runs as: the id every app gives an account's Setup, and the
// one agent KIFF gives Setup's role to. A key for any other agent is a taf's to KIFF.
const SetupAgentID = "setup"

// SetupRole is Setup's role in KIFF, held by Setup's key alone.
const SetupRole = "setup_reader"

// CheckSetupKey asks KIFF whose key E2E_SETUP_KEY is, before a run acts as Setup with it. A key minted for another
// agent (as the test's Setup once was, under its own id) runs as a taf now, so the run says why it is red and stops,
// rather than failing later on a refusal that names no cause.
func CheckSetupKey(ctx context.Context, base, key, tenant string, hc *http.Client) error {
	me, err := KIFFSession(base, key, tenant, nil, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("Setup's key (E2E_SETUP_KEY) in KIFF: %v %v", err, me.Err())
	}
	agent, _ := me.Body["agent_id"].(string)
	var roles []string
	if rs, ok := me.Body["roles"].([]any); ok {
		for _, r := range rs {
			if s, ok := r.(string); ok {
				roles = append(roles, s)
			}
		}
	}
	if agent == SetupAgentID && slices.Contains(roles, SetupRole) {
		return nil
	}
	return fmt.Errorf("E2E_SETUP_KEY is agent %q's key with roles %v, not Setup's (agent %q, role %s): KIFF gives Setup's "+
		"role to agent %q alone, so this run is expected red until Setup's key is minted again, once, with -signin on "+
		"the test account and E2E_SETUP_KEY is updated", agent, roles, SetupAgentID, SetupRole, SetupAgentID)
}
