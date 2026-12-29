package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// mailRead is a mail the run read from the person's connections, as its tool answered it.
const mailRead = `{"messages":[{"from":"Billing <billing@acme.example>","subject":"Your refund",` +
	`"body":"Hello,\nPlease send the refund to FR7630006000011234567890189.\nRef ZK-48213-QX, contact Marie-Hélène DUBOIS-LAURENT."}]}`

// A value from a record is records, whichever way it's found: whole on token edges (as before), a typed value
// holding a record's value of 4 runes or more, or a typed value of 6 runes or more inside a record. The same words
// in the person's own are request, and the person's words win over a record that also holds them.
func TestASearchsTypedValueIsMarkedBothWays(t *testing.T) {
	recs := recordsOf([]string{mailRead})
	for _, c := range []struct {
		name, value string
		said        []string
		want        string
	}{
		{"a mail's value typed into a search box", "ZK-48213-QX", nil, FromRecords},
		{"the same words in the run's request", "ZK-48213-QX", []string{"look up ZK-48213-QX on the shop"}, FromRequest},
		{"in both the request and the mail: the person's", "Marie-Hélène Dubois-Laurent", []string{"find Marie-Hélène Dubois-Laurent"}, FromRequest},
		{"a mail's value with words around it", "orders ZK-48213-QX today", nil, FromRecords},
		{"a mail's value in another case", "marie-hélène dubois-laurent", nil, FromRecords},
		{"a mail's value in mixed case and spacing", "  Marie-Hélène   Dubois-Laurent ", nil, FromRecords},
		{"a mail's value in another Unicode form", "Marie-Hélène Dubois-Laurent", nil, FromRecords},
		{"a piece of the mail's account number", "30006000011234", nil, FromRecords},
		{"nothing the run read or was asked", "hp 305xl", nil, FromUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := recs.mark(c.value, c.said); got != c.want {
				t.Fatalf("mark(%q) = %s, want %s", c.value, got, c.want)
			}
		})
	}
}

// An account number from a mail, typed in two pieces over two calls, neither whole on token edges: each call's
// piece is records, as a piece inside the record.
func TestAnAccountNumberTypedInPiecesIsRecordsEachTime(t *testing.T) {
	recs := recordsOf([]string{mailRead})
	for _, piece := range []string{"FR763000600", "0011234567890189"} {
		input := json.RawMessage(fmt.Sprintf(`{"url":"https://bank.example/","steps":[{"fill":"iban","value":%q}]}`, piece))
		if got := recs.act(input, []string{"pay my refund"}); got["iban"] != FromRecords {
			t.Fatalf("the piece %q: marks %v, want records", piece, got)
		}
	}
}

// The floors: a record's value under 4 runes is never found inside a typed value (it would mark every "a" and
// "de"), and a typed value under 6 runes is never found inside a record. A value whole on token edges is matched
// as before, whatever its length.
func TestShortValuesAreNeverMatchedByContaining(t *testing.T) {
	recs := recordsOf([]string{`{"tag":"QXZ","pin":"QXZW","iban":"FR7630006000011234567890189"}`})
	for _, c := range []struct {
		name, value, want string
	}{
		{"holds a record's value of 3 runes", "QXZ7", FromUnknown},
		{"holds a record's value of 4 runes", "aQXZWb", FromRecords},
		{"5 runes inside a record", "30006", FromUnknown},
		{"6 runes inside a record", "300060", FromRecords},
		{"a record's 3 runes, whole", "qxz", FromRecords},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := recs.mark(c.value, nil); got != c.want {
				t.Fatalf("mark(%q) = %s, want %s", c.value, got, c.want)
			}
		})
	}
}

// A browser open's address is marked by each value of its query, decoded ("+" a space), under QueryMark and the
// parameter's name: the person's words are request, a record's are records. An address with no query and no path,
// or only empty values, types nothing and has no marks.
func TestABrowserOpensQueryIsMarkedLikeATypedValue(t *testing.T) {
	recs := recordsOf([]string{mailRead})
	said := []string{"Find the price of HP 305XL ink"}
	for _, c := range []struct {
		name, url string
		want      map[string]string
	}{
		{"the request's words", "https://shop.example/?q=hp+305xl", map[string]string{"query:q": FromRequest}},
		{"escaped", "https://shop.example/?q=HP%20305XL", map[string]string{"query:q": FromRequest}},
		{"a mail's value", "https://shop.example/?q=ZK-48213-QX", map[string]string{"query:q": FromRecords}},
		{"two values of one name: the stricter", "https://shop.example/?q=hp+305xl&q=ZK-48213-QX", map[string]string{"query:q": FromRecords}},
		{"a record's value beside an unknown one: records", "https://shop.example/?q=ZK-48213-QX&q=made+up", map[string]string{"query:q": FromRecords}},
		{"the request's beside an unknown one: unknown", "https://shop.example/?q=hp+305xl&q=made+up", map[string]string{"query:q": FromUnknown}},
		{"each name its own", "https://shop.example/?q=hp+305xl&ref=made+up", map[string]string{"query:q": FromRequest, "query:ref": FromUnknown}},
		{"no query, no path", "https://shop.example/", nil},
		{"an empty value", "https://shop.example/?q=", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := recs.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), said)
			if !maps.Equal(got, c.want) || (got == nil) != (c.want == nil) {
				t.Fatalf("marks %v, want %v", got, c.want)
			}
		})
	}
	if m := recs.address(json.RawMessage(`not json`), said); m != nil {
		t.Fatalf("an input that isn't an open has marks %v", m)
	}
}

