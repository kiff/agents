package agent

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"testing"

	"github.com/kiff/agents/model"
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
// parameter's name: the person's words are request, a record's are records. An address with no query, or only
// empty values, types nothing and has no marks.
func TestABrowserOpensQueryIsMarkedLikeATypedValue(t *testing.T) {
	recs := recordsOf([]string{mailRead})
	said := []string{"Find the price of HP 305XL ink"}
	for _, c := range []struct {
		name, url string
		want      map[string]string
	}{
		{"the request's words", "https://shop.example/search?q=hp+305xl", map[string]string{"query:q": FromRequest}},
		{"escaped", "https://shop.example/search?q=HP%20305XL", map[string]string{"query:q": FromRequest}},
		{"a mail's value", "https://shop.example/search?q=ZK-48213-QX", map[string]string{"query:q": FromRecords}},
		{"two values of one name: the stricter", "https://shop.example/search?q=hp+305xl&q=ZK-48213-QX", map[string]string{"query:q": FromRecords}},
		{"a record's value beside an unknown one: records", "https://shop.example/search?q=ZK-48213-QX&q=made+up", map[string]string{"query:q": FromRecords}},
		{"the request's beside an unknown one: unknown", "https://shop.example/search?q=hp+305xl&q=made+up", map[string]string{"query:q": FromUnknown}},
		{"each name its own", "https://shop.example/search?q=hp+305xl&ref=made+up", map[string]string{"query:q": FromRequest, "query:ref": FromUnknown}},
		{"no query", "https://shop.example/search", nil},
		{"an empty value", "https://shop.example/search?q=", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := recs.open(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), said)
			if !maps.Equal(got, c.want) || (got == nil) != (c.want == nil) {
				t.Fatalf("marks %v, want %v", got, c.want)
			}
		})
	}
	if m := recs.open(json.RawMessage(`not json`), said); m != nil {
		t.Fatalf("an input that isn't an open has marks %v", m)
	}
}

// Past MaxRecords values in view, nothing can be told apart from them. A fill's value is unknown, never request,
// even the person's own words; an open's query value is records, so KIFF asks. At the cap, the person's words are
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
	if got := at.open(json.RawMessage(`{"url":"https://shop.example/s?q=dune"}`), said); got["query:q"] != FromRequest {
		t.Fatalf("at the cap, an open's query: %v", got)
	}
	past := recordsOf([]string{result(MaxRecords - 1), `"one more"`, `"and another"`})
	for _, v := range []string{"dune", "value 3", "made up"} {
		if got := past.mark(v, said); got != FromUnknown {
			t.Fatalf("past the cap, a fill of %q = %s, want unknown", v, got)
		}
		in := json.RawMessage(fmt.Sprintf(`{"url":"https://shop.example/s?q=%s"}`, url.QueryEscape(v)))
		if got := past.open(in, said); !maps.Equal(got, map[string]string{"query:q": FromRecords}) {
			t.Fatalf("past the cap, an open's query %q: %v, want records", v, got)
		}
	}
	if got := past.open(json.RawMessage(`{"url":"https://shop.example/s?q="}`), said); got != nil {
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

// viewOf is a run's messages with each result in view answering its call: a shop's page read in the browser and a
// mail read from the person's connections.
func viewOf(results map[string]string) []model.Message {
	var use, res model.Message
	for _, name := range slices.Sorted(maps.Keys(results)) {
		use.Blocks = append(use.Blocks, model.Block{Kind: model.ToolUse, CallID: "c-" + name, Tool: name, Input: json.RawMessage(`{}`)})
		res.Blocks = append(res.Blocks, model.Block{Kind: model.ToolResult, CallID: "c-" + name, Result: results[name]})
	}
	return []model.Message{use, res}
}

// An open's query is matched against every result in view, a browser's pages too (one read with the person's
// session holds their records), but found whole only at 4 runes or more: a site's own "2" is no record.
func TestAnOpensQueryIsMatchedAgainstEveryResultWithAFloor(t *testing.T) {
	msgs := viewOf(map[string]string{
		"browse_read_4vxj": `{"text":"Ink cartridges · Page 2 of 9 · Sort by price · HP 302 black"}`,
		"mail_read":        `{"subject":"Order 2","ref":"QXZ","body":"Your order ZK-48213-QX ships Monday."}`,
		"browse_read_acct": `{"text":"Your orders · ZK-77310-AB delivered"}`,
	})
	fills, queries := recordsIn(msgs)
	said := []string{"Find HP 305XL ink"}
	for _, c := range []struct {
		name, url string
		want      map[string]string
	}{
		{"a page's own page number", "https://shop.example/search?page=2", map[string]string{"query:page": FromUnknown}},
		{"a page's words (a signed-in page holds the person's records)", "https://shop.example/search?q=hp+302+black", map[string]string{"query:q": FromRecords}},
		{"an order number read on a signed-in account page", "https://other.example/search?q=ZK-77310-AB", map[string]string{"query:q": FromRecords}},
		{"a mail's value", "https://shop.example/search?q=ZK-48213-QX", map[string]string{"query:q": FromRecords}},
		{"a mail's 3-rune value, whole", "https://shop.example/search?ref=QXZ", map[string]string{"query:ref": FromUnknown}},
		{"the request's words", "https://shop.example/search?q=hp+305xl", map[string]string{"query:q": FromRequest}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := queries.open(json.RawMessage(fmt.Sprintf(`{"url":%q}`, c.url)), said); !maps.Equal(got, c.want) {
				t.Fatalf("marks %v, want %v", got, c.want)
			}
		})
	}
	for value, want := range map[string]string{"hp 302 black": FromRecords, "QXZ": FromRecords, "2": FromRecords} {
		if got := fills.mark(value, nil); got != want {
			t.Fatalf("a fill of %q = %s, want %s: a fill's records are every result in view", value, got, want)
		}
	}
}
