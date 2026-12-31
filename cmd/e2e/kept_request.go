package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// -kept-request asks planque, with the judge's own key, for a connection to each app named, for the judge's own agent: the
// judge's kept sign-ins (say_judge.go). A try reads them by the agent their request names, so a sign-in made from Coach,
// which names a taf's, is never one. Each then waits in the account's app for its person's yes and sign-in, as any
// connection an agent asks for does: nothing here approves one, signs in, or sees a password. An app the judge already
// holds, connected or waiting, isn't asked for again. The log may be public: it names each app by the entry it was given
// and says what came of it, never an id, an address or an account.

// keptEntry says entry is a managed app's catalog entry, connector:<provider>:<toolkit>, as keptGrantEntry reads one back.
func keptEntry(entry string) bool {
	rest, ok := strings.CutPrefix(entry, "connector:")
	p, t, two := strings.Cut(rest, ":")
	return ok && two && p != "" && t != "" && !strings.ContainsAny(t, ":") && !strings.ContainsAny(rest, " /?#")
}

func runKeptRequest(ctx context.Context, entries string, dry bool, env func(string) string, out *redacting) error {
	apps, agent, key, err := keptArgs(entries, env)
	if err != nil {
		return err
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections couldn't be read, so nothing was asked: %w", err)
	}
	held := map[string]string{}
	for _, g := range keptOf(gs, agent) {
		if g.Status != "disconnected" && g.Status != "failed" {
			held[strings.ToLower(keptGrantEntry(g))] = g.Status
		}
	}
	asks := &client{Base: strings.TrimRight(t.cfg.planque, "/"), HTTP: t.hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+key) }}
	return askEach(apps, held, dry, func(entry string) (string, error) { return askKept(ctx, asks, t.phone, entry, agent, out) }, out)
}

// The judge's account has no app: its phone is the key the run holds (PROOF_PHONE_KEY), so its yes is a call signed with
// it, made here. -kept-step approve gives that yes to each of the judge's asks that waits for it, and writes each sign-in
// link to sealed, which the workflow hands to age: the link opens a sign-in at the app, and never reaches the log. A person
// finishes it in a browser, typing the app's password, and it ends on planque's page whose button carries the app's link
// back, with a one-time code. -kept-step confirm takes those links (E2E_KEPT_SIGNED_IN, from a secret) and confirms each
// as the phone, only for one of the judge's own asks on this account.
func runKeptApprove(ctx context.Context, entries string, sealed io.Writer, env func(string) string, out *redacting) error {
	apps, agent, _, err := keptArgs(entries, env)
	if err != nil {
		return err
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections couldn't be read, so nothing was approved: %w", err)
	}
	return approveKept(ctx, t.phone, keptOf(gs, agent), apps, sealed, t.approveWithWords, out)
}

func runKeptConfirm(ctx context.Context, entries string, links string, env func(string) string, out *redacting) error {
	_, agent, _, err := keptArgs(entries, env)
	if err != nil {
		return err
	}
	if strings.TrimSpace(links) == "" {
		return errors.New("-kept-step confirm reads the app's links from E2E_KEPT_SIGNED_IN, one per line: there are none")
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections couldn't be read, so nothing was confirmed: %w", err)
	}
	return confirmKept(ctx, t.phone, t.tenant, keptOf(gs, agent), links, out)
}