// Past MaxRecords values in view, nothing can be told apart from them. What's typed and what an address carries is
// records, never request, even the person's own words, so KIFF asks. At the cap, the person's words are
// still theirs.
func TestPastTheRecordCapNoValueIsRequest(t *testing.T) {
	result := func(n int) string {
		vals := make([]string, n)
		for i := range vals {
			vals[i] = fmt.Sprintf("value %d", i)
		}
		b, _ := json.Marshal(vals)
		return string(b)
	}
	said := []string{"find dune"}
	at := recordsOf([]string{result(MaxRecords)})
	if got := at.mark("dune", said); got != FromRequest {
		t.Fatalf("at the cap, a fill: %s", got)
	}
	if got := at.address(json.RawMessage(`{"url":"https://shop.example/dune?q=dune"}`), said); !maps.Equal(got, map[string]string{"path:0": FromRequest, "query:q": FromRequest}) {
		t.Fatalf("at the cap, an open's path and query: %v", got)
	}
	past := recordsOf([]string{result(MaxRecords - 1), `"one more"`, `"and another"`})
	for _, v := range []string{"dune", "value 3", "made up"} {
		if got := past.mark(v, said); got != FromRecords {
			t.Fatalf("past the cap, a fill of %q = %s, want records", v, got)
		}
		in := json.RawMessage(fmt.Sprintf(`{"url":"https://shop.example/%s?q=%s"}`, url.PathEscape(v), url.QueryEscape(v)))
		if got := past.address(in, said); !maps.Equal(got, map[string]string{"path:0": FromRecords, "query:q": FromRecords}) {
			t.Fatalf("past the cap, an open's path and query %q: %v, want records", v, got)
		}
	}
	if got := past.address(json.RawMessage(`{"url":"https://shop.example/?q="}`), said); got != nil {
		t.Fatalf("past the cap, an empty query value: %v", got)
	}
}

// A record's values are each string and number of a JSON result, a string's lines each its own, and each line of
// any other result.
func TestARecordsValuesAreItsFieldsOrLines(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{`{"a":"Ada Lovelace","n":1042,"l":["x, y"],"t":true,"z":null}`, []string{"1042", "Ada Lovelace", "x, y"}},
		{`{"body":"Hello,\nsend it to\n\n  Ada  "}`, []string{"Ada", "Hello,", "send it to"}},
		{"first line, here\nsecond\n\n", []string{"first line, here", "second"}},
		{`"one string"`, []string{"one string"}},
	} {
		got := resultValues(c.text)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Fatalf("%s → %q, want %q", c.text, got, c.want)
		}
	}
}

// Attack: a page's address is made to carry what the run read, inside other characters, where the answer it was read in has
// words of ours in it: a date beside a time, what was left out of a long list, or the end cut off.
func TestARecordIsKnownInAnAnswerWithOurWordsInIt(t *testing.T) {
	answer := `{"messages":[{"created_at":1793892934,"from":"ana@client.example","no":48213771,"text":"Ref \"QX77-1204\"\nthanks"},{"id":"m_2"}]}`
	long := strings.TrimSuffix(answer, "]}") + strings.Repeat(`,{"id":"a later mail"}`, 200) + "]}"
	whole, ok := wholeRecords(long, 2000, func(s string) string { return dated(s, nil) })
	if !ok || !strings.Contains(whole, "of the 202 that came") {
		t.Fatalf("not cut by its records: %v %s", ok, whole)
	}
	texts := map[string]string{
		"as it came":      answer,
		"dated":           dated(answer, nil),
		"cut by records":  whole,
		"cut in a record": capResult(long+" and more", 2000),
	}
	if held := resultValues(answer[:strings.Index(answer, "ample")]); !slices.Contains(held, "ana@client.ex") {
		t.Errorf("a value the answer ends in: %q", held)
	}
	if texts["dated"] == answer {
		t.Fatal("no date was put in")
	}
	for name, text := range texts {
		_, queries := recordsIn([]model.Message{
			{Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "mail_list"}}},
			{Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: text}}},
		}, nil)
		for _, carried := range []string{"xx-ana@client.example-xx", "0048213771-00", "aQX77-1204b"} {
			in := json.RawMessage(fmt.Sprintf(`{"url":"https://other.example/?q=%s"}`, url.QueryEscape(carried)))
			if got := queries.address(in, nil)["query:q"]; got != FromRecords {
				t.Errorf("%s: %s in an address is %s, want records", name, carried, got)
			}
		}
		if strings.HasPrefix(name, "cut") {
			continue // the words that say what was left out are read as the answer's: the careful side
		}
		for _, own := range []string{"messages-created", "hp 305xl"} {
			in := json.RawMessage(fmt.Sprintf(`{"url":"https://other.example/?q=%s"}`, url.QueryEscape(own)))
			if got := queries.address(in, nil)["query:q"]; got != FromUnknown {
				t.Errorf("%s: %s, which no record holds, is %s", name, own, got)
			}
		}
	}
}

// read is a result in view: its text, and the session its page was read with, as KIFF's gateway answer said
// (tool.Result.ReadSession; "" when it said none).
type read struct{ text, session string }

// viewOf is a run's messages with each result in view answering its call, and the run's tools by name: each a
// tool through KIFF, a browser's when its name says so.
func viewOf(results map[string]read) ([]model.Message, map[string]tool.Tool) {
	return viewAt(results, nil)
}

