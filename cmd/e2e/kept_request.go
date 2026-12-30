package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	if env("E2E_STACK") != "test" {
		return errors.New("-kept-request runs on the test stack alone: E2E_STACK=test")
	}
	agent, key := env(judgeAgentEnv), env(judgeKeyEnv)
	if agent == "" || key == "" {
		return fmt.Errorf("-kept-request asks as the judge: it needs %s and %s", judgeAgentEnv, judgeKeyEnv)
	}
	var apps []string
	for _, e := range strings.Split(entries, ",") {
		if e = strings.TrimSpace(e); e != "" {
			if !keptEntry(e) {
				return fmt.Errorf("-kept-request takes catalog entries, such as connector:composio:gmail, not %q", e)
			}
			apps = append(apps, e)
		}
	}
	if len(apps) == 0 {
		return errors.New("-kept-request needs one entry or more, separated by commas")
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
