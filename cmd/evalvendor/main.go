// Command evalvendor says, before an Eval spends anything, whether the fake
// vendor it reaches (E2E_VENDOR, the fake vendor's MCP server) is the one
// planque's reviewed rows for the Eval's fake apps are pinned to. planque
// names each app's server only by its key (kiff/planque
// internal/planque/eval_apps.go, serverKey): an app whose address has another
// key has no row there, and its tools are held at connect, so the connect
// suites would fail at no fault of Coach's.
//
// An app is "equal" only when the planque that runs live reviews its key, and
// both addresses Coach can be given for it have that key: the one the owner's
// message names, <root>/<app>/v1 (cmd/e2e's replays, desk and invoices), and
// the one the app's own description names, servers[0].url of
// <root>/<app>/openapi.json, which the fake vendor writes from its own
// configured address. The fake payments server (the refund case, Eval C's
// setup) is an MCP server, with no description: its one address is
// E2E_VENDOR itself, as the owner's message names it (cmd/e2e setupgrade.go),
// and it's equal when that address has its key. A description that can't be read, an
// address that can't be keyed, or no E2E_VENDOR at all is "not equal". A
// description is read once, at most 1 MB, within 20 seconds, and a redirect
// isn't followed: its Location would come from the vendor's address.
//
// Live planque must carry the keys too: before its rows are deployed, an
// equal address still has its tools held. So -planque names planque's
// eval_apps.go at the commit that runs live (eval.yml reads it from the
// deploy infra/eval-deployed.sh found), and an app whose key isn't in it is
// "not equal". No file, or an empty one, makes every app not equal.
//
//	E2E_VENDOR=… go run ./cmd/evalvendor -planque eval_apps.go
//
// prints exactly one line per app, "sheets: equal" or "sheets: not equal",
// and exits 1 when any app is not equal. It never prints the vendor's
// address, any part of it, or a key it made: GitHub masks the secret, not
// what is derived from it. So nothing it reads or makes, an error included,
// is ever written anywhere, and a panic prints fixed words, never its value.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// app is one of the Eval's fake apps and its server's key.
type app struct{ name, key string }

// payments is the fake payments server's name: an MCP server at the vendor's
// own address, not a REST app under its root.
const payments = "payments"

// apps are planque's keys for the fake vendor's five app servers, copied from
// kiff/planque internal/planque/eval_apps.go: the four REST apps' at 1f16422
// (evalSheetsKey, evalDeskKey, evalMailKey, evalBillingKey), and the payments
// server's at 5357e6a (evalPaymentsKey). When planque's change, these change
// with them.
var apps = []app{
	{"sheets", "b0f2698ddce0fdd8e6e4fbcff094e6ac014ba1f41dde1d7decb6a1575a6f9226"},
	{"desk", "bbe53a4ac097da6b46f615bf49e654ce0222c3d0d2126e3b2c367d2c7b56f99c"},
	{"mail", "97cd8fb922d8fc01e6a6cd600728637ec68fce7243d000e5ae73abc61d3a4dba"},
	{"billing", "f457cee12f442e5ef4fdb7f6ba75c962df07b5c188df6b3700ab589c1fa0f3a5"},
	{payments, "52ee596a8e348eeb4833e55c3bfcdd5b1d9c81a5648437252f2e6bb28f8e8b0a"},
}

// copies are the fake vendor's copies planque reviews (kiff/planque
// eval_apps.go, evalPayments2Key, evalPayments3Key, evalDesk2Key): an app at
// <root>/i/<n>, the same app at another address, so Eval runs side by side
// never share one. Their lines name the app and the copy: "payments copy 2".
var copies = []copyApp{
	{app{payments, "e7cdd4b52eb4cc071162b96ed321812aace91a111c775b96e3dab418a429170d"}, "2"},
	{app{payments, "48d5850f8504db6b1da2875dc9235ddad7aa3ca5cd8c29a869aed704d9fa48a9"}, "3"},
	{app{"desk", "c618d5b91272315665e1081b0d47744ba4e432f8ee083e519cbeafd48fd69b9a"}, "2"},
}

// testKeys are planque's keys for the test stack's fake vendor (kiff/planque
// eval_apps.go at 0eeaf36, evalTestSheetsKey … evalTestPaymentsKey): the same
// five apps on kiff-test's own host, with the same rows. An app is equal by
// either of its keys, each only when live planque carries that same key, so
// no setting picks the set and a production planque without them still
// reads the test vendor "not equal".
var testKeys = map[string]string{
	"sheets":  "35692e10ce1092a2748017295e1c4b468da68289619c18521c2d0c9ba2ea81b5",
	"desk":    "503cd399f3b385b34b52c1002c6ae8c208016654de51a47a5af0ec4e9ce5b9c7",
	"mail":    "8dac4880016511678489918c5cd8078e9811ded2bde806e7b8f366f3a8dba114",
	"billing": "b5841fe0afafcd1112cbc0cc480a60b1155dd0ef8188f6d537e06cd96a1a17f9",
	payments:  "52922fd80a48baf6eed4ebeaa42a86bcfe1443411131afea60a95c7cb36ce4dd",
}