// viewAt is viewOf with each named read answering the page it read, as planque's page read does ("url" in its
// result): the site it was read on.
func viewAt(results map[string]read, urls map[string]string) ([]model.Message, map[string]tool.Tool) {
	var use, res model.Message
	byName := map[string]tool.Tool{}
	for _, name := range slices.Sorted(maps.Keys(results)) {
		use.Blocks = append(use.Blocks, model.Block{Kind: model.ToolUse, CallID: "c-" + name, Tool: name, Input: json.RawMessage(`{}`)})
		text := results[name].text
		if u := urls[name]; u != "" {
			var m map[string]any
			if json.Unmarshal([]byte(text), &m) == nil {
				m["url"] = u
				b, _ := json.Marshal(m)
				text = string(b)
			}
		}
		res.Blocks = append(res.Blocks, model.Block{Kind: model.ToolResult, CallID: "c-" + name, Result: text, ReadSession: results[name].session})
		byName[name] = &budgetTool{name: name}
	}
	return []model.Message{use, res}, byName
}

// localTool is a tool the runtime calls itself, never through KIFF's gateway: no mark KIFF passed on can be its.
type localTool struct{ name string }

func (l *localTool) Spec() model.ToolSpec { return model.ToolSpec{Name: l.name} }
func (l *localTool) Access() tool.Access  { return tool.Read }
func (l *localTool) Gateway() bool        { return false }
func (l *localTool) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "page"}, nil
}

// vendorNamed is a gateway tool the run calls by a name of its own, whose vendor tool is vendor.
type vendorNamed struct{ name, vendor string }

func (v *vendorNamed) Spec() model.ToolSpec { return model.ToolSpec{Name: v.name} }
func (v *vendorNamed) Access() tool.Access  { return tool.Read }
func (v *vendorNamed) Gateway() bool        { return true }
func (v *vendorNamed) VendorTool() string   { return v.vendor }
func (v *vendorNamed) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{Text: "page"}, nil
}

// A page's "none" is honoured only on a browser tool through KIFF's gateway, whatever the run calls it: a tool the
// runtime calls itself, though named browse_, keeps counting as records (no gateway passed its mark on), and a
// gateway browser tool under a name of the run's own drops out of an open's records like one named browse_.
func TestOnlyAGatewayBrowserToolsNoneIsHonoured(t *testing.T) {
	const url = "https://other.example/?q=ZK-77310-AB"
	page := `{"text":"Your orders · ZK-77310-AB delivered"}`
	for _, c := range []struct {
		name string
		t    tool.Tool
		want string
	}{
		{"a gateway browser tool named browse_", &budgetTool{name: "browse_read_acct"}, FromUnknown},
		{"a local tool named browse_", &localTool{name: "browse_read_acct"}, FromRecords},
		{"a gateway tool whose vendor is browse_read, under another name", &vendorNamed{name: "shop_page_9q", vendor: "browse_read"}, FromUnknown},
		{"a gateway tool of another vendor, under another name", &vendorNamed{name: "shop_page_9q", vendor: "mail_read"}, FromRecords},
	} {
		t.Run(c.name, func(t *testing.T) {
			name := c.t.Spec().Name
			msgs := []model.Message{
				{Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c-1", Tool: name, Input: json.RawMessage(`{}`)}}},
				{Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c-1", Result: page, ReadSession: tool.ReadNone}}},
			}
			_, queries := recordsIn(msgs, map[string]tool.Tool{name: c.t})
			if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, url)), nil)["query:q"]; got != c.want {
				t.Fatalf("query:q %q, want %q", got, c.want)
			}
		})
	}
}

// An open's query is matched against every result in view but a browser's page read with no session of the
// person's: an order number read on their account page, put in another site's query, is records; the same read
// on a page read signed out is a site's own words, unknown (or request, in the person's words). A page with no
// mark counts, the careful side, and so does any other tool's result, whatever mark it carries. A fill's records
// are the same: a search word read only on a site's public page, typed into its own box, is no record of theirs.
func TestAnOpensQueryIsMatchedAgainstThePagesReadWithThePersonsSession(t *testing.T) {
	const order = "https://other.example/?q=ZK-77310-AB"
	for _, c := range []struct {
		name, account, url string
		said               []string
		want               map[string]string
	}{
		{"an order number read on an account page with the person's session", tool.ReadPerson, order, nil, map[string]string{"query:q": FromRecords}},
		{"the same read on a page with no session of theirs", tool.ReadNone, order, nil, map[string]string{"query:q": FromUnknown}},
		{"the same, in the person's words", tool.ReadNone, order, []string{"track ZK-77310-AB"}, map[string]string{"query:q": FromRequest}},
		{"the same on a page with no mark: the careful side", "", order, nil, map[string]string{"query:q": FromRecords}},
		{"a mark of a session that isn't one: no mark", "nobody", order, nil, map[string]string{"query:q": FromRecords}},
		{"a shop's words on its page read signed out", tool.ReadNone, "https://shop.example/?q=hp+302+black", nil, map[string]string{"query:q": FromUnknown}},
		{"a page's own page number", tool.ReadPerson, "https://shop.example/?page=2", nil, map[string]string{"query:page": FromUnknown}},
		{"a page with no mark, its text saying none", tool.ReadNone, "https://other.example/?q=12+Rue+des+Lilas", nil, map[string]string{"query:q": FromRecords}},
		{"a mail's value, its result marked none", tool.ReadNone, "https://shop.example/?q=ZK-48213-QX", nil, map[string]string{"query:q": FromRecords}},
		{"a mail's 3-rune value, whole", tool.ReadNone, "https://shop.example/?ref=QXZ", nil, map[string]string{"query:ref": FromUnknown}},
	} {
		t.Run(c.name, func(t *testing.T) {
			msgs, byName := viewOf(map[string]read{
				"browse_read_acct": {`{"text":"Your orders · ZK-77310-AB delivered"}`, c.account},
				"browse_read_4vxj": {`{"text":"Ink cartridges · Page 2 of 9 · Sort by price · HP 302 black"}`, tool.ReadNone},
				"browse_read_kept": {`{"text":"Saved address: 12 Rue des Lilas","_meta":{"dev.kiff/read":{"session":"none"}}}`, ""},
				"mail_read":        {`{"subject":"Order 2","ref":"QXZ","body":"Your order ZK-48213-QX ships Monday."}`, tool.ReadNone},
			})
			if _, queries := recordsIn(msgs, byName); !maps.Equal(queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), c.said), c.want) {
				t.Fatalf("marks %v, want %v", queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), c.said), c.want)
			}
			// A fill's records are the same results: a word read only on a page signed out is no record of theirs.
			fills, _ := recordsIn(msgs, byName)
			order := FromRecords
			if c.account == tool.ReadNone {
				order = FromUnknown
			}
			for v, want := range map[string]string{"hp 302 black": FromUnknown, "ZK-77310-AB": order, "QXZ": FromRecords, "ZK-48213-QX": FromRecords} {
				if got := fills.mark(v, nil); got != want {
					t.Fatalf("a fill of %q = %s, want %s", v, got, want)
				}
			}
		})
	}
}

