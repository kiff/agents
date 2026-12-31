package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// judgeAgentID is the judge's agent on the test account: an agent of its own, never Setup and never a taf, so KIFF's
// record names its reads as the judge's (say_judge.go).
const judgeAgentID = "judge"

// seederAgentID is the seeder's: an agent of its own too, so KIFF's record names what it puts in a plan's apps as the
// seeder's, and never a taf's or the judge's (-seed).
const seederAgentID = "seeder"

// minted is an agent of the test's own that -judge-key or -seeder-key makes: its id, its label, and what it does once
// its sign-ins bring it Cards, said after its key is written.
type minted struct{ ID, Label, Does string }

var (
	judgeAgent  = minted{judgeAgentID, "Judge (e2e)", "it reads only through the Cards its sign-ins bring"}
	seederAgent = minted{seederAgentID, "Seeder (e2e)", "it writes only through the Card its sign-in brings, pinned to our own test mailboxes and calendars"}
)

// mintAgent makes one of the test's own agents: a new agent on the account the test's session is on, drafted with no
// tools and signed by the phone's approval key (a draft that gives an agent a key takes the approval,
// auth.PhoneApprovalByBodyRules), and its key claimed. It writes two lines, the agent and its key (E2E_JUDGE_AGENT and
// E2E_JUDGE_KEY for the judge; the seeder's key is E2E_SEEDER_KEY), and prints neither. It calls nothing until its
// sign-ins bring Cards, each its person's yes; with no Card it can call nothing. An account where that agent already
// exists is left as it is: its key is replaced only by revoking the old one first, by a person, so two keys never stand
// for one agent.
func mintAgent(ctx context.Context, who minted, apiBase, session, phone, approvalB64 string, hc *http.Client, out, say io.Writer) error {
	if session == "" || phone == "" || approvalB64 == "" {
		return errors.New("minting the " + who.ID + " needs E2E_KIFF_SESSION, E2E_PHONE_KEY and E2E_APPROVAL_KEY: the session, and the keys that sign its draft")
	}
	pk, err := testaccount.ParsePhone(phone)
	if err != nil {
		return err
	}
	me, err := testaccount.KIFFSession(apiBase, session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return fmt.Errorf("KIFF didn't take the session (renew it with -signin): %v %v", err, me.Err())
	}
	tenant, _ := me.Body["tenant_id"].(string)
	approval, err := testaccount.ParseApprovalKey(approvalB64, pk)
	if err != nil {
		return err
	}
	// As every run of the test readies it (testaccount.SetUpOwnerPhone): read, checked against the session's standing,
	// and registered once if the session doesn't hold it yet.
	k := testaccount.KIFFPhone(apiBase, session, tenant, pk, approval, hc)
	_, said, err := testaccount.ApprovalKeyReady(ctx, me, k, approvalB64, pk)
	if err != nil {
		return err
	}
	fmt.Fprintln(say, said)
	ag, err := k.Do(ctx, http.MethodGet, "/v1/me/agents", nil)
	if err != nil || ag.Err() != nil {
		return fmt.Errorf("reading the account's agents: %v %v", err, ag.Err())
	}
	list, _ := ag.Body["agents"].([]any)
	for _, a := range list {
		if m, _ := a.(map[string]any); m != nil && m["id"] == who.ID {
			return fmt.Errorf("not minting: the account's %s agent exists already; a person revokes its key first, so two keys never stand for one agent", who.ID)
		}
	}
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": who.ID, "label": who.Label, "cards": []any{}, "no_tools": true})
	if err != nil || d.Err() != nil {
		return fmt.Errorf("the %s's draft: %v %v", who.ID, err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	if st, _ := d.Body["status"].(string); st != "confirmed" || id == "" || secret == "" {
		return fmt.Errorf("the %s's draft is %q, not confirmed on submit with a claim", who.ID, st)
	}
	claim := &client{Base: strings.TrimRight(apiBase, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+secret) }}
	c, err := claim.Do(ctx, http.MethodPost, "/v1/agent-drafts/"+id+"/claim", map[string]any{})
	if err != nil || c.Err() != nil {
		return fmt.Errorf("claiming the %s's key: %v %v", who.ID, err, c.Err())
	}
	key, _ := c.Body["plaintext"].(string)
	// Its key is an agent's key alone: Setup's role, or none, would mean KIFF didn't mint it as an agent's.
	if roles, _ := c.Body["roles"].([]any); len(roles) != 1 || roles[0] != "gateway_agent" || key == "" {
		return fmt.Errorf("the %s's key holds roles %v; it should hold gateway_agent alone", who.ID, roles)
	}
	if _, err := fmt.Fprintf(out, "%s\n%s\n", who.ID, key); err != nil {
		return err
	}
	fmt.Fprintf(say, "the %s agent has its key, with no Card: %s\n", who.ID, who.Does)
	return nil
}
