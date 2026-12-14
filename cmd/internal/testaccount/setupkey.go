package testaccount

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// SetupAgentID is the agent the test account's Setup (Coach) runs as: the id every app gives an account's Setup, and the
// one agent KIFF gives Setup's role to. A key for any other agent is a taf's to KIFF.
const SetupAgentID = "setup"

// SetupRole is Setup's role in KIFF, held by Setup's key alone.
const SetupRole = "setup_reader"

// CheckSetupKey asks KIFF whose key E2E_SETUP_KEY is, before a run acts as Setup with it. A key minted for another
// agent (as the test's Setup once was, under its own id) runs as a taf now, so the run says why it is red and stops,
// rather than failing later on a refusal that names no cause.
// With the phone's session (phone), a failure also says where the account's agent setup stands (SetupStanding).
func CheckSetupKey(ctx context.Context, base, key, tenant string, phone *Client, hc *http.Client) error {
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
		"the test account and E2E_SETUP_KEY is updated%s", agent, roles, SetupAgentID, SetupRole, SetupAgentID, standing(ctx, phone))
}

// SetupStanding says, from the phone's session, whether the account has agent setup and how many Cards it holds:
// the two facts a new Setup key turns on. A draft with no tools for an agent that holds any Card is refused, so with
// Cards there (refused), -signin's sign-in would be approved for nothing. Read before asking a person to approve one.
func SetupStanding(ctx context.Context, kiffc *Client) (line string, refused bool) {
	a, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/agents", nil)
	if err != nil || a.Err() != nil {
		return fmt.Sprintf("the account's agents unread (%v %v)", err, a.Err()), false
	}
	exists, archived := false, false
	for _, v := range asAnyList(a.Body["agents"]) {
		if v["id"] == SetupAgentID {
			exists, archived = true, v["archived_at"] != nil
		}
	}
	m, err := kiffc.Do(ctx, http.MethodGet, "/v1/me/mandates", nil)
	if err != nil || m.Err() != nil {
		return fmt.Sprintf("agent %q there: %v; its Cards unread (%v %v)", SetupAgentID, exists, err, m.Err()), false
	}
	cards := 0
	var named []string
	for _, c := range asAnyList(m.Body["mandates"]) {
		held := c["subject"] == SetupAgentID
		if hs, ok := c["subjects"].([]any); ok && slices.Contains(hs, any(SetupAgentID)) {
			held = true
		}
		if held {
			cards++
			named = append(named, heldCard(c))
		}
	}
	switch {
	case !exists && cards == 0:
		return fmt.Sprintf("the account has no agent %q: -signin makes it", SetupAgentID), false
	case cards == 0:
		return fmt.Sprintf("the account's agent %q (archived: %v) holds no Cards: -signin mints Setup's key for it", SetupAgentID, archived), false
	default:
		// KIFF counts every Card that ever named the agent, a revoked one too, so withdrawing them doesn't change this.
		return fmt.Sprintf("the account's agent %q (archived: %v) holds %d Cards (%s): KIFF refuses a draft with no tools for it (409), revoked Cards counted too, so Setup's key can't be minted again",
			SetupAgentID, archived, cards, strings.Join(named, "; ")), true
	}
}

// heldCard names one of Setup's Cards for a log: its id, with a grant's id cut to its last 4 (Setup's read Card is
// "setup-reads-" and the grant's id, which no log prints whole), when it starts, and whether it's in force or revoked.
func heldCard(c map[string]any) string {
	id, _ := c["id"].(string)
	if rest, ok := strings.CutPrefix(id, "setup-reads-"); ok {
		if r := []rune(rest); len(r) > 4 {
			rest = "…" + string(r[len(r)-4:])
		}
		id = "setup-reads-" + rest
	} else if r := []rune(id); len(r) > 40 {
		id = string(r[:40]) + "…"
	}
	if id == "" {
		id = "(no id)"
	}
	line := id
	if from, _ := c["valid_from"].(string); from != "" {
		line += " from " + from
	}
	switch {
	case c["revoked_at"] != nil:
		line += fmt.Sprintf(", revoked %v", c["revoked_at"])
	case c["active"] == true:
		line += ", in force"
	default:
		line += ", not in force"
	}
	return line
}

func asAnyList(v any) []map[string]any {
	var out []map[string]any
	if l, ok := v.([]any); ok {
		for _, e := range l {
			if m, ok := e.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

func standing(ctx context.Context, phone *Client) string {
	if phone == nil {
		return ""
	}
	line, _ := SetupStanding(ctx, phone)
	return "; " + line
}