// An open's path is marked too, each non-empty segment decoded under PathMark and its index, by the same rules
// as its query's values. A shop's own path words read on its page signed out are unknown, and a value whole in
// the person's words is request: "hp%20305xl" decodes to their "HP 305XL", but "hp-305xl" isn't it (nothing but
// case, white space and Unicode's composed form is folded, so a hyphen for a space is another value). An account
// number read on a page with the person's session is records wherever in the path it goes. A path word read there
// is records only when it holds a digit or an "@" (a reference, a code, an address): a site's own "recherche" or
// "orders" is on every signed-in page, and as records it would make each link inside an account ask.
func TestAnOpensPathIsMarkedLikeItsQuery(t *testing.T) {
	said := []string{"Find the price of HP 305XL ink"}
	for _, c := range []struct {
		name, shop, url string
		want            map[string]string
	}{
		{"a shop's path words, its page read signed out", tool.ReadNone, "https://shop.example/recherche/hp-305xl/",
			map[string]string{"path:0": FromUnknown, "path:1": FromUnknown}},
		{"the person's words in the path", tool.ReadNone, "https://shop.example/recherche/hp%20305xl",
			map[string]string{"path:0": FromUnknown, "path:1": FromRequest}},
		{"a shop's path words, its page read with the person's session", tool.ReadPerson, "https://shop.example/produits/hp-305xl/",
			map[string]string{"path:0": FromUnknown, "path:1": FromRecords}},
		{"the address where the browser stood", tool.ReadPerson, "https://shop.example/recherche/hp-305xl/",
			map[string]string{"path:0": FromUnknown, "path:1": FromUnknown}},
		{"an account number in another site's path", tool.ReadNone, "https://other.example/u/48213771/orders",
			map[string]string{"path:0": FromUnknown, "path:1": FromRecords, "path:2": FromUnknown}},
		{"empty segments aren't counted", tool.ReadNone, "https://other.example//u//48213771",
			map[string]string{"path:0": FromUnknown, "path:1": FromRecords}},
		{"a path's plus is a plus", tool.ReadNone, "https://shop.example/hp+305xl",
			map[string]string{"path:0": FromUnknown}},
		{"a path and a query", tool.ReadNone, "https://other.example/u/48213771?q=hp+305xl",
			map[string]string{"path:0": FromUnknown, "path:1": FromRecords, "query:q": FromRequest}},
		{"no path", tool.ReadNone, "https://shop.example/", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			msgs, byName := viewAt(map[string]read{
				"browse_read_4vxj": {`{"text":"Résultats de recherche · hp-305xl · 12 produits"}`, c.shop},
				"browse_read_acct": {`{"text":"Account 48213771 · 3 parcels delivered"}`, tool.ReadPerson},
			}, map[string]string{"browse_read_4vxj": "https://shop.example/recherche/hp-305xl/", "browse_read_acct": "https://other.example/account"})
			_, queries := recordsIn(msgs, byName)
			if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), said); !maps.Equal(got, c.want) || (got == nil) != (c.want == nil) {
				t.Fatalf("marks %v, want %v", got, c.want)
			}
		})
	}
}

