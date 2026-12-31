package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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
// exists is left as it is, unless replace: then its new draft is made first, and only once KIFF takes it is each of that
// agent's keys revoked, signed by the phone as KIFF asks of a revoke, and read gone before the new one is claimed, so two
// keys never stand for one agent, and a draft KIFF refuses leaves the old key as it was. A key sealed to a
// recipient whose private half is gone is held by nobody, and this is how it's taken back.
func mintAgent(ctx context.Context, who minted, apiBase, session, phone, approvalB64 string, replace bool, hc *http.Client, out, say io.Writer) error {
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
	exists := slices.ContainsFunc(list, func(a any) bool { m, _ := a.(map[string]any); return m != nil && m["id"] == who.ID })
	if exists && !replace {
		return fmt.Errorf("not minting: the account's %s agent exists already; its key is replaced only with -replace, which revokes it first, so two keys never stand for one agent", who.ID)
	}
	// The draft comes first: KIFF may refuse it (an agent that holds Cards), and then the old key stays, untouched.
	d, err := k.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", map[string]any{"agent_id": who.ID, "label": who.Label, "cards": []any{}, "no_tools": true})
	if err != nil || d.Err() != nil {
		return fmt.Errorf("the %s's draft: %v %v", who.ID, err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	secret, _ := d.Body["claim_secret"].(string)
	if st, _ := d.Body["status"].(string); st != "confirmed" || id == "" || secret == "" {
		return fmt.Errorf("the %s's draft is %q, not confirmed on submit with a claim", who.ID, st)
	}
	// Then the old keys go, read gone, and only then is the new one claimed: two never stand for one agent.
	if exists {
		if err := revokeAgentKeys(ctx, k, who.ID, say); err != nil {
			return err
		}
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

// revokeAgentKeys revokes each of the account's keys that agent holds, through k, the phone's signed client, and reads
// the account's keys again: one of the agent's still standing stops the mint. Another agent's key, or the account's own,
// is never touched. A key is named by its id's last four at most, in what it prints and in a failure. The phone's
// signature is the test phone's, which KIFF honours on its vetted test accounts alone.
func revokeAgentKeys(ctx context.Context, k *testaccount.Client, agent string, say io.Writer) error {
	held := func() ([]string, error) {
		r, err := k.Do(ctx, http.MethodGet, "/v1/keys", nil)
		if err != nil || r.Err() != nil {
			return nil, fmt.Errorf("reading the account's keys: %v %v", err, r.Err())
		}
		var ids []string
		keys, _ := r.Body["keys"].([]any)
		for _, x := range keys {
			if m, _ := x.(map[string]any); m != nil && m["agent_id"] == agent {
				if id, _ := m["id"].(string); id != "" {
					ids = append(ids, id)
				}
			}
		}
		slices.Sort(ids) // named in one order, whatever order KIFF lists them in
		return ids, nil
	}
	ids, err := held()
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, err := k.Do(ctx, http.MethodDelete, "/v1/keys/"+url.PathEscape(id), nil)
		if err != nil || r.Err() != nil {
			return fmt.Errorf("not minting: revoking the %s's key …%s failed: %v %v", agent, lastFour(id), err, r.Err())
		}
	}
	left, err := held()
	if err != nil {
		return err
	}
	if len(left) > 0 {
		named := make([]string, len(left))
		for i, id := range left {
			named[i] = "…" + lastFour(id)
		}
		return fmt.Errorf("not minting: the %s's key(s) %s still stand after their revoke", agent, strings.Join(named, ", "))
	}
	named := make([]string, len(ids))
	for i, id := range ids {
		named[i] = "…" + lastFour(id)
	}
	fmt.Fprintf(say, "the %s agent's %d key(s) revoked and read gone, before its new one: %s\n", agent, len(ids), strings.Join(named, ", "))
	return nil
}

// lastFour is an id's last four characters, all a log or a failure names of a key.
func lastFour(id string) string {
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}