// approveKept gives the phone's yes to the judge's ask for each app that waits for it, and writes "<entry>\t<link>" to sealed
// for each sign-in planque opens. One connected already, or not asked yet, is said and left. One whose yes fails is said, and
// the next app is still approved, so the links sealed before it are never lost: an ask approved is never approved again, and
// its link is in no other place. The run fails at the end, naming how many weren't approved.
//
// A connection that carries a profile (the judge's reads, -kept-step reads) is approved with KIFF's words for it, as the
// app's yes is (withWords); with none to give, it's said and left.
func approveKept(ctx context.Context, phone *testaccount.Phone, kept []testaccount.Grant, apps []string, sealed io.Writer, withWords func(context.Context, testaccount.Grant) (string, error), out *redacting) error {
	failed := 0
	for _, entry := range apps {
		i := slices.IndexFunc(kept, func(g testaccount.Grant) bool {
			return strings.EqualFold(keptGrantEntry(g), entry) && g.Status != "disconnected" && g.Status != "failed"
		})
		if i < 0 {
			fmt.Fprintf(out, "%s: not asked for the judge yet: ask for it first\n", entry)
			continue
		}
		g := kept[i]
		out.hide(g.ID, "<the connection>")
		if g.Status == "signed_in" {
			// Signed in at the provider, and the way back to the app was never taken: the phone's yes again, over the words
			// that now name its account, keeps the sign-in and gives the code its confirm takes. Nothing is sealed for it.
			if err := resumeKept(ctx, phone, g, entry, sealed, out); err != nil {
				fmt.Fprintf(out, "%s: not confirmed as the account's phone: %v\n", entry, err)
				failed++
			}
			continue
		}
		if g.Status != "pending" {
			fmt.Fprintf(out, "%s: %s, so nothing is approved\n", entry, g.Status)
			continue
		}
		if len(g.Request.Profile) > 0 && string(g.Request.Profile) != "null" {
			if withWords == nil {
				fmt.Fprintf(out, "%s: it carries a profile, and nothing here reads KIFF's words for it, so nothing is approved\n", entry)
				failed++
				continue
			}
			status, err := withWords(ctx, g)
			if err != nil || status != "connected" {
				fmt.Fprintf(out, "%s: not approved with KIFF's words as the account's phone: %s %v\n", entry, status, err)
				failed++
				continue
			}
			fmt.Fprintf(out, "%s: approved with KIFF's words for its profile, as the account's phone: connected, with no sign-in\n", entry)
			continue
		}
		connected, link, err := phone.Approve(ctx, g)
		if err != nil {
			fmt.Fprintf(out, "%s: not approved as the account's phone: %v\n", entry, err)
			failed++
			continue
		}
		if connected {
			fmt.Fprintf(out, "%s: approved as the account's phone: connected, with no sign-in\n", entry)
			continue
		}
		if link == "" {
			fmt.Fprintf(out, "%s: approved, and planque gave no sign-in link\n", entry)
			failed++
			continue
		}
		out.hide(link, "<its sign-in link>")
		if _, err := fmt.Fprintf(sealed, "%s\t%s\n", entry, link); err != nil {
			return fmt.Errorf("sealing %s's sign-in link: %w", entry, err)
		}
		fmt.Fprintf(out, "%s: approved as the account's phone: its sign-in link is sealed, and waits for its person\n", entry)
	}
	if failed > 0 {
		return fmt.Errorf("%d app(s) not approved, or with no link; what was sealed is kept", failed)
	}
	return nil
}

// resumeKept confirms g, signed in at its provider and waiting for the phone, with the code planque gives the phone's yes
// again, and reads it back. Where planque gives a new link instead (the words named no account), the link is sealed as an
// approve's is, and the sign-in starts again.
func resumeKept(ctx context.Context, phone *testaccount.Phone, g testaccount.Grant, entry string, sealed io.Writer, out *redacting) error {
	code, link, err := phone.Resume(ctx, g)
	if err != nil {
		return err
	}
	out.hide(code, "<its code>")
	if code == "" {
		if link == "" {
			return errors.New("planque gave neither a code nor a new link")
		}
		out.hide(link, "<its sign-in link>")
		if _, err := fmt.Fprintf(sealed, "%s\t%s\n", entry, link); err != nil {
			return fmt.Errorf("sealing its new sign-in link: %w", err)
		}
		fmt.Fprintf(out, "%s: its sign-in started again: a new link is sealed, and waits for its person\n", entry)
		return nil
	}
	st, err := phone.Confirm(ctx, g.ID, code)
	if err != nil {
		return err
	}
	back, err := phone.Grant(ctx, g.ID)
	if err != nil {
		return fmt.Errorf("reading it back: %w", err)
	}
	fmt.Fprintf(out, "%s: signed in at the app; confirmed as the account's phone: %s, read back as %s\n", entry, st, back.Status)
	return nil
}

// confirmKept confirms each sign-in whose app's link links holds, as the phone: only a link to the app's own sign-in
// return, on this account, for one of the judge's asks. Any other is refused, naming nothing it carries, and nothing is
// confirmed by it.
func confirmKept(ctx context.Context, phone *testaccount.Phone, tenant string, kept []testaccount.Grant, links string, out *redacting) error {
	var refused int
	for n, line := range strings.Fields(links) {
		out.hide(line, "<an app's link>")
		u, err := url.Parse(line)
		if err != nil || u.Scheme != "tafs" || u.Host != "planque" || u.Path != "/signed-in" {
			fmt.Fprintf(out, "link %d: not the app's sign-in link, so nothing is confirmed by it\n", n+1)
			refused++
			continue
		}
		q := u.Query()
		id, code := q.Get("grant"), q.Get("confirm")
		out.hide(code, "<its code>")
		i := slices.IndexFunc(kept, func(g testaccount.Grant) bool { return g.ID == id })
		if q.Get("tenant") != tenant || id == "" || code == "" || i < 0 {
			fmt.Fprintf(out, "link %d: for no ask of the judge's on this account, so nothing is confirmed by it\n", n+1)
			refused++
			continue
		}
		out.hide(id, "<the connection>")
		entry := keptGrantEntry(kept[i])
		st, err := phone.Confirm(ctx, id, code)
		if err != nil {
			return fmt.Errorf("confirming %s as the account's phone: %w", entry, err)
		}
		back, err := phone.Grant(ctx, id)
		if err != nil {
			return fmt.Errorf("reading %s back: %w", entry, err)
		}
		fmt.Fprintf(out, "%s: confirmed as the account's phone: %s, read back as %s\n", entry, st, back.Status)
	}
	if refused > 0 {
		return fmt.Errorf("%d link(s) refused", refused)
	}
	return nil
}