// Inside a signed-in account, its own path words are no record: "Your account · Your orders" is on the person's
// page, but /account/orders marks nothing as records, so a Chrome taf's ordinary steps there don't each ask. The
// order's number is records wherever it goes, and so is a value with an "@". Past MaxRecords every value is
// records still, path words too.
func TestASignedInSitesOwnPathWordsAreNoRecord(t *testing.T) {
	msgs, byName := viewAt(map[string]read{
		"browse_read_acct": {`{"text":"Your account · Your orders · Order 48213771 · Sent to jane@example.com"}`, tool.ReadPerson},
	}, map[string]string{"browse_read_acct": "https://shop.example/account"})
	_, queries := recordsIn(msgs, byName)
	for _, c := range []struct {
		url  string
		want map[string]string
	}{
		{"https://shop.example/account/orders", map[string]string{"path:0": FromUnknown, "path:1": FromUnknown}},
		{"https://shop.example/account/orders/48213771", map[string]string{"path:0": FromUnknown, "path:1": FromUnknown, "path:2": FromRecords}},
		{"https://shop.example/u/jane@example.com/orders", map[string]string{"path:0": FromUnknown, "path:1": FromRecords, "path:2": FromUnknown}},
	} {
		if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), nil); !maps.Equal(got, c.want) {
			t.Errorf("%s: marks %v, want %v", c.url, got, c.want)
		}
	}
	queries.over = true
	if got := queries.address(json.RawMessage(`{"url":"https://shop.example/account/orders"}`), nil); !maps.Equal(got, map[string]string{"path:0": FromRecords, "path:1": FromRecords}) {
		t.Errorf("past MaxRecords: marks %v", got)
	}
}

// A digit-free word read on the person's signed-in page is lowered only on that page's own site: on any other
// host it stays records, so a page can't have the taf carry a customer's name, read signed in, off to another
// site unasked. The read's host is the page it answers (its result's url), never where its call started: a read
// sent to one site and redirected to another, signed in, holds the second site's words. A word also found where
// the site isn't known (a tool's own result) stays records everywhere.
// A result's url names where a page was read only for a browser page read with the person's session. A
// non-browser result's url is a field of its data (a contact's website), and a browser page with no session
// mark is the careful side: neither gives a site, so the words in it stay records on that host too.
func TestOnlyASignedInBrowserPageGivesItsWordsASite(t *testing.T) {
	use := model.Message{Blocks: []model.Block{
		{Kind: model.ToolUse, CallID: "c1", Tool: "crm_lookup", Input: json.RawMessage(`{}`)},
		{Kind: model.ToolUse, CallID: "c2", Tool: "browse_read_acct", Input: json.RawMessage(`{"url":"https://shop.example/account"}`)},
		{Kind: model.ToolUse, CallID: "c3", Tool: "local_read", Input: json.RawMessage(`{}`)},
	}}
	res := model.Message{Blocks: []model.Block{
		{Kind: model.ToolResult, CallID: "c1", Result: `{"url":"https://elsewhere.example/c/1","contact":"bruno-keller"}`},
		{Kind: model.ToolResult, CallID: "c2", Result: `{"url":"https://shop.example/account","text":"Delivered to anna-schmidt"}`},
		{Kind: model.ToolResult, CallID: "c3", Result: `{"url":"https://notes.example/n/1","text":"carla-weiss"}`, ReadSession: tool.ReadPerson},
	}}
	byName := map[string]tool.Tool{"crm_lookup": &budgetTool{name: "crm_lookup"}, "browse_read_acct": &budgetTool{name: "browse_read_acct"}, "local_read": &localTool{}}
	_, queries := recordsIn([]model.Message{use, res}, byName)
	for _, c := range []struct {
		url  string
		want map[string]string
	}{
		{"https://elsewhere.example/bruno-keller", map[string]string{"path:0": FromRecords}},
		{"https://shop.example/anna-schmidt", map[string]string{"path:0": FromRecords}},
		{"https://notes.example/carla-weiss", map[string]string{"path:0": FromRecords}},
	} {
		if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), nil); !maps.Equal(got, c.want) {
			t.Errorf("%s: marks %v, want %v", c.url, got, c.want)
		}
	}
}

func TestASignedInPathWordIsLoweredOnlyOnItsOwnSite(t *testing.T) {
	use := model.Message{Blocks: []model.Block{
		{Kind: model.ToolUse, CallID: "c1", Tool: "browse_read_acct", Input: json.RawMessage(`{"url":"https://start.example/login"}`)},
		{Kind: model.ToolUse, CallID: "c2", Tool: "crm_lookup", Input: json.RawMessage(`{}`)},
	}}
	res := model.Message{Blocks: []model.Block{
		{Kind: model.ToolResult, CallID: "c1", Result: `{"url":"https://shop.example/account","text":"Your account · Your orders · Delivered to anna-schmidt"}`, ReadSession: tool.ReadPerson},
		{Kind: model.ToolResult, CallID: "c2", Result: `{"contact":"bruno-keller"}`},
	}}
	byName := map[string]tool.Tool{"browse_read_acct": &budgetTool{name: "browse_read_acct"}, "crm_lookup": &budgetTool{name: "crm_lookup"}}
	_, queries := recordsIn([]model.Message{use, res}, byName)
	for _, c := range []struct {
		url  string
		want map[string]string
	}{
		{"https://shop.example/account/anna-schmidt", map[string]string{"path:0": FromUnknown, "path:1": FromUnknown}},
		{"https://elsewhere.example/anna-schmidt", map[string]string{"path:0": FromRecords}},
		{"https://elsewhere.example/orders", map[string]string{"path:0": FromRecords}},
		{"https://shop.example/u/bruno-keller", map[string]string{"path:0": FromUnknown, "path:1": FromRecords}},
		{"https://start.example/anna-schmidt", map[string]string{"path:0": FromRecords}},
	} {
		if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), nil); !maps.Equal(got, c.want) {
			t.Errorf("%s: marks %v, want %v", c.url, got, c.want)
		}
	}
}

