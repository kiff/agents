package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The count names each managed app by its provider's title, and a server, a key or the browser by its kind alone: no
// address, account or id reaches the public log. It runs on the test stack alone.
func TestTheConnectionsAreCountedByAppAndStateAlone(t *testing.T) {
	g := func(id, status, title, server, site string) testaccount.Grant {
		var g testaccount.Grant
		g.ID, g.Status, g.Account = id, status, "someone@mail.test"
		g.Request.Connector.Title, g.Request.Server = title, server
		if site != "" {
			g.Request.Browser.Sites = []string{site}
		}
		return g
	}
	var out bytes.Buffer
	countConnections([]testaccount.Grant{
		g("grt_a1", "connected", "Gmail", "", ""),
		g("grt_a2", "connected", "Gmail", "", ""),
		g("grt_a3", "disconnected", "Gmail", "", ""),
		g("grt_b1", "connected", "Outlook", "", ""),
		g("grt_c1", "listed", "", "https://mcp.secret-host.test/x", ""),
		g("grt_d1", "connected", "", "", "shop.private.test"),
		g("grt_e1", "", "", "", ""),
	}, &out)
	want := "7 connections\n" +
		"  Gmail: connected, 2\n  Gmail: disconnected, 1\n  Outlook: connected, 1\n" +
		"  a key or another kind: no state, 1\n  a server by its address: listed, 1\n  the browser: connected, 1\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
	for _, never := range []string{"grt_", "secret-host", "private.test", "someone@"} {
		if strings.Contains(out.String(), never) {
			t.Errorf("the log names %q", never)
		}
	}
	if err := runConnections(context.Background(), func(string) string { return "" }, &redacting{w: &out}); err == nil || !strings.Contains(err.Error(), "test stack alone") {
		t.Errorf("off the test stack: %v", err)
	}
}
