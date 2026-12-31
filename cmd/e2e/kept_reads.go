package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// -kept-step reads names, on each of the judge's kept sign-ins, the read tools its plans' judge reads call: the judge sets
// them on its own connection with its own key, as any agent asks for a connection's tools, and planque holds the
// connection for its person's yes. -kept-step approve then gives that yes, as the account's phone, and the connection reads
// back connected, with a Card that holds those tools alone. A sign-in held with no tools ("listed") brings no Card, so the
// judge could read nothing through it (keptHas wants each connected).
//
// The tools come by -kept-tools, as each app names them (OUTLOOK_LIST_MESSAGES), and each is looked for in the catalog of
// the judge's own connections: one no connection lists is named, and nothing is set for it. A tool the catalog says
// isn't a read is never set: the judge reads, and holds no write, send, share or delete. The log names each app by its
// entry and each tool by its name, never an id or an account.

// errNotARead: a tool named for the judge that its app's catalog doesn't say only reads.
var errNotARead = errors.New("not a read by its app's catalog: the judge only reads, so it isn't set")

func runKeptReads(ctx context.Context, entries, tools string, dry bool, env func(string) string, out *redacting) error {
	apps, agent, key, err := keptArgs(entries, env)
	if err != nil {
		return err
	}
	names := keptToolNames(tools)
	if len(names) == 0 {
		return errors.New("-kept-step reads needs -kept-tools: the read tools, as each app names them, separated by commas")
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections couldn't be read, so no tool was set: %w", err)
	}
	asks := &client{Base: strings.TrimRight(t.cfg.planque, "/"), HTTP: t.hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+key) }}
	return setKeptReads(ctx, asks, t.phone, keptOf(gs, agent), apps, names, dry, out)
}

// keptToolNames are the tools named, in order, each once.
func keptToolNames(tools string) []string {
	var names []string
	for _, n := range strings.Split(tools, ",") {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// keptCatalogTool is a tool as a connection's catalog lists it.
type keptCatalogTool struct {
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	ReadOnly bool   `json:"read_only"`
}

// setKeptReads sets, on each app's kept connection, the tools named that its catalog lists and says only read. A
// connection that waits for its person's yes, or isn't the judge's, is said and left; one that isn't signed in yet takes
// no tools (planque's own rule). Every tool named and found nowhere is said, and the run fails at the end naming how
// many, so a plan's read is never taken as set when it wasn't.
func setKeptReads(ctx context.Context, asks *client, phone *testaccount.Phone, kept []testaccount.Grant, apps, names []string, dry bool, out *redacting) error {
	found := map[string]bool{}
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
		if g.Status != "listed" && g.Status != "connected" {
			fmt.Fprintf(out, "%s: %s, so no tool is set: a connection takes tools once it's signed in, listed or connected\n", entry, g.Status)
			continue
		}
		c, err := asks.Do(ctx, http.MethodGet, phone.AccountPath()+"/grants/"+url.PathEscape(g.ID)+"/catalog", nil)
		if err != nil || c.Err() != nil {
			fmt.Fprintf(out, "%s: its catalog couldn't be read, so no tool is set: %v %v\n", entry, err, c.Err())
			failed++
			continue
		}
		var cat struct {
			Tools []keptCatalogTool `json:"tools"`
		}
		if err := json.Unmarshal([]byte(c.Raw), &cat); err != nil {
			fmt.Fprintf(out, "%s: its catalog couldn't be read, so no tool is set: %v\n", entry, err)
			failed++
			continue
		}
		var set []map[string]any
		for _, n := range names {
			j := slices.IndexFunc(cat.Tools, func(ct keptCatalogTool) bool { return ct.Slug == n || ct.Name == n })
			if j < 0 {
				continue
			}
			found[n] = true
			if !cat.Tools[j].ReadOnly {
				fmt.Fprintf(out, "%s: %s: %v\n", entry, n, errNotARead)
				failed++
				continue
			}
			tr := map[string]any{"tool": n}
			if cat.Tools[j].Title != "" {
				tr["title"] = cat.Tools[j].Title
			}
			set = append(set, tr)
		}
		if len(set) == 0 {
			fmt.Fprintf(out, "%s: no tool named is a read its catalog lists, so none is set\n", entry)
			continue
		}
		if dry {
			fmt.Fprintf(out, "%s: would set %s (a dry run: nothing set)\n", entry, keptToolList(set))
			continue
		}
		r, err := asks.Do(ctx, http.MethodPost, phone.AccountPath()+"/grants/"+url.PathEscape(g.ID)+"/tools", map[string]any{"tools": set})
		if err != nil || r.Err() != nil {
			fmt.Fprintf(out, "%s: its tools weren't set: %v %v\n", entry, err, r.Err())
			failed++
			continue
		}
		back, err := phone.Grant(ctx, g.ID)
		if err != nil {
			fmt.Fprintf(out, "%s: %s set, and not read back: %v\n", entry, keptToolList(set), err)
			failed++
			continue
		}
		fmt.Fprintf(out, "%s: %s set, read back as %s: it waits for the account's phone's yes (-kept-step approve)\n", entry, keptToolList(set), back.Status)
	}
	for _, n := range names {
		if !found[n] {
			fmt.Fprintf(out, "%s: no kept connection's catalog lists it, so it isn't set\n", n)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d tool(s) or app(s) not set; what was set stands", failed)
	}
	return nil
}

func keptToolList(set []map[string]any) string {
	var ns []string
	for _, tr := range set {
		ns = append(ns, fmt.Sprint(tr["tool"]))
	}
	return strings.Join(ns, ", ")
}