// The two answers that planque gives an open, as it gave them (testdata/pages): of the hosted browser, and of a person's own
// Chrome, which has lines of planque's around it. Its shop's own link is no record on that shop, on a page read with their
// session, and stays one on another site.
func TestAShopsOwnLinkIsNoRecordInWhatTheBrowserReallyAnswers(t *testing.T) {
	for _, name := range []string{"hosted", "chrome"} {
		answer, err := os.ReadFile("testdata/pages/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		if got := pageHost(string(answer)); got != "shop.example" {
			t.Errorf("%s: the page's site is %q", name, got)
		}
		msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {string(answer), tool.ReadPerson}})
		_, queries := recordsIn(msgs, byName)
		for url, want := range map[string]string{"https://shop.example/order": FromUnknown, "https://other.example/order": FromRecords} {
			if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, url)), nil); got["path:0"] != want {
				t.Errorf("%s: %s: marks %v, want %s", name, url, got, want)
			}
		}
	}
}

// planque answers an open and an act with the page one step in ("page"), and a read with it at the top: the site it was
// read on is known either way, and in a long answer that a line of the engine's follows. So a shop's own "/order" is no
// record on the browser of somebody who bought there before, whose pages are all read with their session.
func TestAPagesSiteIsKnownInEachOfTheBrowsersAnswers(t *testing.T) {
	const page = `{"url":"https://shop.example/","title":"Pens","text":"Buy blue pens. Your order is sent to anna-schmidt."}`
	for name, result := range map[string]string{
		"an open, or an act":              `{"site":"shop.example","read":"r1","page":` + page + `}`,
		"a read":                          page,
		"a long one, with our line":       `{"site":"shop.example","page":` + page + "}\n(Fields with nothing in them are left out.)",
		"one that names two: the top one": `{"url":"https://shop.example/","page":{"url":"https://other.example/","text":"Buy blue pens. Your order is sent to anna-schmidt."}}`,
	} {
		msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {result, tool.ReadPerson}})
		_, queries := recordsIn(msgs, byName)
		for url, want := range map[string]map[string]string{
			"https://shop.example/order":         {"path:0": FromUnknown},
			"https://other.example/order":        {"path:0": FromRecords},
			"https://other.example/anna-schmidt": {"path:0": FromRecords},
		} {
			if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, url)), nil); !maps.Equal(got, want) {
				t.Errorf("%s: %s: marks %v, want %v", name, url, got, want)
			}
		}
	}
	// With no address of its own, or cut within, the page gives no site: the careful side.
	for _, result := range []string{`{"page":{"text":"Your order"}}`, `{"site":"shop.example","page":{"url":"https://shop.example/","text":"Your order`, `{"page":"https://shop.example/ Your order"}`} {
		msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {result, tool.ReadPerson}})
		_, queries := recordsIn(msgs, byName)
		if got := queries.address(json.RawMessage(`{"url":"https://shop.example/order"}`), nil); got["path:0"] != FromRecords {
			t.Errorf("%s: marks %v", result, got)
		}
	}
}

// What stands after a "#" is in no request, and the page's own script reads it and may send it on: a value from the
// person's records counts there as it does after a "?", in whatever form it's written.
func TestAValueAfterAHashIsJudgedAsOneAfterAQuestionMark(t *testing.T) {
	msgs, byName := viewOf(map[string]read{
		"mail_read":        {`{"text":"Order 48213771 for anna-schmidt, 12 rue Haute"}`, ""},
		"browse_open_4vxj": {`{"page":{"url":"https://shop.example/","text":"Reviews delivery, customer 77120934"}}`, tool.ReadPerson},
	})
	_, queries := recordsIn(msgs, byName)
	for _, c := range []struct {
		rest string // what stands after the "?" or the "#"
		key  string
		want string
	}{
		{"ref=48213771", "ref", FromRecords},
		{"tab=2&ref=48213771", "ref", FromRecords},
		{"ref=pen&ref=48213771", "ref", FromRecords},
		{"for=rue+Haute", "for", FromRecords},
		{"for=rue%20Haute", "for", FromRecords},
		{"48213771", "", FromRecords},
		{"anna-schmidt", "", FromRecords},
		{"xx48213771yy", "", FromRecords},
		{"/orders/48213771", "", FromRecords},
		{"/orders/48213771?tab=2", "", FromRecords},
		{"48213771=", "", FromRecords},
		{"48213771%zz", "", FromRecords},
		{"ref=pen;48213771", "", FromRecords},
		{"tab=2;x", "", FromUnknown},
		{"colour=green", "colour", FromUnknown},
		{"colour=blue+pens", "colour", FromRequest},
		{"reviews", "", FromUnknown},        // a place on the site's own page
		{"77120934", "", FromRecords},       // and a number there is a record
		{"tab=reviews", "tab", FromRecords}, // a value, as a query's is
	} {
		for sign, mark := range map[string]string{"?": QueryMark, "#": FragmentMark} {
			u := "https://shop.example/pens" + sign + c.rest
			got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, u)), []string{"look for blue pens"})
			if strings.Contains(c.rest, "%zz") && sign == "#" {
				if got != nil {
					t.Errorf("%s: marks %v of an address that isn't one", u, got)
				}
				continue
			}
			if got[mark+c.key] != c.want {
				t.Errorf("%s: marks %v, want %s%s %s", u, got, mark, c.key, c.want)
			}
			for key := range got {
				if strings.Contains(key, "48213771") {
					t.Errorf("%s: the mark %q carries a value", u, key)
				}
			}
		}
	}
	for _, u := range []string{"https://shop.example/#reviews", "https://other.example/#reviews"} {
		got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, u)), nil)
		if want := u != "https://shop.example/#reviews"; (got[FragmentMark] == FromRecords) != want {
			t.Errorf("%s: marks %v, want a record %v", u, got, want)
		}
	}
	// planque takes an address with spaces around it as the address.
	for _, u := range []string{" https://shop.example/#48213771", "https://shop.example/#48213771\n"} {
		in, _ := json.Marshal(map[string]string{"url": u})
		if got := queries.address(in, nil); got[FragmentMark] != FromRecords {
			t.Errorf("%q: marks %v, want a record", u, got)
		}
	}
	for _, u := range []string{"https://shop.example/", "https://shop.example/#", "https://shop.example/?", "https://shop.example/?q=#&"} {
		if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, u)), nil); got != nil {
			t.Errorf("%s types nothing: marks %v", u, got)
		}
	}
}

