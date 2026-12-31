package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// -kept-step card gives the judge its Card: planque's yes to a connection's tools registers them in KIFF, and drafts no
// Card for the agent that asked, and an agent with no Card is refused at each call. So once -kept-step approve has the
// judge's kept connections connected, this drafts one Card for the judge in KIFF, granting by their KIFF names the
// tools on those connections that only read, and nothing else; the account's phone confirms it with its approval key,
// as a person's yes does, and the draft is read back confirmed. A tool on them that isn't a read is never on it, and
// fails the step. The Card is the judge's one: each run drafts it whole, so a read added later joins it.

// judgeCardID is the judge's Card, one for all its reads.
func judgeCardID(agent string) string { return agent + "-reads" }

// judgeReadsCard is the judge's Card for the apps named: a grant for each tool on the judge's connected kept connection
// to it that only reads, by its KIFF name. What it leaves out, and why, is said in out, and counted in failed.
// isRead says whether a connection's tool is a read by its catalog, KIFF's class: never the stored tool's own mark.
func judgeReadsCard(agent string, kept []testaccount.Grant, apps []string, isRead func(g testaccount.Grant, tl testaccount.GrantTool) (bool, error), out *redacting) (card map[string]any, failed int) {
	var grants []any
	var names []string
	for _, entry := range apps {
		i := slices.IndexFunc(kept, func(g testaccount.Grant) bool {
			return strings.EqualFold(keptGrantEntry(g), entry) && g.Status == "connected"
		})
		if i < 0 {
			fmt.Fprintf(out, "%s: no connected kept connection, so none of its reads is on the Card: set its reads and approve them first\n", entry)
			failed++
			continue
		}
		out.hide(kept[i].ID, "<the connection>")
		for _, tl := range kept[i].Request.Tools {
			if tl.Name == "" {
				continue
			}
			read, err := isRead(kept[i], tl)
			if err != nil {
				fmt.Fprintf(out, "%s: %s: its catalog couldn't be read, so it isn't on the Card: %v\n", entry, tl.Tool, err)
				failed++
				continue
			}
			if !read {
				fmt.Fprintf(out, "%s: %s: %v, and isn't on the Card\n", entry, tl.Tool, errNotARead)
				failed++
				continue
			}
			if !slices.Contains(names, tl.Name) {
				names = append(names, tl.Name)
				grants = append(grants, map[string]any{"action": tl.Name})
			}
		}
	}
	if len(grants) == 0 {
		return nil, failed
	}
	return map[string]any{"id": judgeCardID(agent), "subject": agent, "domain": "gateway", "on_exceed": "owner", "grants": grants}, failed
}

func runKeptCard(ctx context.Context, entries string, env func(string) string, out *redacting) error {
	apps, agent, key, err := keptArgs(entries, env)
	if err != nil {
		return err
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	// The yes to a Card is signed with the phone's approval key, as the app's is.
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiffAPI, t.cfg.planque, t.cfg.session, t.cfg.phone, env("E2E_APPROVAL_KEY"), t.hc)
	if err != nil {
		return err
	}
	t.kiff, t.phone = owner.KIFF, owner.Phone
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections couldn't be read, so no Card was drafted: %w", err)
	}
	asks := &client{Base: strings.TrimRight(t.cfg.planque, "/"), HTTP: t.hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+key) }}
	return t.judgeCard(ctx, agent, keptOf(gs, agent), apps, keptReadOf(ctx, asks, t.phone), out)
}

// keptReadOf says whether a tool on one of the judge's connections is a read, by that connection's catalog as planque
// answers it with KIFF's class, each catalog read once.
func keptReadOf(ctx context.Context, asks *client, phone *testaccount.Phone) func(testaccount.Grant, testaccount.GrantTool) (bool, error) {
	read := map[string]map[string]bool{}
	return func(g testaccount.Grant, tl testaccount.GrantTool) (bool, error) {
		reads, ok := read[g.ID]
		if !ok {
			cat, err := keptCatalog(ctx, asks, phone.AccountPath()+"/grants/"+url.PathEscape(g.ID)+"/catalog")
			if err != nil {
				return false, err
			}
			reads = map[string]bool{}
			for _, ct := range cat.Tools {
				if ct.ReadOnly {
					reads[ct.Name], reads[ct.Slug] = true, true
				}
			}
			delete(reads, "")
			read[g.ID] = reads
		}
		return reads[tl.Tool], nil
	}
}

// judgeCard drafts the judge's Card, has the phone confirm it, and reads it back confirmed.
func (t *test) judgeCard(ctx context.Context, agent string, kept []testaccount.Grant, apps []string, isRead func(testaccount.Grant, testaccount.GrantTool) (bool, error), out *redacting) error {
	card, failed := judgeReadsCard(agent, kept, apps, isRead, out)
	if card == nil {
		return errors.New("no read on the judge's connected kept connections, so no Card was drafted")
	}
	draft := map[string]any{"agent_id": agent, "label": "Judge (e2e)", "cards": []any{card}}
	p, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts/preview", draft)
	if err != nil || p.Err() != nil {
		return fmt.Errorf("the judge's Card's preview: %v %v", err, p.Err())
	}
	if digest, _ := p.Body["openings_digest"].(string); digest != "" {
		draft["openings_digest"] = digest
	}
	d, err := t.kiff.Do(ctx, http.MethodPost, "/v1/me/agent-drafts", draft)
	if err != nil || d.Err() != nil {
		return fmt.Errorf("the judge's Card's draft: %v %v", err, d.Err())
	}
	id, _ := d.Body["id"].(string)
	if id == "" {
		return errors.New("KIFF's answer to the judge's Card's draft names no draft, so it can't be confirmed or read back")
	}
	out.hide(id, "<the draft>")
	if st, _ := d.Body["status"].(string); st != "confirmed" {
		version, _ := d.Body["version"].(string)
		if err := (liveWeeklyPhone{t}).ConfirmDraft(ctx, id, version); err != nil {
			return fmt.Errorf("the phone's yes to the judge's Card: %w", err)
		}
	}
	back, err := t.kiff.Do(ctx, http.MethodGet, "/v1/me/agent-drafts/"+url.PathEscape(id), nil)
	if err != nil || back.Err() != nil {
		return fmt.Errorf("the judge's Card, confirmed and not read back: %v %v", err, back.Err())
	}
	if st, _ := back.Body["status"].(string); st != "confirmed" {
		return fmt.Errorf("the judge's Card reads back %q, not confirmed", st)
	}
	var said []string
	for _, g := range card["grants"].([]any) {
		said = append(said, fmt.Sprint(g.(map[string]any)["action"]))
	}
	fmt.Fprintf(out, "the judge's Card: confirmed by the account's phone, and read back so; it reads by %s, and does nothing else\n", strings.Join(said, ", "))
	if failed > 0 {
		return fmt.Errorf("%d app(s) or tool(s) not on the Card; what's on it stands", failed)
	}
	return nil
}