// keptArgs are the apps named, and the judge's agent and key, or why the run can't go on.
func keptArgs(entries string, env func(string) string) (apps []string, agent, key string, err error) {
	if env("E2E_STACK") != "test" {
		return nil, "", "", errors.New("-kept-request runs on the test stack alone: E2E_STACK=test")
	}
	agent, key = env(judgeAgentEnv), env(judgeKeyEnv)
	if agent == "" || key == "" {
		return nil, "", "", fmt.Errorf("-kept-request asks as the judge: it needs %s and %s", judgeAgentEnv, judgeKeyEnv)
	}
	for _, e := range strings.Split(entries, ",") {
		if e = strings.TrimSpace(e); e != "" {
			if !keptEntry(e) {
				return nil, "", "", fmt.Errorf("-kept-request takes catalog entries, such as connector:composio:gmail, not %q", e)
			}
			apps = append(apps, e)
		}
	}
	if len(apps) == 0 {
		return nil, "", "", errors.New("-kept-request needs one entry or more, separated by commas")
	}
	return apps, agent, key, nil
}

// askEach asks, by ask, for each app the judge doesn't hold yet, and says what came of each. A dry run asks for none: it
// says which it would ask for, and which the judge holds already.
func askEach(apps []string, held map[string]string, dry bool, ask func(entry string) (string, error), out io.Writer) error {
	for _, entry := range apps {
		if status, ok := held[strings.ToLower(entry)]; ok {
			fmt.Fprintf(out, "%s: the judge holds it already, %s\n", entry, status)
			continue
		}
		if dry {
			fmt.Fprintf(out, "%s: would be asked for the judge (a dry run: nothing asked)\n", entry)
			continue
		}
		status, err := ask(entry)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: asked for the judge, %s: it waits in the account's app for its person's yes and sign-in\n", entry, status)
	}
	return nil
}

// askKept asks planque, as the judge, for entry's connection for agent, and reads it back: its status, or why not. The
// connection's id is hidden from the log the moment planque's answer gives it, so no error after it, the read-back's
// "planque has no grant …" among them, prints it.
func askKept(ctx context.Context, asks *client, phone *testaccount.Phone, entry, agent string, out *redacting) (string, error) {
	// An app is connected by its catalog entry, as Coach's own request does it (tool/planque, request {entry}): planque's
	// plain grants route takes a server, a key or a browser, and refuses an entry as a field it doesn't read.
	a, err := asks.Do(ctx, http.MethodPost, phone.AccountPath()+"/catalog/"+url.PathEscape(entry)+"/grants", map[string]any{"agent": agent})
	if err != nil || a.Err() != nil {
		return "", fmt.Errorf("asking for %s: %v %v", entry, err, a.Err())
	}
	// planque answers a catalog grant wrapped, {grant, needs_key}, and a reviewed entry may answer it flat: either is read,
	// as Coach's own request reads it (tool/planque).
	id, _ := a.Body["id"].(string)
	if made, ok := a.Body["grant"].(map[string]any); ok {
		if wrapped, _ := made["id"].(string); wrapped != "" {
			id = wrapped
		}
	}
	if id == "" {
		return "", fmt.Errorf("asking for %s: planque's answer names no connection, so it can't be read back", entry)
	}
	out.hide(id, "<the connection>")
	g, err := phone.Grant(ctx, id)
	if err != nil {
		return "", fmt.Errorf("reading %s's connection back: %w", entry, err)
	}
	if g.Request.Agent != agent {
		return "", fmt.Errorf("%s's connection names another agent than the judge's: nothing more is asked", entry)
	}
	return g.Status, nil
}

// keptGrantEntry is the catalog entry of a managed app's connection, as -kept-request is given it, or "".
func keptGrantEntry(g testaccount.Grant) string {
	if c := g.Request.Connector; c.Provider != "" && c.Toolkit != "" {
		return "connector:" + c.Provider + ":" + c.Toolkit
	}
	return ""
}

// approveWithWords gives the account's phone's yes to a connection that carries a profile, as the app does: KIFF's words for
// the profile read first, and its digest sent with them (held_send.go does the same for a browser). It answers the status
// planque gives back.
func (t *test) approveWithWords(ctx context.Context, g testaccount.Grant) (string, error) {
	w, err := t.kiff.Do(ctx, http.MethodPost, "/v1/profiles/words", g.Request.Profile)
	if err != nil || w.Err() != nil {
		return "", fmt.Errorf("KIFF's words for the profile: %v %v", err, w.Err())
	}
	ps, _ := w.Body["profile_sha256"].(string)
	ws, _ := w.Body["words_sha256"].(string)
	if ps == "" || ws == "" {
		return "", errors.New("KIFF's words for the profile came with no digest, so nothing was approved")
	}
	body, err := json.Marshal(map[string]any{"digest": g.Digest, "kiff_profile": map[string]any{"profile_sha256": ps, "words_sha256": ws}})
	if err != nil {
		return "", err
	}
	return liveWeeklyPhone{t}.ApproveConnect(ctx, g.ID, body)
}