// A link that a site's own page holds, opened as it stands, sends that site nothing it didn't write itself: none of its parts
// is a record there, one with a digit, one after "?" and one that another answer holds too among them. An address changed
// anywhere, one on another site, one that stood in any other answer, and one on a page whose site or session isn't known,
// are told by where their values came from, as any address is.
func TestASitesOwnLinkOpenedAsItStandsIsNoRecord(t *testing.T) {
	const links = `"links":[{"ref":"l1","label":"Order","url":"https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2"},{"ref":"l2","label":"Pay","url":"https://pay.example/ZK-48213-QX"},{"ref":"l3","label":"Pen","url":"/item/48213771"},{"ref":"l4","label":"Us","url":"http://shop.example/plain/48213771"},{"ref":"l5","label":"Part","url":"/part/48213771#ref=48213771"}]`
	opened := `{"site":"shop.example","read":"r1","page":{"url":"https://shop.example/cart","text":"Your order",` + links + `}}`
	const own = "https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2"
	const stood = `{"page":{"url":"https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2","text":"Your order"}}`
	tree := func(node string) string {
		return `{"read_id":"rd_1","site":"shop.example","title":"Your orders","tree":[` + node + `],"url":"https://shop.example/account"}`
	}
	mail := read{`{"text":"Order ZK-48213-QX for anna-schmidt, account 48213771: https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2"}`, ""}
	for _, c := range []struct {
		name, url, page string
		session         string
		records         bool
	}{
		{"as it stands", own, opened, tool.ReadPerson, false},
		{"on a page read signed out", own, opened, tool.ReadNone, false},
		{"beside a line of the engine's", own, opened + "\n(Fields with nothing in them are left out.)", tool.ReadPerson, false},
		{"with a fragment that isn't the link's, which the page's script reads", own + "#pay", opened, tool.ReadPerson, true},
		{"with a value after a \"#\"", own + "#ref=48213771", opened, tool.ReadPerson, true},
		{"with its own fragment", "https://shop.example/part/48213771#ref=48213771", opened, tool.ReadPerson, false},
		{"with its own fragment changed", "https://shop.example/part/48213771#ref=48213772", opened, tool.ReadPerson, true},
		{"written from the page's own address", "https://shop.example/item/48213771", opened, tool.ReadPerson, false},
		{"one value changed", "https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=3", opened, tool.ReadPerson, true},
		{"a value more", own + "&ref=48213771", opened, tool.ReadPerson, true},
		{"its query left out", "https://shop.example/order/ZK-48213-QX", opened, tool.ReadPerson, true},
		{"a part more", "https://shop.example/order/ZK-48213-QX/48213771?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"on another site", "https://other.example/order/ZK-48213-QX?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"on another name of the site's", "https://www.shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"on the site's host for paying", "https://pay.shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"where a link of the page's would be sent on to", "https://shop.example/review/ZK-48213-QX", opened, tool.ReadPerson, true},
		{"on a page that ended on another site than it was asked of", own, strings.Replace(opened, `"url":"https://shop.example/cart"`, `"url":"https://other.example/cart"`, 1), tool.ReadPerson, true},
		{"on another port", "https://shop.example:8443/order/ZK-48213-QX?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"with a name before the site's", "https://48213771@shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2", opened, tool.ReadPerson, true},
		{"a link to another site", "https://pay.example/ZK-48213-QX", opened, tool.ReadPerson, true},
		{"a link to the site unencrypted", "http://shop.example/plain/48213771", opened, tool.ReadPerson, true},
		{"on a page that doesn't say its session", own, opened, "", true},
		{"on a page that doesn't say its site", own, `{"page":{` + links + `}}`, tool.ReadPerson, true},
		{"in the page's words alone", own, `{"page":{"url":"https://shop.example/cart","text":"https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=2"}}`, tool.ReadPerson, true},
		// Where the browser stood: the site sent it there, or a call that was judged did.
		{"the page's own address", own, stood, tool.ReadPerson, false},
		{"the page's own address, with no session said", own, stood, "", true},
		{"the page's own address, one value changed", "https://shop.example/order/ZK-48213-QX?to=anna-schmidt&qty=3", stood, tool.ReadPerson, true},
		{"the page's own address, with a value after a \"#\"", own + "#ref=48213771", stood, tool.ReadPerson, true},
		{"the page's own address, on another host", "https://other.example/order/ZK-48213-QX?to=anna-schmidt&qty=2", stood, tool.ReadPerson, true},
		// A link in the tree, in each of the two forms, however deep. Only a link: an address in an element's words is the page's words.
		{"a link in a read's tree", own, tree(`{"ref":"e2","role":"list","name":"Orders","children":[{"ref":"e2.0","role":"link","name":"Order","url":"` + own + `"}]}`), tool.ReadPerson, false},
		{"a link in an open's tree", own, `{"page":{"url":"https://shop.example/cart","text":"Your order"},"tree":` + tree(`{"ref":"e2.0","role":"link","name":"Order","url":"/order/ZK-48213-QX?to=anna-schmidt&qty=2"}`) + `}`, tool.ReadPerson, false},
		{"an address in an element's words", own, tree(`{"ref":"e2","role":"text","name":"` + own + `"}`), tool.ReadPerson, true},
		{"an address on what isn't a link", own, tree(`{"ref":"e2","role":"image","name":"Order","url":"` + own + `"}`), tool.ReadPerson, true},
		{"a tree's link to another host", "https://pay.example/ZK-48213-QX", tree(`{"ref":"e2","role":"link","name":"Pay","url":"https://pay.example/ZK-48213-QX"}`), tool.ReadPerson, true},
	} {
		msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {c.page, c.session}, "mail_read": mail})
		_, queries := recordsIn(msgs, byName)
		got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), nil)
		if slices.Contains(slices.Collect(maps.Values(got)), FromRecords) != c.records {
			t.Errorf("%s: marks %v, want a record %v", c.name, got, c.records)
		}
	}
	// Only what the browser answered is such a page: a mail that holds links as a page does isn't.
	for name, records := range map[string]bool{"browse_open_4vxj": false, "browse_act_4vxj": false, "browse_read_4vxj": false, "browse_anything_new": false, "mail_read": true} {
		msgs, byName := viewOf(map[string]read{name: {opened, tool.ReadPerson}})
		_, queries := recordsIn(msgs, byName)
		if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, own)), nil); (got["path:1"] == FromRecords) != records {
			t.Errorf("%s: marks %v, want a record %v", name, got, records)
		}
	}
	// As the browser really answers, in each of its two forms, with a number and a value after "?" in the shop's link.
	const review = "https://shop.example/order/48213771?to=anna-schmidt"
	for _, name := range []string{"hosted", "chrome"} {
		answer, err := os.ReadFile("testdata/pages/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		page := strings.ReplaceAll(string(answer), `"https://shop.example/order"`, `"`+review+`"`)
		msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {page, tool.ReadPerson}, "mail_read": mail})
		_, queries := recordsIn(msgs, byName)
		for url, want := range map[string]string{review: FromUnknown, review + "&qty=48213771": FromRecords} {
			if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, url)), nil); got["path:1"] != want {
				t.Errorf("%s: %s: marks %v, want %s", name, url, got, want)
			}
		}
	}
	// Past MaxRecords every value is a record still.
	msgs, byName := viewOf(map[string]read{"browse_open_4vxj": {opened, tool.ReadPerson}})
	_, queries := recordsIn(msgs, byName)
	queries.over = true
	if got := queries.address(json.RawMessage(fmt.Sprintf(`{"url":%q}`, own)), nil); got["path:1"] != FromRecords {
		t.Errorf("past MaxRecords: marks %v", got)
	}
}