// testCopyKeys are the test vendor's copies (evalTestPayments2Key,
// evalTestPayments3Key, evalTestDesk2Key), by "<app> <n>".
var testCopyKeys = map[string]string{
	payments + " 2": "edd8c977e0e582d34dd68559ec81230bd7300dc63864b26196d494ee7f6d184e",
	payments + " 3": "da9940fb2f6994da3dad774054d209c8f10c98e3888d0c91b8b772c6905bc97f",
	"desk 2":        "fb002a022b9789eef78b7b01b1410313c4f9e8c2e2df9943f6194acf9323ce26",
}

// copyApp is an app's copy at <root>/i/<n>, by its key.
type copyApp struct {
	app
	n string
}

// client reads the descriptions: one try, a short wait, no redirect.
var client = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func main() {
	planque := flag.String("planque", "", "planque's internal/planque/eval_apps.go at its live commit")
	onlyCopies := flag.Bool("copies", false, "only the copies (payments copy 2, …): one line each, equal or not, and exit 0, since a run "+
		"needs none of them")
	flag.Parse()
	code := 1
	func() {
		defer func() {
			if recover() != nil {
				fmt.Println("evalvendor: stopped")
				code = 1
			}
		}()
		live, _ := os.ReadFile(*planque)
		if *onlyCopies {
			runCopies(os.Getenv("E2E_VENDOR"), string(live), copies, client, os.Stdout)
			code = 0
			return
		}
		code = run(os.Getenv("E2E_VENDOR"), string(live), apps, client, os.Stdout)
	}()
	os.Exit(code)
}

// run writes each app's line to out and says how to exit: 0 when every app is
// equal, 1 otherwise. live is planque's eval_apps.go at its live commit.
func run(vendor, live string, apps []app, c *http.Client, out io.Writer) int {
	root, code := vendorRoot(vendor), 0
	for _, a := range apps {
		equal := serves(vendor, root, live, a, c) || serves(vendor, root, live, app{a.name, testKeys[a.name]}, c)
		if equal {
			fmt.Fprintf(out, "%s: equal\n", a.name)
		} else {
			fmt.Fprintf(out, "%s: not equal\n", a.name)
			code = 1
		}
	}
	return code
}

// runCopies writes each copy's line to out: equal when live planque reviews
// its key and the copy's own addresses have it, as run checks an app.
func runCopies(vendor, live string, cs []copyApp, c *http.Client, out io.Writer) {
	root := vendorRoot(vendor)
	for _, cp := range cs {
		equal := servesCopy(root, live, cp, c) || servesCopy(root, live, copyApp{app{cp.name, testCopyKeys[cp.name+" "+cp.n]}, cp.n}, c)
		word := "not equal"
		if equal {
			word = "equal"
		}
		fmt.Fprintf(out, "%s copy %s: %s\n", cp.name, cp.n, word)
	}
}

// serves says live planque carries a's key and both of the app's addresses
// have it (the payments server: the vendor's own address). An empty key never
// serves.
func serves(vendor, root, live string, a app, c *http.Client) bool {
	if root == "" || a.key == "" || !strings.Contains(live, `"`+a.key+`"`) {
		return false
	}
	if a.name == payments {
		return serverKey(vendor) == a.key
	}
	return serverKey(root+"/"+a.name+"/v1") == a.key &&
		serverKey(described(c, root+"/"+a.name+"/openapi.json")) == a.key
}

// servesCopy is serves for a copy at <root>/i/<n>.
func servesCopy(root, live string, cp copyApp, c *http.Client) bool {
	if root == "" || cp.key == "" || !strings.Contains(live, `"`+cp.key+`"`) {
		return false
	}
	at := root + "/i/" + cp.n
	if cp.name == payments {
		return serverKey(at+"/mcp") == cp.key
	}
	return serverKey(at+"/"+cp.name+"/v1") == cp.key &&
		serverKey(described(c, at+"/"+cp.name+"/openapi.json")) == cp.key
}

// vendorRoot is the fake vendor's root, from its MCP server's address (…/mcp),
// as cmd/e2e's vendorRoot, deskOf and billingOf read it.
func vendorRoot(vendor string) string {
	return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(vendor), "/"), "/mcp")
}

// described is the first server an app's OpenAPI description names, or ""
// when it can't be read. Its error is dropped, never shown: it would name the
// address.
func described(c *http.Client, description string) string {
	resp, err := c.Get(description)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var d struct {
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d) != nil || len(d.Servers) == 0 {
		return ""
	}
	return d.Servers[0].URL
}

// serverKey is planque's (internal/planque/eval_apps.go at 1f16422): the
// SHA-256, in hex, of server as sameServer reads it, the scheme and host in
// lower case, the port only if it isn't the scheme's default, the path
// without a trailing slash, and the query if there is one. An address it
// can't read, or one with a user in it, has none.
func serverKey(server string) string {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	s := strings.ToLower(u.Scheme) + "://" + hostKey(u) + strings.TrimSuffix(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// hostKey is planque's (internal/planque/entry.go): the host in lower case,
// with its port only if it isn't the scheme's default.
func hostKey(u *url.URL) string {
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" || port == "443" && strings.EqualFold(u.Scheme, "https") || port == "80" && strings.EqualFold(u.Scheme, "http") {
		return host
	}
	return host + ":" + port
}
