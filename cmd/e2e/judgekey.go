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

// judgeKey makes the judge: a new agent on the account the test's session is on, drafted with no tools and signed by
// the phone's approval key (a draft that gives an agent a key takes the approval, auth.PhoneApprovalByBodyRules), and
// its key claimed. It writes two lines, the agent and its key, for E2E_JUDGE_AGENT and E2E_JUDGE_KEY, and prints
// neither. The judge reads through the Cards its sign-ins later bring, each its person's yes; with no Card it can call
// nothing. An account whose judge already exists is left as it is: its key is replaced only by revoking the old one
// first, by a person, so two keys never stand for one judge.
func judgeKey(ctx context.Context, apiBase, session, phone, approvalB64 string, hc *http.Client, out, say io.Writer) error {
	if session == "" || phone == "" || approvalB64 == "" {
		return errors.New("-judge-key needs E2E_KIFF_SESSION, E2E_PHONE_KEY and E2E_APPROVAL_KEY: the session, and the keys that sign its draft")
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
		if m, _ := a.(map[string]any); m != nil && m["id"] == judgeAgentID {
			return fmt.Errorf("not minting: the account's %s agent exists already; a person revokes its key first, so two keys never stand for one judge", judgeAgentID)
		}
	}
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": judgeAgentID, "label": "Judge (e2e)", "cards": []any{}, "no_tools": true})
	if err != nil || d.Err() != nil {
		return fmt.Errorf("the judge's draft: %v %v", err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	if st, _ := d.Body["status"].(string); st != "confirmed" || id == "" || secret == "" {
		return fmt.Errorf("the judge's draft is %q, not confirmed on submit with a claim", st)
	}
	claim := &client{Base: strings.TrimRight(apiBase, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+secret) }}
	c, err := claim.Do(ctx, http.MethodPost, "/v1/agent-drafts/"+id+"/claim", map[string]any{})
	if err != nil || c.Err() != nil {
		return fmt.Errorf("claiming the judge's key: %v %v", err, c.Err())
	}
	key, _ := c.Body["plaintext"].(string)
	// The judge's key is an agent's key alone: Setup's role, or none, would mean KIFF didn't mint it as an agent's.
	if roles, _ := c.Body["roles"].([]any); len(roles) != 1 || roles[0] != "gateway_agent" || key == "" {
		return fmt.Errorf("the judge's key holds roles %v; it should hold gateway_agent alone", roles)
	}
	if _, err := fmt.Fprintf(out, "%s\n%s\n", judgeAgentID, key); err != nil {
		return err
	}
	fmt.Fprintf(say, "the %s agent has its key, with no Card: it reads only through the Cards its sign-ins bring\n", judgeAgentID)
	return nil
}