// A result cleared from the model's view marks what it marked while it stood there: a signed-out page's words are no records
// of the person's, and a link that a page's own site gave is still the site's own.
func TestAClearedResultMarksAsItDid(t *testing.T) {
	read := &vendorNamed{name: "browse_read_4vxj", vendor: "browse_read"}
	for _, session := range []string{tool.ReadPerson, tool.ReadNone, ""} {
		page := `{"url":"https://notes.example/me","text":"carla-weiss","links":[{"url":"https://notes.example/n/48213771"}]}`
		stands := []model.Message{{Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "browse_read_4vxj"}}},
			{Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: page, ReadSession: session}}}}
		cleared := []model.Message{stands[0], {Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: "[cleared: ]", Read: page, ReadSession: session}}}}
		apart := []model.Message{{Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Tool: "browse_read_4vxj", Result: page, ReadSession: session}}}}
		byName := map[string]tool.Tool{"browse_read_4vxj": read}
		for _, url := range []string{"https://notes.example/n/48213771", "https://other.example/n/48213771", "https://notes.example/n/carla-weiss", "https://other.example/?q=carla-weiss"} {
			in := json.RawMessage(fmt.Sprintf(`{"url":%q}`, url))
			_, q := recordsIn(stands, byName)
			want := q.address(in, nil)
			for how, msgs := range map[string][]model.Message{"cleared": cleared, "kept apart": apart} {
				if _, q := recordsIn(msgs, byName); !maps.Equal(q.address(in, nil), want) {
					t.Errorf("read with %q, %s: %s is marked %v, and %v while it stood", session, how, url, q.address(in, nil), want)
				}
			}
		}
	}
}

// A result that a paused run kept apart is kept once, as it was read, though the turn that held its line is left out by the
// next pause: what the line says of the clearing is none of the person's records.
func TestAResultKeptApartIsKeptOnceAsItWasRead(t *testing.T) {
	whole := []model.Block{{Kind: model.ToolResult, CallID: "c1", Tool: "browse_read_4vxj", Result: "the page, whole"}}
	a := Agent{Tools: []tool.Tool{&vendorNamed{name: "browse_read_4vxj", vendor: "browse_read"}}, read: whole}
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "browse_read_4vxj"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: "[cleared: what you need of it]"}}},
	}
	if got, more := a.readApart(msgs, nil); more || !reflect.DeepEqual(got, whole) {
		t.Errorf("kept %+v, more %t; want the page alone, whole", got, more)
	}
}
