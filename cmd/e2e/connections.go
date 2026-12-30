package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// -connections reads the test stack's account's connections from planque's own list, as its person's phone does, and says
// how many there are of each app in each state. It writes nothing. The log is public: it names an app by the title its
// provider lists, and a server, a key or the browser by its kind alone, never an address, an account or an id.

// connectionKind is what a connection is, as the log may name it.
func connectionKind(g testaccount.Grant) string {
	switch {
	case g.Request.Connector.Title != "":
		return g.Request.Connector.Title
	case len(g.Request.Browser.Sites) > 0 || g.Request.Browser.Driver != "":
		return "the browser"
	case g.Request.Server != "":
		return "a server by its address"
	default:
		return "a key or another kind"
	}
}

// countConnections writes how many of gs there are of each kind in each state, the kinds in order.
func countConnections(gs []testaccount.Grant, out io.Writer) {
	type key struct{ kind, status string }
	n := map[key]int{}
	for _, g := range gs {
		n[key{connectionKind(g), cmp.Or(g.Status, "no state")}]++
	}
	keys := make([]key, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		return cmp.Or(strings.Compare(a.kind, b.kind), strings.Compare(a.status, b.status))
	})
	fmt.Fprintf(out, "%d connections\n", len(gs))
	for _, k := range keys {
		fmt.Fprintf(out, "  %s: %s, %d\n", k.kind, k.status, n[k])
	}
}

func runConnections(ctx context.Context, env func(string) string, out *redacting) error {
	if env("E2E_STACK") != "test" {
		return errors.New("-connections runs on the test stack alone: E2E_STACK=test")
	}
	t, _, err := weeklyAccount(ctx, out, env, "", sayPin)
	if err != nil {
		return err
	}
	gs, err := t.phone.Grants(ctx)
	if err != nil {
		return fmt.Errorf("the account's connections: %w", err)
	}
	countConnections(gs, out)
	return nil
}
